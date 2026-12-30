package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/appcheck"
	"github.com/vvilla-01/matty-plugin/server/release"
)

// The app check for computers (app_check_desktop.go): what a desktop proof
// must be, which computers pass under each setting, and that a verdict stops
// counting with what it was given for. The session, the challenge and the
// store are the phone's, and app_check_test.go's.

const plasmaAgent = "Matty/0.35.0 (Linux; KDE Plasma)"

type desktopComputer struct {
	key         *ecdsa.PrivateKey
	public      []byte
	fingerprint string
}

func newDesktopComputer(t *testing.T) desktopComputer {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	public, err := x509.MarshalPKIXPublicKey(key.Public())
	require.NoError(t, err)
	sum := sha256.Sum256(public)

	return desktopComputer{key: key, public: public, fingerprint: hex.EncodeToString(sum[:])}
}

func plasmaManifest(kind, version string) string {
	return "matty-release-manifest 1\nproduct ceo.villa.matty\nkind " + kind + "\nversion " + version +
		"\nplatform linux-noarch\nfiles 1\n" + strings.Repeat("ab", 32) + " 12 usr/bin/matty-plasma\n"
}

// signedRelease is a manifest and both signatures over it by the test's keys.
func signedRelease(t *testing.T, manifest string) map[string]any {
	t.Helper()
	releaseTestKeys(t)

	digest := sha512.Sum512([]byte(manifest))
	rsaSig, err := rsa.SignPSS(rand.Reader, releaseRSA, crypto.SHA512, digest[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	require.NoError(t, err)
	mldsaSig, err := releaseMLDSA.Sign(nil, []byte(manifest), nil)
	require.NoError(t, err)

	return map[string]any{
		"manifest": manifest,
		"rsa":      base64.StdEncoding.EncodeToString(rsaSig),
		"mldsa87":  base64.StdEncoding.EncodeToString(mldsaSig),
	}
}

type desktopScene struct {
	*appCheckScene
	release map[string]any
}

func newDesktopScene(t *testing.T, check, desktop string) *desktopScene {
	t.Helper()

	a := &desktopScene{appCheckScene: newAppCheckScene(t, check), release: signedRelease(t, plasmaManifest("plasma", "0.35.0"))}
	a.p.releasePins = func() (release.Pins, error) { return releaseTestPins, nil }
	a.set(func(cfg *configuration) { cfg.DesktopAppCheck = desktop })

	return a
}

func (a *desktopScene) set(change func(cfg *configuration)) {
	cfg := a.p.getConfiguration().Clone()
	change(cfg)
	a.p.setConfiguration(cfg)
}

// body is a computer's proof for a fresh challenge, over message's fields.
func (a *desktopScene) body(t *testing.T, computer desktopComputer, origin, userID string) map[string]any {
	t.Helper()

	a.advance(7 * time.Second) // within the meter of 10 a minute
	challenge := a.challenge(t, sceneLinked, davesLaptop)
	message := appcheck.DesktopMessage(origin, userID, challenge, []byte(a.release["manifest"].(string)))
	digest := sha256.Sum256(message)
	signature, err := ecdsa.SignASN1(rand.Reader, computer.key, digest[:])
	require.NoError(t, err)

	desktop := map[string]any{
		"key":       base64.StdEncoding.EncodeToString(computer.public),
		"signature": base64.StdEncoding.EncodeToString(signature),
	}
	for name, value := range a.release {
		desktop[name] = value
	}

	return map[string]any{"challenge": challenge, "origin": appSite, "desktop": desktop}
}

func (a *desktopScene) send(body map[string]any, agent string) *httptest.ResponseRecorder {
	return a.call(http.MethodPost, appAttestPath, sceneLinked, davesLaptop, agent, body)
}

func (a *desktopScene) proveComputer(t *testing.T, computer desktopComputer) map[string]any {
	t.Helper()

	response := a.send(a.body(t, computer, appSite, sceneLinked), plasmaAgent)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	return decoded(t, response)
}

func (a *desktopScene) streams(agent string) *httptest.ResponseRecorder {
	return a.call(http.MethodGet, "/api/v1/streams", sceneLinked, davesLaptop, agent, nil)
}

func TestNoComputerPassesUntilAnAdminSaysSo(t *testing.T) {
	a := newDesktopScene(t, appCheckRequire, "")
	computer := newDesktopComputer(t)

	answer := a.proveComputer(t, computer)
	require.Equal(t, "unverified", answer["state"])
	require.Equal(t, desktopCheckOffText, answer["reason"])
	require.Equal(t, codeAppUnverified, codedErrorOrEmpty(a.streams(plasmaAgent)))
	require.NotContains(t, a.appWordOf(t, "/api/v1/access", sceneLinked, davesLaptop), "desktop")

	require.Equal(t, desktopCheckOff, (&configuration{DesktopAppCheck: "anything"}).desktopCheckMode())
}

func TestAnyComputerWithASignedReleasePassesUnderSigned(t *testing.T) {
	a := newDesktopScene(t, appCheckRequire, desktopCheckSigned)
	require.Equal(t, map[string]any{"check": "require", "state": "none", "desktop": "signed"}, a.appWordOf(t, "/api/v1/access", sceneLinked, davesLaptop))

	answer := a.proveComputer(t, newDesktopComputer(t))
	require.Equal(t, map[string]any{"state": "verified", "version": "0.35.0", "expires": float64(a.now.AddDate(0, 0, 30).UnixMilli())}, answer)
	require.Equal(t, map[string]any{"check": "require", "state": "verified", "desktop": "signed", "version": "0.35.0"}, a.appWordOf(t, "/api/v1/access", sceneLinked, davesLaptop))
	require.Equal(t, http.StatusOK, a.streams(plasmaAgent).Code)

	// The verdict is that session's alone.
	require.Equal(t, codeAppUnverified, codedErrorOrEmpty(a.call(http.MethodGet, "/api/v1/streams", sceneLinked, davesPhone, plasmaAgent, nil)))
}

func TestOnlyAnApprovedComputerPassesUnderApproved(t *testing.T) {
	a := newDesktopScene(t, appCheckRequire, desktopCheckApproved)
	computer := newDesktopComputer(t)

	answer := a.proveComputer(t, computer)
	require.Equal(t, "unverified", answer["state"])
	require.Equal(t, "This computer is not one an admin of this server has approved. Give an admin its fingerprint: "+release.Colons(computer.fingerprint)+".", answer["reason"])
	require.Equal(t, codeAppUnverified, codedErrorOrEmpty(a.streams(plasmaAgent)))

	// The admins' list shows it as the setting takes it.
	list := a.call(http.MethodGet, adminAppCheck, sceneLockedAdmin, "", browserAgent, nil)
	var view appCheckAdminView
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &view))
	require.True(t, view.People[0].Sessions[0].Desktop)
	require.Equal(t, computer.fingerprint, view.People[0].Sessions[0].Computer)

	a.set(func(cfg *configuration) { cfg.AppCheckComputers = "\n" + release.Colons(computer.fingerprint) + "\n" })
	require.Equal(t, "none", a.appWordOf(t, "/api/v1/access", sceneLinked, davesLaptop)["state"], "the rules changed, so the app is asked again")
	require.Equal(t, "verified", a.proveComputer(t, computer)["state"])
	require.Equal(t, http.StatusOK, a.streams(plasmaAgent).Code)

	// Another computer with the same release is not it.
	require.Equal(t, "unverified", a.proveComputer(t, newDesktopComputer(t))["state"])

	// Taken off the list, it stops at once.
	require.Equal(t, "verified", a.proveComputer(t, computer)["state"])
	a.set(func(cfg *configuration) { cfg.AppCheckComputers = "" })
	require.Equal(t, codeAppUnverified, codedErrorOrEmpty(a.streams(plasmaAgent)))
	list = a.call(http.MethodGet, adminAppCheck, sceneLockedAdmin, "", browserAgent, nil)
	view = appCheckAdminView{}
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &view))
	require.Equal(t, staleDesktopCheckReason, view.People[0].Sessions[0].Reason)

	require.Equal(t, "Not a SHA-256 digest, so left out: line 2 of Approved computers.",
		(&configuration{AppCheckComputers: computer.fingerprint + "\nnope"}).appCheckProblem())
}

