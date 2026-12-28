package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"strings"
	"time"
)

// Whether the voice server is the one the admin named.
//
// Many Mumble servers sign their own certificate, which nothing can vouch
// for, so until 4.10.0 the plugin took any. A server with a certificate from
// a public authority (Let's Encrypt, say) can be checked as a website is:
// against the authorities the Mattermost server trusts, and against its
// name. That goes on working when the certificate is renewed, which a
// remembered fingerprint would not.
//
// Every connection to the voice server, the roster's and each phone's, is
// checked, in the TLS handshake: before the password or anything else of
// Mumble's is sent. MumbleCertificate says what a certificate that does not
// pass means: only the words on the admins' card, which is the default, so
// that no server loses voice to an upgrade, or no connection at all.

// What MumbleCertificate holds.
const (
	mumbleCertificateReport = "report"
	mumbleCertificateRefuse = "refuse"
)

// voiceCertificateCheck is how one connection's certificate is checked.
type voiceCertificateCheck struct {
	// The name the certificate must be for: never blank, or it would be
	// checked for none. An IP address is checked as one.
	name string

	// A certificate that does not pass ends the connection.
	refuse bool

	// The authorities to trust: nil for the machine's own.
	roots *x509.CertPool

	// Told what each handshake found, on whatever goroutine dials. May be
	// nil.
	note func(voiceCertificateVerdict)
}

// voiceCertificateVerdict is what the last handshake with the voice server
// found.
type voiceCertificateVerdict struct {
	// The name it was checked for.
	name string

	// Why it did not pass, "" when it did.
	problem string

	// What an admin can do about that, in whole sentences, "" where there is
	// nothing to say. For the admins' card alone: a refused connection and
	// the log say the problem.
	advice string

	// When the certificate ends.
	until time.Time
}

// errVoiceCertificate is a voice server refused for its certificate, in
// words for an admin.
type errVoiceCertificate struct{ problem string }

func (e *errVoiceCertificate) Error() string {
	return "the voice server's certificate did not pass the check: " + e.problem
}

// voiceCertificateName is the name the voice server's certificate must be
// for: the setting, else the host the plugin connects to.
func (c *configuration) voiceCertificateName() string {
	if c.MumbleCertificateName != "" {
		return c.MumbleCertificateName
	}

	return c.voiceServerName()
}

// voiceServerName is the host the plugin connects to for voice, "" where none
// is set.
func (c *configuration) voiceServerName() string {
	host, _, err := net.SplitHostPort(withDefaultPort(c.MumbleServer, "64738"))
	if err != nil {
		host = c.MumbleServer
	}

	return strings.TrimSuffix(host, ".")
}

// voiceCertificateCheckOf is the check from the settings.
func (p *Plugin) voiceCertificateCheckOf(cfg *configuration) voiceCertificateCheck {
	return voiceCertificateCheck{
		name:   cfg.voiceCertificateName(),
		refuse: cfg.MumbleCertificate == mumbleCertificateRefuse,
		roots:  p.voiceRoots,
		note:   p.noteVoiceCertificate,
	}
}

// tlsConfig is the TLS side of a connection to the voice server. Go's own
// verification is off because it can only refuse: verify does the same work
// in its place, on every handshake, and so finds the same thing whether it
// refuses or only reports.
func (c voiceCertificateCheck) tlsConfig() *tls.Config {
	return &tls.Config{
		ServerName:         c.name,
		InsecureSkipVerify: true, //nolint:gosec // VerifyConnection verifies
		VerifyConnection:   c.verify,
	}
}

func (c voiceCertificateCheck) verify(state tls.ConnectionState) error {
	verdict := voiceCertificateVerdict{name: c.name}

	if len(state.PeerCertificates) == 0 {
		verdict.problem = "it showed none"
	} else {
		leaf := state.PeerCertificates[0]
		verdict.until = leaf.NotAfter

		intermediates := x509.NewCertPool()
		for _, certificate := range state.PeerCertificates[1:] {
			intermediates.AddCert(certificate)
		}

		if c.name == "" {
			// x509 would check it for no name at all.
			verdict.problem = "there is no name to check it for"
		} else {
			verifyFor := func(name string) error {
				_, err := leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: c.roots, Intermediates: intermediates})
				return err
			}
			if err := verifyFor(c.name); err != nil {
				// x509 stops at the name, before it looks for an
				// authority. The rest is what stands between this
				// certificate and passing for its own name.
				rest := err
				var hostname x509.HostnameError
				if errors.As(err, &hostname) {
					rest = verifyFor("")
				}
				verdict.problem = voiceCertificateProblem(leaf, c.name, err, rest)
				verdict.advice = voiceCertificateAdvice(leaf, len(state.PeerCertificates) == 1, rest)
			}
		}
	}

	if c.note != nil {
		c.note(verdict)
	}
	if verdict.problem != "" && c.refuse {
		return &errVoiceCertificate{problem: verdict.problem}
	}

	return nil
}

// How many of a certificate's names a sentence gives, and how much of them.
const (
	voiceCertificateNames    = 3
	voiceCertificateNamesLen = 200
)

// voiceCertificateNamesOf is every name a certificate is for.
func voiceCertificateNamesOf(leaf *x509.Certificate) []string {
	names := append([]string(nil), leaf.DNSNames...)
	for _, ip := range leaf.IPAddresses {
		names = append(names, ip.String())
	}

	return names
}

