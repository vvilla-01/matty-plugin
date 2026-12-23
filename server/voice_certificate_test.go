package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testAuthority is a certificate authority with an intermediate, as Let's
// Encrypt has, so that a server's chain is needed and not only its own
// certificate.
type testAuthority struct {
	t            *testing.T
	roots        *x509.CertPool
	intermediate *x509.Certificate
	key          *ecdsa.PrivateKey
}

func newTestAuthority(t *testing.T) *testAuthority {
	t.Helper()

	make509 := func(serial int64, name string, parent *x509.Certificate, signer *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		template := &x509.Certificate{
			SerialNumber:          big.NewInt(serial),
			Subject:               pkix.Name{CommonName: name},
			NotBefore:             time.Now().Add(-1000 * time.Hour),
			NotAfter:              time.Now().Add(1000 * time.Hour),
			IsCA:                  true,
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageCertSign,
		}
		if parent == nil {
			parent, signer = template, key
		}
		der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
		require.NoError(t, err)
		certificate, err := x509.ParseCertificate(der)
		require.NoError(t, err)

		return certificate, key
	}

	root, rootKey := make509(1, "test root", nil, nil)
	intermediate, key := make509(2, "test intermediate", root, rootKey)
	roots := x509.NewCertPool()
	roots.AddCert(root)

	return &testAuthority{t: t, roots: roots, intermediate: intermediate, key: key}
}

// serve is a server's TLS with a certificate for the names, ending at until.
func (a *testAuthority) serve(until time.Time, names ...string) *tls.Config {
	a.t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(a.t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		NotBefore:    time.Now().Add(-900 * time.Hour),
		NotAfter:     until,
		DNSNames:     names,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.intermediate, &key.PublicKey, a.key)
	require.NoError(a.t, err)

	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der, a.intermediate.Raw}, PrivateKey: key}}}
}

// countingServer takes TLS connections and says how many bytes each client
// sent after the handshake, which is where the password would be.
func countingServer(t *testing.T, config *tls.Config) (string, <-chan int64) {
	t.Helper()

	listener, err := tls.Listen("tcp", "127.0.0.1:0", config)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	sent := make(chan int64, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				n, _ := io.Copy(io.Discard, conn)
				sent <- n
			}()
		}
	}()

	return listener.Addr().String(), sent
}