func TestAComputersVerdictStopsCountingWithItsSettingAndItsKeys(t *testing.T) {
	a := newDesktopScene(t, appCheckRequire, desktopCheckSigned)
	require.Equal(t, "verified", a.proveComputer(t, newDesktopComputer(t))["state"])

	a.set(func(cfg *configuration) { cfg.DesktopAppCheck = desktopCheckOff })
	require.Equal(t, codeAppUnverified, codedErrorOrEmpty(a.streams(plasmaAgent)))
	a.set(func(cfg *configuration) { cfg.DesktopAppCheck = desktopCheckSigned })
	require.Equal(t, http.StatusOK, a.streams(plasmaAgent).Code)

	a.p.releasePins = nil // Matty's own keys, not the ones this release was signed with
	require.Equal(t, codeAppUnverified, codedErrorOrEmpty(a.streams(plasmaAgent)))
}

func TestADesktopProofThatDoesNotHoldFails(t *testing.T) {
	a := newDesktopScene(t, appCheckRequire, desktopCheckSigned)
	computer := newDesktopComputer(t)
	good := a.release

	reasonOf := func(body map[string]any, agent string) any {
		t.Helper()
		response := a.send(body, agent)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		answer := decoded(t, response)
		require.Equal(t, "unverified", answer["state"])
		require.Equal(t, codeAppUnverified, codedErrorOrEmpty(a.streams(plasmaAgent)))
		return answer["reason"]
	}
	const notSigned = "This computer's key did not sign this server's challenge."

	require.Equal(t, notSigned, reasonOf(a.body(t, computer, "https://elsewhere.example", sceneLinked), plasmaAgent), "signed for another server")
	require.Equal(t, notSigned, reasonOf(a.body(t, computer, appSite, sceneLocked), plasmaAgent), "signed for another person")

	other := a.body(t, computer, appSite, sceneLinked)
	other["challenge"] = a.challenge(t, sceneLinked, davesLaptop)
	require.Equal(t, notSigned, reasonOf(other, plasmaAgent), "signed for another challenge")

	elsewhere := a.body(t, computer, appSite, sceneLinked)
	elsewhere["origin"] = "https://elsewhere.example"
	require.Equal(t, "The app reached this server at https://elsewhere.example, but its Site URL is https://chat.example.com.", reasonOf(elsewhere, plasmaAgent))

	a.release = map[string]any{"manifest": strings.Replace(good["manifest"].(string), "0.35.0", "0.36.0", 1), "rsa": good["rsa"], "mldsa87": good["mldsa87"]}
	require.Equal(t, "This copy of Matty is not a release signed with Matty's two keys.", reasonOf(a.body(t, computer, appSite, sceneLinked), "Matty/0.36.0 (Linux; KDE Plasma)"))

	again := signedRelease(t, good["manifest"].(string)+"\n")
	a.release = map[string]any{"manifest": good["manifest"], "rsa": good["rsa"], "mldsa87": again["mldsa87"]}
	require.Equal(t, "This copy of Matty is not a release signed with Matty's two keys.", reasonOf(a.body(t, computer, appSite, sceneLinked), plasmaAgent), "one signature is not enough")

	a.release = signedRelease(t, plasmaManifest("plugin", "0.35.0"))
	require.Equal(t, "What this copy of Matty was signed as is not a release of the desktop app.", reasonOf(a.body(t, computer, appSite, sceneLinked), plasmaAgent), "the plugin's own release, which every server gives out")

	a.release = good
	require.Equal(t, "This Matty says it is 0.36.0, but the release it shows is 0.35.0.", reasonOf(a.body(t, computer, appSite, sceneLinked), "Matty/0.36.0 (Linux; KDE Plasma)"))
	require.Equal(t, "This Matty did not say which version it is, and the release it shows is 0.35.0.", reasonOf(a.body(t, computer, appSite, sceneLinked), browserAgent))

	// A key of another kind.
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	public, err := x509.MarshalPKIXPublicKey(p384.Public())
	require.NoError(t, err)
	require.Equal(t, "This computer's key is not a P-256 key.", reasonOf(a.body(t, desktopComputer{key: p384, public: public}, appSite, sceneLinked), plasmaAgent))

	// What is no proof at all is refused before the challenge is spent.
	body := a.body(t, computer, appSite, sceneLinked)
	both := map[string]any{"challenge": body["challenge"], "origin": appSite, "desktop": body["desktop"], "chain": []string{"AAAA"}}
	require.Equal(t, http.StatusBadRequest, a.send(both, plasmaAgent).Code)
	require.Equal(t, http.StatusBadRequest, a.send(map[string]any{"challenge": body["challenge"], "origin": appSite, "desktop": map[string]any{}}, plasmaAgent).Code)
	a.advance(time.Minute)
	require.Equal(t, "verified", decoded(t, a.send(body, plasmaAgent))["state"])
	require.Equal(t, http.StatusConflict, a.send(body, plasmaAgent).Code, "and once only")
}

