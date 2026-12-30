package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"

	"github.com/vvilla-01/matty-plugin/server/appcheck"
	"github.com/vvilla-01/matty-plugin/server/release"
)

// The app check for computers. Matty Plasma answers the same challenge on
// the same route as the phone app, with a desktop proof (appcheck.
// VerifyDesktop) in place of an Android chain, and its verdict is kept, read
// and enforced as any other. Which computers pass is DesktopAppCheck:
//
//   - off, the default: none, as before 4.9.0;
//   - approved: one with a signed release, whose key's fingerprint an admin
//     listed under AppCheckComputers;
//   - signed: any with a signed release. The proof of the release can be
//     copied out of it, so this keeps out honest unsigned builds only.
const (
	desktopCheckOff      = "off"
	desktopCheckApproved = "approved"
	desktopCheckSigned   = "signed"

	// desktopUserAgent is in every request of Matty Plasma's: "Matty/0.44.0
	// (Linux; KDE Plasma)".
	desktopUserAgent = " (Linux;"

	// The most a base64 field of a desktop proof may carry: an ML-DSA-87
	// signature is the longest, at 4627 bytes.
	maxDesktopField = 8 << 10

	desktopCheckOffText = "This server does not accept Matty on a computer yet. An admin can allow it in System Console > Plugins > Matty > App check."

	staleDesktopCheckReason = "This was verified for a computer or a signing key this server no longer accepts. The app is asked to prove itself again."
)

// desktopCheckMode is the setting, anything unknown being off.
func (c *configuration) desktopCheckMode() string {
	switch mode := strings.TrimSpace(c.DesktopAppCheck); mode {
	case desktopCheckApproved, desktopCheckSigned:
		return mode
	default:
		return desktopCheckOff
	}
}

// desktopRequest is the "desktop" of POST /api/v1/app/attest's body.
type desktopRequest struct {
	Manifest  string `json:"manifest"`
	RSA       string `json:"rsa"`
	MLDSA87   string `json:"mldsa87"`
	Key       string `json:"key"`
	Signature string `json:"signature"`
}

// decodeDesktop is the request's desktop proof, or why it cannot be read.
func decodeDesktop(request *desktopRequest) (*appcheck.DesktopProof, string) {
	proof := &appcheck.DesktopProof{Manifest: []byte(request.Manifest)}
	for _, field := range []struct {
		encoded string
		into    *[]byte
	}{
		{request.RSA, &proof.RSASignature},
		{request.MLDSA87, &proof.MLDSASignature},
		{request.Key, &proof.Key},
		{request.Signature, &proof.Signature},
	} {
		raw, err := base64.StdEncoding.DecodeString(field.encoded)
		if err != nil || len(raw) == 0 || len(raw) > maxDesktopField {
			return nil, "The app check's request carries no usable desktop proof."
		}
		*field.into = raw
	}
	if len(proof.Manifest) == 0 {
		return nil, "The app check's request carries no usable desktop proof."
	}

	return proof, ""
}

// judgeDesktop fills in a computer's verdict, once the origin is held to
// site. While no computer passes, the verdict is that, whatever the proof is
// worth, and Signed alone says whether it showed a release of Matty's.
func (p *Plugin) judgeDesktop(result *appCheckResult, proof *appcheck.DesktopProof, challenge, site, userID string, cfg *configuration) {
	mode := cfg.desktopCheckMode()
	if mode == desktopCheckOff {
		defer func() { result.Reason = desktopCheckOffText }()
	}

	pins, err := p.releasePinsNow()
	if err != nil {
		p.API.LogError("The app check's built-in certificates do not read", "error", err.Error())
		result.Reason = "This server's app check is broken: its built-in certificates do not read. An admin will find why in the server log."
		return
	}

	facts, reason := appcheck.VerifyDesktop(*proof, site, userID, challenge, pins)
	result.Computer = facts.Computer
	if reason != "" {
		result.Reason = reason
		return
	}
	switch result.Said {
	case facts.Version:
	case "":
		result.Reason = "This Matty did not say which version it is, and the release it shows is " + facts.Version + "."
		return
	default:
		result.Reason = "This Matty says it is " + result.Said + ", but the release it shows is " + facts.Version + "."
		return
	}

	result.Signed = true
	if mode == desktopCheckOff {
		return
	}
	if mode == desktopCheckApproved && !cfg.computerApproved(facts.Computer) {
		result.Reason = "This computer is not one an admin of this server has approved. Give an admin its fingerprint: " + release.Colons(facts.Computer) + "."
		return
	}

	result.Verified = true
	result.Manifest = facts.Manifest
	result.Digest = desktopSigners(pins)
}

func (c *configuration) computerApproved(fingerprint string) bool {
	approved, _ := digestLines(c.AppCheckComputers)

	return fingerprint != "" && approved[fingerprint]
}

// desktopSigners is one digest for the two certificates a desktop release
// was checked against.
func desktopSigners(pins release.Pins) string {
	sum := sha256.Sum256([]byte(pins.RSASHA256 + "\n" + pins.MLDSASHA256))

	return hex.EncodeToString(sum[:])
}

// stillAcceptedDesktop is stillAccepted for a computer's verdict: computers
// still pass here, the certificates are still these, and the computer is
// still approved where it has to be.
func (p *Plugin) stillAcceptedDesktop(result *appCheckResult, cfg *configuration) bool {
	mode := cfg.desktopCheckMode()
	if mode == desktopCheckOff {
		return false
	}
	pins, err := p.releasePinsNow()
	if err != nil || result.Digest != desktopSigners(pins) {
		return false
	}

	return mode == desktopCheckSigned || cfg.computerApproved(result.Computer)
}

// desktopRules is what the settings for computers add to the digest of the
// rules (appCheckRules), or "" while no computer passes, which leaves the
// digest as it was without them.
func (p *Plugin) desktopRules(cfg *configuration) (string, error) {
	mode := cfg.desktopCheckMode()
	if mode == desktopCheckOff {
		return "", nil
	}
	pins, err := p.releasePinsNow()
	if err != nil {
		return "", err
	}

	rules := "desktop " + mode + "\nsigners " + desktopSigners(pins) + "\n"
	if mode == desktopCheckApproved {
		approved, _ := digestLines(cfg.AppCheckComputers)
		for _, fingerprint := range sortedIDs(approved) {
			rules += "computer " + fingerprint + "\n"
		}
	}

	return rules, nil
}