func TestTheVoiceServersCertificateIsChecked(t *testing.T) {
	authority := newTestAuthority(t)
	later := time.Now().Add(500 * time.Hour)
	ended := time.Now().Add(-48 * time.Hour)

	const where = "Name on the certificate, in the Mumble settings. Matty goes on connecting to the same address. A name you do not know means that another server is answering."

	// The server's own certificate, without the authority's in between.
	alone := func(config *tls.Config) *tls.Config {
		config.Certificates[0].Certificate = config.Certificates[0].Certificate[:1]
		return config
	}
	const chain = "The Mumble server sent only its own certificate. If that is from Let's Encrypt, sslCert in the Mumble server's configuration must be the full chain, fullchain.pem."

	cases := map[string]struct {
		server  *tls.Config
		name    string
		problem string
		advice  string
	}{
		"for the name":                              {authority.serve(later, "mumble.example.com"), "mumble.example.com", "", ""},
		"for a wildcard":                            {authority.serve(later, "*.example.com"), "mumble.example.com", "", ""},
		"for another name":                          {authority.serve(later, "a.example.com", "b.example.com", "c.example.com", "d.example.com"), "mumble.example.com", "it is for a.example.com, b.example.com, c.example.com and others, not for mumble.example.com", "If one of these is your Mumble server, write its name under " + where},
		"for an address":                            {authority.serve(later, "mumble.example.com"), "192.168.1.20", "it is for mumble.example.com, not for 192.168.1.20", "If mumble.example.com is your Mumble server, write that name under " + where},
		"a wildcard, for an address":                {authority.serve(later, "*.example.com"), "192.168.1.20", "it is for *.example.com, not for 192.168.1.20", "If your Mumble server has a name like that, write the whole name under " + where},
		"a wildcard and its domain, for an address": {authority.serve(later, "*.example.com", "example.com"), "192.168.1.20", "it is for *.example.com, example.com, not for 192.168.1.20", "If your Mumble server has a name like that, write the whole name under " + where},
		"an address as a host name":                 {authority.serve(later, "192.168.1.20"), "192.168.1.20", "it is for 192.168.1.20, not for 192.168.1.20", ""},
		"an address as a host name, and a name":     {authority.serve(later, "192.168.1.20", "mumble.example.com"), "192.168.1.20", "it is for 192.168.1.20, mumble.example.com, not for 192.168.1.20", "If mumble.example.com is your Mumble server, write that name under " + where},
		"a full stop at the end":                    {authority.serve(later, "mumble.example.com."), "192.168.1.20", "it is for mumble.example.com., not for 192.168.1.20", ""},
		"ended, for an address":                     {authority.serve(ended, "mumble.example.com"), "192.168.1.20", "it ended on " + ended.UTC().Format("2 January 2006"), ""},
		"without its chain":                         {alone(authority.serve(later, "mumble.example.com")), "mumble.example.com", "no authority this server trusts signed it", chain},
		"without its chain, for an address":         {alone(authority.serve(later, "mumble.example.com")), "192.168.1.20", "it is for mumble.example.com, not for 192.168.1.20, and no authority this server trusts signed it", chain},
		"another authority's, for an address":       {newTestAuthority(t).serve(later, "mumble.example.com"), "192.168.1.20", "it is for mumble.example.com, not for 192.168.1.20, and no authority this server trusts signed it", ""},
		"ended":                                     {authority.serve(ended, "mumble.example.com"), "mumble.example.com", "it ended on " + ended.UTC().Format("2 January 2006"), ""},
		"signed by itself":                          {selfSignedTLS(t), "127.0.0.1", "no authority this server trusts signed it, as when a Mumble server signs its own", ""},
		"for no name":                               {authority.serve(later), "mumble.example.com", "it names no server, as when a Mumble server signs its own, so it is not for mumble.example.com", ""},
		"no name":                                   {authority.serve(later, "mumble.example.com"), "", "there is no name to check it for", ""},
	}

	for title, c := range cases {
		for _, refuse := range []bool{false, true} {
			t.Run(title+map[bool]string{false: ", shown", true: ", refused"}[refuse], func(t *testing.T) {
				address, _ := countingServer(t, c.server)

				var found []voiceCertificateVerdict
				check := voiceCertificateCheck{name: c.name, refuse: refuse, roots: authority.roots, note: func(v voiceCertificateVerdict) { found = append(found, v) }}
				conn, err := tls.Dial("tcp", address, check.tlsConfig())
				if conn != nil {
					defer conn.Close()
				}

				require.Len(t, found, 1)
				assert.Equal(t, c.problem, found[0].problem)
				assert.Equal(t, c.advice, found[0].advice)
				assert.Equal(t, c.name, found[0].name)
				assert.False(t, found[0].until.IsZero())

				if refuse && c.problem != "" {
					var refused *errVoiceCertificate
					require.True(t, errors.As(err, &refused), "%v", err)
				} else {
					require.NoError(t, err)
				}
			})
		}
	}
}

// A server that fails gets no byte of Mumble's: no password, no name, from
// either kind of connection.
func TestNothingIsSentToARefusedVoiceServer(t *testing.T) {
	address, sent := countingServer(t, selfSignedTLS(t))

	_, err := dialVoiceMumble(context.Background(), voiceMumbleDial{
		Address: address, Password: "the-mumble-password", Name: "dave (Matty)",
		Certificate: voiceCertificateCheck{name: "127.0.0.1", refuse: true},
	}, nil, voiceTestSafely(t))
	var refused *errVoiceCertificate
	require.True(t, errors.As(err, &refused), "%v", err)
	require.Zero(t, <-sent, "a phone's connection")

	s := newSoundScene(t)
	cfg := s.p.getConfiguration().Clone()
	cfg.MumbleServer, cfg.MumblePassword, cfg.MumbleCertificate = address, "the-mumble-password", mumbleCertificateRefuse
	s.p.setConfiguration(cfg)

	problem, reached := s.p.holdVoiceConnection(context.Background(), cfg)
	require.False(t, reached)
	require.Contains(t, problem, "the voice server's certificate did not pass the check: no authority")
	require.Zero(t, <-sent, "the roster connection")
}