// voiceCertificateProblem is why a certificate did not pass, as an admin can
// act on it: err for the name, and rest for no name in particular.
func voiceCertificateProblem(leaf *x509.Certificate, name string, err, rest error) string {
	var hostname x509.HostnameError
	var authority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError

	switch {
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired && time.Now().After(leaf.NotAfter):
		return "it ended on " + leaf.NotAfter.UTC().Format("2 January 2006")
	case errors.As(err, &hostname):
		names := voiceCertificateNamesOf(leaf)
		if len(names) == 0 {
			return "it names no server, as when a Mumble server signs its own, so it is not for " + name
		}
		more := ""
		if len(names) > voiceCertificateNames {
			names, more = names[:voiceCertificateNames], " and others"
		}

		also := ""
		if errors.As(rest, &authority) {
			also = ", and no authority this server trusts signed it"
		}

		return "it is for " + cutRunes(strings.Join(names, ", "), voiceCertificateNamesLen) + more + ", not for " + name + also
	case errors.As(err, &authority) && !selfIssued(leaf):
		return "no authority this server trusts signed it"
	case errors.As(err, &authority):
		return "no authority this server trusts signed it, as when a Mumble server signs its own"
	default:
		return err.Error()
	}
}

// voiceCertificateAdvice is what an admin can do about a certificate that did
// not pass, with rest as voiceCertificateProblem has it, and alone for a
// server that sent no other certificate with its own.
//
// A server on the admin's own network is often set by its address, which no
// public authority puts on a certificate: the setting for the name is what
// lets it pass, so it is named here, with the value. Only for a certificate
// that would pass then, and only as a question of whose name that is: anybody
// can have a good certificate for a name of their own.
func voiceCertificateAdvice(leaf *x509.Certificate, alone bool, rest error) string {
	var authority x509.UnknownAuthorityError
	if errors.As(rest, &authority) && alone && !selfIssued(leaf) {
		return "The Mumble server sent only its own certificate. If that is from Let's Encrypt, sslCert in the Mumble server's configuration must be the full chain, fullchain.pem."
	}
	if rest != nil {
		return ""
	}

	// The names that pass when the setting holds them, which it does without
	// a full stop at the end. An address written as a host name never does.
	var names []string
	wildcard := false
	for _, name := range voiceCertificateNamesOf(leaf) {
		if leaf.VerifyHostname(strings.TrimSuffix(name, ".")) == nil {
			names = append(names, name)
			wildcard = wildcard || strings.HasPrefix(name, "*.")
		}
	}

	switch {
	case len(names) == 0:
		return ""
	case wildcard:
		return "If your Mumble server has a name like that, write the whole name under " + voiceCertificateNameSetting
	case len(names) > 1:
		return "If one of these is your Mumble server, write its name under " + voiceCertificateNameSetting
	default:
		return "If " + names[0] + " is your Mumble server, write that name under " + voiceCertificateNameSetting
	}
}

// Where the name goes, that it changes nothing else, and what it means when
// the name is somebody else's.
const voiceCertificateNameSetting = "Name on the certificate, in the Mumble settings. Matty goes on connecting to the same address. A name you do not know means that another server is answering."

// selfIssued is whether a certificate names itself as its authority, as the
// one a Mumble server makes does.
func selfIssued(leaf *x509.Certificate) bool {
	return bytes.Equal(leaf.RawIssuer, leaf.RawSubject)
}

// noteVoiceCertificate keeps what a handshake found, for the admins' card,
// and logs it when it is news.
func (p *Plugin) noteVoiceCertificate(verdict voiceCertificateVerdict) {
	p.voiceLock.Lock()
	previous := p.voiceCertificate
	p.voiceCertificate = &verdict
	p.voiceLock.Unlock()

	if verdict.problem != "" && (previous == nil || previous.problem != verdict.problem || previous.name != verdict.name) {
		p.API.LogWarn("The voice server's certificate did not pass the check", "name", verdict.name, "reason", verdict.problem)
	}
}

// voiceCertificateView is what the admins' card says of the voice server's
// certificate, as the last connection found it.
type voiceCertificateView struct {
	// The name it was checked for.
	Name string `json:"name"`

	// Whether it passed, and why not, with what to do about it.
	Passed  bool   `json:"passed"`
	Problem string `json:"problem,omitempty"`

	// Whether one that does not pass is refused.
	Refuse bool `json:"refuse"`

	// When it ends, in milliseconds.
	Until int64 `json:"until,omitempty"`
}

// voiceCertificateNow is the card's certificate: nil while nothing connects
// to a voice server, and until one has been reached under the name set now.
func (p *Plugin) voiceCertificateNow(cfg *configuration) *voiceCertificateView {
	p.voiceLock.RLock()
	verdict := p.voiceCertificate
	p.voiceLock.RUnlock()

	if !cfg.needsMumble() || verdict == nil || verdict.name != cfg.voiceCertificateName() {
		return nil
	}

	view := &voiceCertificateView{
		Name:    verdict.name,
		Passed:  verdict.problem == "",
		Problem: verdict.problem,
		Refuse:  cfg.MumbleCertificate == mumbleCertificateRefuse,
	}
	if verdict.advice != "" {
		view.Problem += ". " + verdict.advice
	}
	if !verdict.until.IsZero() {
		view.Until = verdict.until.UnixMilli()
	}

	return view
}
