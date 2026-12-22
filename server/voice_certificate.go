package main

import (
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
		} else if _, err := leaf.Verify(x509.VerifyOptions{
			DNSName:       c.name,
			Roots:         c.roots,
			Intermediates: intermediates,
		}); err != nil {
			verdict.problem = voiceCertificateProblem(leaf, c.name, err)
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

// voiceCertificateProblem is why a certificate did not pass, as an admin can
// act on it.
func voiceCertificateProblem(leaf *x509.Certificate, name string, err error) string {
	var hostname x509.HostnameError
	var authority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError

	switch {
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired && time.Now().After(leaf.NotAfter):
		return "it ended on " + leaf.NotAfter.UTC().Format("2 January 2006")
	case errors.As(err, &hostname):
		names := append([]string(nil), leaf.DNSNames...)
		for _, ip := range leaf.IPAddresses {
			names = append(names, ip.String())
		}
		if len(names) == 0 {
			return "it names no server, as when a Mumble server signs its own, so it is not for " + name
		}
		more := ""
		if len(names) > voiceCertificateNames {
			names, more = names[:voiceCertificateNames], " and others"
		}

		return "it is for " + cutRunes(strings.Join(names, ", "), voiceCertificateNamesLen) + more + ", not for " + name
	case errors.As(err, &authority):
		return "no authority this server trusts signed it, as when a Mumble server signs its own"
	default:
		return err.Error()
	}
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

	// Whether it passed, and why not.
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
	if !verdict.until.IsZero() {
		view.Until = verdict.until.UnixMilli()
	}

	return view
}