// The whole way: the roster connects by address, with the name set apart,
// while refusing, and the card says so.
func TestTheRosterConnectsToAServerThatPasses(t *testing.T) {
	authority := newTestAuthority(t)
	server := newFakeMumbleTLS(t, authority.serve(time.Now().Add(500*time.Hour), "mumble.example.com"))

	s := newSoundScene(t)
	s.p.setVoiceClient(nil)
	s.p.voiceRoots = authority.roots
	cfg := s.p.getConfiguration().Clone()
	cfg.MumbleServer = server.listener.Addr().String()
	cfg.MumbleCertificate, cfg.MumbleCertificateName = mumbleCertificateRefuse, "mumble.example.com"
	s.p.setConfiguration(cfg)
	s.p.restartVoice()
	t.Cleanup(s.p.stopVoice)

	require.Eventually(t, func() bool {
		client, _ := s.p.currentVoiceClient()
		return client != nil
	}, 10*time.Second, 10*time.Millisecond, "connected")

	view := s.p.voiceCertificateNow(cfg)
	require.NotNil(t, view)
	require.True(t, view.Passed)
	require.True(t, view.Refuse)
	require.NotZero(t, view.Until)

	// What was found for one name says nothing of another.
	other := cfg.Clone()
	other.MumbleCertificateName = "voice.example.com"
	require.Nil(t, s.p.voiceCertificateNow(other))
}

// A server set by its address, with the setting for the name still blank: the
// admins' card says what to write there, and writing it is all it takes.
func TestTheCardSaysWhatNameToWrite(t *testing.T) {
	authority := newTestAuthority(t)
	config := authority.serve(time.Now().Add(500*time.Hour), "mumble.example.com")

	s := newSoundScene(t)
	s.p.setVoiceClient(nil)
	s.p.voiceRoots = authority.roots
	t.Cleanup(s.p.stopVoice)

	card := func(name string) *voiceCertificateView {
		t.Helper()

		// The stand-in takes one connection, so each look has its own.
		server := newFakeMumbleTLS(t, config)
		cfg := s.p.getConfiguration().Clone()
		cfg.MumbleServer, cfg.MumbleCertificateName = server.listener.Addr().String(), name
		s.p.setConfiguration(cfg)
		s.p.restartVoice()
		require.Eventually(t, func() bool { return s.p.voiceCertificateNow(cfg) != nil }, 10*time.Second, 10*time.Millisecond, "connected")

		return s.p.voiceAdminNow().Certificate
	}

	failed := card("")
	require.Equal(t, "127.0.0.1", failed.Name)
	require.False(t, failed.Passed)
	require.Equal(t, "it is for mumble.example.com, not for 127.0.0.1. If mumble.example.com is your Mumble server, write that name under Name on the certificate, in the Mumble settings. Matty goes on connecting to the same address. A name you do not know means that another server is answering.", failed.Problem)

	passed := card("mumble.example.com")
	require.Equal(t, "mumble.example.com", passed.Name)
	require.True(t, passed.Passed)
	require.Empty(t, passed.Problem)
}

// A join from Matty is checked by itself: the voice server's certificate may
// have ended since the roster connected.
func TestAJoinToAServerThatFailsIsRefused(t *testing.T) {
	s := newVoiceScene(t)
	s.configure(func(cfg *configuration) { cfg.MumbleCertificate = mumbleCertificateRefuse })

	phone := newTestVoicePhone(t, 4)
	answer := s.call("/api/v1/voice/join", sceneLinked, map[string]any{"channel": 1, "muted": false, "deafened": false, "sdp": phone.offer()})
	require.Equal(t, http.StatusServiceUnavailable, answer.Code, answer.Body.String())
	require.Contains(t, answer.Body.String(), voiceUnreachableText)
}

func TestTheCertificatesName(t *testing.T) {
	for server, want := range map[string]string{
		"192.168.1.20":              "192.168.1.20",
		"mumble.example.com:64738":  "mumble.example.com",
		"mumble.example.com.":       "mumble.example.com",
		"[2001:db8::1]:64738":       "2001:db8::1",
		" mumble.example.com:1234 ": "mumble.example.com",
	} {
		cfg := &configuration{MumbleServer: server}
		cfg.normalize()
		require.Equal(t, want, cfg.voiceCertificateName(), server)
		require.Equal(t, mumbleCertificateReport, cfg.MumbleCertificate, "an upgrade refuses nothing")
	}

	cfg := &configuration{MumbleServer: net.JoinHostPort("192.168.1.20", "64738"), MumbleCertificateName: " mumble.example.com. "}
	cfg.normalize()
	require.Equal(t, "mumble.example.com", cfg.voiceCertificateName())
}
