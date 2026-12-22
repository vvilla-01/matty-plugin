package appcheck

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"

	"github.com/vvilla-01/matty-plugin/server/release"
)

// A desktop proof is what Matty Plasma, the Linux desktop app, proves itself
// with, since no Linux desktop has an Android to vouch for it: the manifest
// of the signed release it is installed from, both of Matty's signatures over
// it, and a signature by the computer's own key over this server's challenge.
//
// What it shows is less than an Android attestation does. The manifest and
// its signatures are in every copy of that release, so they show that the
// release is one Matty's keys signed, and not that it is what is running: a
// changed program can send them too. The computer's key is what cannot be
// copied out of a release, so a server that accepts only the computers an
// admin listed knows which computer is asking, for as long as that computer
// keeps its key to itself. Neither tells what code the computer runs.

// desktopHeader is the first line of what the computer's key signs.
const desktopHeader = "matty-desktop-check 1"

// DesktopProof is what the app sends, decoded.
type DesktopProof struct {
	Manifest       []byte // the exact bytes that were signed
	RSASignature   []byte
	MLDSASignature []byte
	Key            []byte // the computer's P-256 public key, as SubjectPublicKeyInfo DER
	Signature      []byte // ECDSA with SHA-256 over DesktopMessage, ASN.1 DER
}

// DesktopFacts are what a proof was found to say. Computer is set once the
// key has signed the challenge, whatever failed after it.
type DesktopFacts struct {
	Computer string // the SHA-256 of the key's SubjectPublicKeyInfo, lower-case hex
	Manifest string // the SHA-256 of the manifest, lower-case hex
	Version  string // the version the signed manifest is for
}

// DesktopMessage is what the computer's key signs: a proof for one server,
// one person, one challenge and one release.
func DesktopMessage(origin, userID, challenge string, manifest []byte) []byte {
	sum := sha256.Sum256(manifest)

	return []byte(desktopHeader + "\n" + origin + "\n" + userID + "\n" + challenge + "\n" + hex.EncodeToString(sum[:]))
}

// VerifyDesktop reads a desktop proof. The reason is why it does not hold, a
// sentence for the person, or "" when it does. Whether the computer is one
// the server accepts is the caller's to decide.
func VerifyDesktop(proof DesktopProof, origin, userID, challenge string, pins release.Pins) (DesktopFacts, string) {
	var facts DesktopFacts

	parsed, err := x509.ParsePKIXPublicKey(proof.Key)
	if err != nil {
		return facts, "This computer's key could not be read."
	}
	key, ok := parsed.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return facts, "This computer's key is not a P-256 key."
	}
	digest := sha256.Sum256(DesktopMessage(origin, userID, challenge, proof.Manifest))
	if !ecdsa.VerifyASN1(key, digest[:], proof.Signature) {
		return facts, "This computer's key did not sign this server's challenge."
	}

	// Written out again, so that one key has one fingerprint however it was
	// encoded.
	encoded, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return facts, "This computer's key could not be read."
	}
	sum := sha256.Sum256(encoded)
	facts.Computer = hex.EncodeToString(sum[:])

	// Both signatures before anything in the manifest is read.
	if release.VerifySignatures(pins, proof.Manifest, proof.RSASignature, proof.MLDSASignature) != nil {
		return facts, "This copy of Matty is not a release signed with Matty's two keys."
	}
	manifest, err := release.ParseManifestOf(release.KindPlasma, proof.Manifest)
	if err != nil {
		return facts, "What this copy of Matty was signed as is not a release of the desktop app."
	}
	sum = sha256.Sum256(proof.Manifest)
	facts.Manifest = hex.EncodeToString(sum[:])
	facts.Version = manifest.Version

	return facts, ""
}