// Refusing others closes the hole a hidden User-Agent leaves: whoever has not
// passed is refused, but for the System Console, which an admin needs to undo
// it.
func TestRefusingOthersHoldsEverybodyToTheCheck(t *testing.T) {
	a := newDesktopScene(t, appCheckRequire, desktopCheckSigned)
	require.Equal(t, http.StatusOK, a.streams(browserAgent).Code)

	a.set(func(cfg *configuration) { cfg.AppCheckOthers = true })
	for _, agent := range []string{browserAgent, "", "matty/0.1.27"} {
		refused := a.streams(agent)
		require.Equal(t, codeAppUnverified, codedErrorOrEmpty(refused), agent)
		require.Equal(t, "Matty is open only in the official Matty app on this server, not in a browser or another program.", decoded(t, refused)["error"])
		require.Equal(t, codeAppUnverified, codedErrorOrEmpty(a.call(http.MethodGet, "/api/v1/clips/video?id=x", sceneLinked, davesLaptop, agent, nil)), agent)
	}
	require.Equal(t, http.StatusOK, a.call(http.MethodGet, "/api/v1/access", sceneLinked, davesLaptop, browserAgent, nil).Code)
	require.Equal(t, http.StatusOK, a.call(http.MethodGet, adminAppCheck, sceneLockedAdmin, "", browserAgent, nil).Code)
	require.Equal(t, http.StatusForbidden, a.call(http.MethodGet, adminAppCheck, sceneLinked, davesLaptop, browserAgent, nil).Code, "still for system admins alone")

	require.Equal(t, "verified", a.proveComputer(t, newDesktopComputer(t))["state"])
	require.Equal(t, http.StatusOK, a.streams(plasmaAgent).Code)

	// It means nothing while the check refuses nobody.
	a.setMode(appCheckReport)
	require.Equal(t, http.StatusOK, a.call(http.MethodGet, "/api/v1/streams", sceneLinked, davesPhone, browserAgent, nil).Code)
}

// The settings for computers are in the rules' digest only while a computer
// may pass, so that a server that takes none keeps every verdict it had.
func TestTheRulesNameWhichComputersPass(t *testing.T) {
	a := newDesktopScene(t, appCheckReport, "")
	policy, err := a.p.appCheckPolicy(a.p.getConfiguration())
	require.NoError(t, err)
	require.Equal(t, appCheckRulesOf(policy, appcheck.RevocationListDate, appSite), rulesNow(t, a.appCheckScene))

	seen := map[string]bool{rulesNow(t, a.appCheckScene): true}
	computer := strings.Repeat("ab", 32)
	for _, change := range []func(cfg *configuration){
		func(cfg *configuration) { cfg.DesktopAppCheck = desktopCheckApproved },
		func(cfg *configuration) { cfg.AppCheckComputers = computer },
		func(cfg *configuration) { cfg.DesktopAppCheck = desktopCheckSigned },
	} {
		a.set(change)
		rules := rulesNow(t, a.appCheckScene)
		require.False(t, seen[rules])
		seen[rules] = true
	}
}

// What the computer's key signs, as contract/README.md writes it out.
func TestTheDesktopMessageIsTheContracts(t *testing.T) {
	message := appcheck.DesktopMessage(appSite, "uid-alice", "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", []byte(plasmaManifest("plasma", "0.35.0")))
	sum := sha256.Sum256(message)
	require.Equal(t, "matty-desktop-check 1\nhttps://chat.example.com\nuid-alice\nAAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=\n"+
		"28b526084ee16e4b19948c7ca88add49ecc3d7e89194f668b612bc6d47cd4fcf", string(message))
	require.Equal(t, "771be2dbe1fd642a5087f12eaf2b81ae0cfd12c1d741f2adc0cbe26c515522d0", hex.EncodeToString(sum[:]))
}

func TestContractDesktopAppCheck(t *testing.T) {
	a := newDesktopScene(t, appCheckRequire, desktopCheckApproved)
	computer := newDesktopComputer(t)
	computerless := func(body []byte) []byte {
		return []byte(strings.ReplaceAll(string(body), release.Colons(computer.fingerprint), release.Colons(strings.Repeat("5e", 32))))
	}

	contractFixture(t, "app-attest-desktop-unapproved.json", computerless(a.send(a.body(t, computer, appSite, sceneLinked), plasmaAgent).Body.Bytes()))
	a.set(func(cfg *configuration) { cfg.AppCheckComputers = computer.fingerprint })
	contractFixture(t, "app-attest-desktop-verified.json", a.send(a.body(t, computer, appSite, sceneLinked), plasmaAgent).Body.Bytes())
	contractFixture(t, "access-app-desktop.json", a.call(http.MethodGet, "/api/v1/access", sceneLinked, davesLaptop, plasmaAgent, nil).Body.Bytes())

	// Where no computer may pass, and there is an achievement to earn.
	b := newDesktopScene(t, appCheckReport, "")
	b.earning()
	contractFixture(t, "access-app-earn.json", b.call(http.MethodGet, "/api/v1/access", sceneLinked, davesLaptop, plasmaAgent, nil).Body.Bytes())
}
