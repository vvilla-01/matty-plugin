package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/appcheck"
	"github.com/vvilla-01/matty-plugin/server/appcheck/appchecktest"
)

// The achievements for Matty's official apps (app_achievements.go): which
// proofs earn one, which do not though the check may accept them, that one is
// kept once and for good, and who is told of it. The proofs themselves are
// app_check_test.go's and app_check_desktop_test.go's.

// earning turns achievements on in a scene of the app check, with this node's
// award documents read, as a poll leaves them.
func (a *appCheckScene) earning() {
	cfg := a.p.getConfiguration().Clone()
	cfg.EnableAchievements = true
	a.p.setConfiguration(cfg)

	a.p.awards().now = a.p.appCheck().now
	a.p.refreshAwardDocs(true)
}

// earned is who the store says has which app's achievement, and when.
func (a *appCheckScene) earned(t *testing.T) map[string]map[string]int64 {
	t.Helper()

	a.faults.lock.Lock()
	raw := append([]byte(nil), a.store[kvAppAchievements]...)
	a.faults.lock.Unlock()

	doc, ok := decodeAppAchievements(raw)
	require.True(t, ok, string(raw))

	return doc.Families
}

func (a *appCheckScene) writesOf(key string) int {
	a.faults.lock.Lock()
	defer a.faults.lock.Unlock()

	return a.faults.writes[key]
}

// wordFor is the app block of /access for a User-Agent.
func (a *appCheckScene) wordFor(t *testing.T, path, userID, sessionID, agent string) map[string]any {
	t.Helper()

	response := a.call(http.MethodGet, path, userID, sessionID, agent, nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	word, ok := decoded(t, response)["app"].(map[string]any)
	require.True(t, ok, "%s has no app", path)

	return word
}

func TestTheOfficialAndroidAppEarnsItsAchievementOnce(t *testing.T) {
	a := newAppCheckScene(t, appCheckReport)
	a.earning()

	require.Equal(t, "verified", decoded(t, a.prove(t, sceneLinked, davesPhone, officialPhone, appSite))["state"])
	first := a.now.UnixMilli()
	want := map[string]map[string]int64{achAndroid: {sceneLinked: first}, achPlasma: {}}
	require.Equal(t, want, a.earned(t))

	// Another proof, another session and any number of readings write nothing.
	a.advance(time.Hour)
	require.Equal(t, "verified", decoded(t, a.prove(t, sceneLinked, davesLaptop, officialPhone, appSite))["state"])
	a.appWordOf(t, "/api/v1/access", sceneLinked, davesPhone)
	a.appWordOf(t, "/api/v1/me", sceneLinked, davesPhone)
	require.Equal(t, want, a.earned(t), "the first time is the one that stands")
	require.Equal(t, 1, a.writesOf(kvAppAchievements))

	// Nothing of the phone is in it.
	require.JSONEq(t, fmt.Sprintf(`{"v":1,"families":{"android":{%q:%d},"plasma":{}}}`, sceneLinked, first), string(a.store[kvAppAchievements]))
}

func TestOnlyMattysOwnSignatureEarnsTheAndroidAchievement(t *testing.T) {
	const ownBuild = "0011223344556677889900112233445566778899001122334455667788990011"

	unlocked := officialPhone
	unlocked.Locked, unlocked.BootState = false, 2

	for name, test := range map[string]struct {
		phone  appchecktest.Phone
		origin string
		change func(cfg *configuration)
		state  string
	}{
		"an unlocked phone":              {phone: unlocked, state: "unverified"},
		"another address":                {phone: officialPhone, origin: "https://other.example.com", state: "unverified"},
		"somebody's own build":           {phone: appchecktest.Intact(ownBuild), state: "unverified"},
		"a build an admin's list allows": {phone: appchecktest.Intact(ownBuild), change: func(cfg *configuration) { cfg.AppCheckCertificates = ownBuild }, state: "verified"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAppCheckScene(t, appCheckReport)
			a.earning()
			if test.change != nil {
				cfg := a.p.getConfiguration().Clone()
				test.change(cfg)
				a.p.setConfiguration(cfg)
			}
			if test.origin == "" {
				test.origin = appSite
			}

			challenge := a.challenge(t, sceneLinked, davesPhone)
			chain := a.root.Chain(test.phone, appcheck.DeriveChallenge(test.origin, sceneLinked, challenge))
			body := attestBody(challenge, test.origin, chain)
			answer := decoded(t, a.call(http.MethodPost, appAttestPath, sceneLinked, davesPhone, mattyAgent, body))
			require.Equal(t, test.state, answer["state"], answer["reason"])

			a.appWordOf(t, "/api/v1/access", sceneLinked, davesPhone)
			require.Equal(t, 0, a.writesOf(kvAppAchievements))
		})
	}

	// A verdict of the development build's is somebody's own build too.
	require.Empty(t, officialAppOf(&appCheckResult{Verified: true, Development: true, Package: mattyPackage, Digest: officialPhone.Digest}))
	require.Empty(t, officialAppOf(&appCheckResult{Verified: true, Package: "org.example.matty", Digest: officialPhone.Digest}))
	require.Equal(t, achAndroid, officialAppOf(&appCheckResult{Verified: true, Package: mattyPackage, Digest: officialPhone.Digest}))
	require.Empty(t, officialAppOf(nil))
}

// A phone that proved itself before this server had the achievement, or
// before its person counted as one, has it at the next reading of /access.
func TestASessionThatPassedBeforeEarnsAtItsNextReading(t *testing.T) {
	a := newAppCheckScene(t, appCheckReport)
	require.Equal(t, "verified", decoded(t, a.prove(t, sceneLinked, davesPhone, officialPhone, appSite))["state"])
	require.Equal(t, "verified", decoded(t, a.prove(t, sceneLocked, dansPhone, officialPhone, appSite))["state"])
	require.Equal(t, 0, a.writesOf(kvAppAchievements), "achievements are off")

	a.earning()
	a.advance(time.Hour)
	for range 2 {
		require.Equal(t, map[string]any{"check": "report", "state": "verified", "versionCode": float64(28)}, a.appWordOf(t, "/api/v1/access", sceneLinked, davesPhone),
			"a phone is told of no achievement to earn")
		a.appWordOf(t, "/api/v1/access", sceneLocked, dansPhone)
	}
	require.Equal(t, map[string]map[string]int64{achAndroid: {sceneLinked: a.now.UnixMilli()}, achPlasma: {}}, a.earned(t),
		"somebody who does not count as a person of this plugin's has none")
}

func TestASignedPlasmaEarnsWhicheverComputersPass(t *testing.T) {
	for desktop, want := range map[string]struct{ state, reason string }{
		desktopCheckOff:      {"unverified", desktopCheckOffText},
		desktopCheckApproved: {"unverified", "This computer is not one an admin of this server has approved."},
		desktopCheckSigned:   {"verified", ""},
	} {
		t.Run(desktop, func(t *testing.T) {
			a := newDesktopScene(t, appCheckReport, desktop)
			a.earning()

			before := a.wordFor(t, "/api/v1/access", sceneLinked, davesLaptop, plasmaAgent)
			if desktop == desktopCheckOff {
				require.Equal(t, achPlasma, before["earn"])
			} else {
				require.NotContains(t, before, "earn", "it proves itself anyway")
			}

			answer := a.proveComputer(t, newDesktopComputer(t))
			require.Equal(t, want.state, answer["state"])
			reason, _ := answer["reason"].(string)
			require.True(t, strings.HasPrefix(reason, want.reason), reason)
			require.Equal(t, map[string]map[string]int64{achAndroid: {}, achPlasma: {sceneLinked: a.now.UnixMilli()}}, a.earned(t))

			after := a.wordFor(t, "/api/v1/access", sceneLinked, davesLaptop, plasmaAgent)
			require.NotContains(t, after, "earn", "nothing left to earn, so no more proofs")
			if desktop == desktopCheckOff {
				require.Equal(t, "none", after["state"], "a proof for the achievement alone leaves no verdict behind")
				require.Equal(t, 0, a.writesOf(kvAppCheckResultPrefix+davesLaptop))
			} else {
				require.Equal(t, want.state, after["state"])
			}
		})
	}
}

// Somebody who did not count when their computer was refused has theirs once
// they do, from the verdict that was kept: no other proof is asked for.
func TestAnUnapprovedComputersVerdictEarnsLater(t *testing.T) {
	a := newDesktopScene(t, appCheckReport, desktopCheckApproved)
	require.Equal(t, "unverified", a.proveComputer(t, newDesktopComputer(t))["state"])
	require.Equal(t, 0, a.writesOf(kvAppAchievements), "achievements are off")

	a.earning()
	word := a.wordFor(t, "/api/v1/access", sceneLinked, davesLaptop, plasmaAgent)
	require.Equal(t, "unverified", word["state"])
	require.NotContains(t, word, "earn")
	require.Contains(t, a.earned(t)[achPlasma], sceneLinked)

	// The admins' list says nothing of it.
	response := a.call(http.MethodGet, adminAppCheck, sceneLockedAdmin, "", browserAgent, nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"desktop":true`)
	require.NotContains(t, response.Body.String(), `"signed"`)
}

// A proof for the achievement alone leaves no verdict to give it from later,
// so the app is told to send it again when it could not be kept.
func TestAProofForTheAchievementAloneIsAskedForAgain(t *testing.T) {
	a := newDesktopScene(t, appCheckReport, "")
	a.earning()
	computer := newDesktopComputer(t)

	fails := func(fail bool) {
		a.faults.lock.Lock()
		a.faults.writeFails[kvAppAchievements] = fail
		a.faults.lock.Unlock()
	}
	fails(true)
	require.Equal(t, http.StatusServiceUnavailable, a.send(a.body(t, computer, appSite, sceneLinked), plasmaAgent).Code)
	require.NotContains(t, a.wordFor(t, "/api/v1/access", sceneLinked, davesLaptop, plasmaAgent), "earn", "not while the store rests")
	fails(false)
	require.Equal(t, http.StatusServiceUnavailable, a.send(a.body(t, computer, appSite, sceneLinked), plasmaAgent).Code, "nor is another tried")

	a.advance(appAchievementRetry)
	require.Equal(t, achPlasma, a.wordFor(t, "/api/v1/access", sceneLinked, davesLaptop, plasmaAgent)["earn"])
	require.Equal(t, "unverified", decoded(t, a.send(a.body(t, computer, appSite, sceneLinked), plasmaAgent))["state"])
	require.Contains(t, a.earned(t)[achPlasma], sceneLinked)
}

// One failed write is one try, however many requests came with it.
func TestAStoreThatRefusesAnAppAchievementIsAskedOnce(t *testing.T) {
	a := newAppCheckScene(t, appCheckReport)
	a.earning()
	a.faults.lock.Lock()
	a.faults.writeFails[kvAppAchievements] = true
	a.faults.lock.Unlock()

	tried := a.readsOf(kvAppAchievements)
	cfg := a.p.getConfiguration()
	a.p.awards().io.Lock()
	var waiting sync.WaitGroup
	for range 8 {
		waiting.Go(func() { a.p.earnAppAchievement(achAndroid, sceneLinked, cfg) })
	}
	time.Sleep(20 * time.Millisecond)
	a.p.awards().io.Unlock()
	waiting.Wait()
	require.Equal(t, tried+1, a.readsOf(kvAppAchievements))
}

// What a computer's proof must be is the same whether or not it may pass.
func TestABadPlasmaProofEarnsNothing(t *testing.T) {
	for _, desktop := range []string{desktopCheckOff, desktopCheckSigned} {
		a := newDesktopScene(t, appCheckReport, desktop)
		a.earning()
		computer := newDesktopComputer(t)

		for name, send := range map[string]func() *httptest.ResponseRecorder{
			"another version": func() *httptest.ResponseRecorder {
				return a.send(a.body(t, computer, appSite, sceneLinked), "Matty/0.36.0 (Linux; KDE Plasma)")
			},
			"no version": func() *httptest.ResponseRecorder {
				return a.send(a.body(t, computer, appSite, sceneLinked), browserAgent)
			},
			"another address": func() *httptest.ResponseRecorder {
				return a.send(a.body(t, computer, "https://other.example.com", sceneLinked), plasmaAgent)
			},
			"another person": func() *httptest.ResponseRecorder {
				return a.send(a.body(t, computer, appSite, sceneLetIn), plasmaAgent)
			},
			"a changed release": func() *httptest.ResponseRecorder {
				body := a.body(t, computer, appSite, sceneLinked)
				body["desktop"].(map[string]any)["manifest"] = plasmaManifest("plasma", "0.35.0") + strings.Repeat("cd", 32) + " 12 usr/bin/other\n"
				return a.send(body, plasmaAgent)
			},
		} {
			answer := decoded(t, send())
			require.Equal(t, "unverified", answer["state"], name)
			if desktop == desktopCheckOff {
				require.Equal(t, desktopCheckOffText, answer["reason"], name)
			}
			require.Equal(t, 0, a.writesOf(kvAppAchievements), name)
		}
	}
}

func TestWhoIsToldThereIsAPlasmaAchievementToEarn(t *testing.T) {
	for name, test := range map[string]struct {
		check, desktop string
		userID, agent  string
		change         func(cfg *configuration)
		told           bool
	}{
		"a computer":                       {check: appCheckReport, told: true},
		"where approved computers pass":    {check: appCheckReport, desktop: desktopCheckApproved},
		"where a pass is required":         {check: appCheckRequire, desktop: desktopCheckSigned},
		"where every computer is refused":  {check: appCheckRequire},
		"a phone":                          {check: appCheckReport, agent: mattyAgent},
		"a browser":                        {check: appCheckReport, agent: browserAgent},
		"somebody let in":                  {check: appCheckReport, userID: sceneLetIn, told: true},
		"somebody locked out":              {check: appCheckReport, userID: sceneLocked},
		"with achievements off":            {check: appCheckReport, change: func(cfg *configuration) { cfg.EnableAchievements = false }},
		"with the check off and a minimum": {check: appCheckOff, change: func(cfg *configuration) { cfg.MinimumAppVersion = "0.1.0" }},
	} {
		t.Run(name, func(t *testing.T) {
			a := newDesktopScene(t, test.check, test.desktop)
			a.earning()
			if test.change != nil {
				a.set(test.change)
			}
			if test.userID == "" {
				test.userID = sceneLinked
			}
			if test.agent == "" {
				test.agent = plasmaAgent
			}

			counts := a.p.countsAsPerson(test.userID)
			word, _ := decoded(t, a.call(http.MethodGet, "/api/v1/access", test.userID, davesLaptop, test.agent, nil))["app"].(map[string]any)
			if test.told && counts {
				require.Equal(t, achPlasma, word["earn"])
			} else {
				require.NotContains(t, word, "earn")
			}
			require.Equal(t, 0, a.writesOf(kvAppAchievements), "being told is not earning")
		})
	}
}

func TestAnAppAchievementThatCannotBeKeptIsGivenLater(t *testing.T) {
	a := newAppCheckScene(t, appCheckReport)
	a.earning()

	a.faults.lock.Lock()
	a.faults.writeFails[kvAppAchievements] = true
	a.faults.lock.Unlock()
	require.Equal(t, "verified", decoded(t, a.prove(t, sceneLinked, davesPhone, officialPhone, appSite))["state"], "the check does not depend on it")

	// Not asked again at every reading.
	tried := a.readsOf(kvAppAchievements)
	a.appWordOf(t, "/api/v1/access", sceneLinked, davesPhone)
	require.Equal(t, tried, a.readsOf(kvAppAchievements))

	a.faults.lock.Lock()
	a.faults.writeFails[kvAppAchievements] = false
	a.faults.lock.Unlock()
	a.advance(appAchievementRetry)
	a.appWordOf(t, "/api/v1/access", sceneLinked, davesPhone)
	require.Contains(t, a.earned(t)[achAndroid], sceneLinked)
}

// Before the first reading of the store this node does not know who has one,
// so it neither gives one nor tells of one.
func TestNoAppAchievementBeforeTheStoreIsRead(t *testing.T) {
	a := newDesktopScene(t, appCheckReport, "")
	a.set(func(cfg *configuration) { cfg.EnableAchievements = true })

	require.NotContains(t, a.wordFor(t, "/api/v1/access", sceneLinked, davesLaptop, plasmaAgent), "earn")
	a.prove(t, sceneLinked, davesPhone, officialPhone, appSite)
	require.Equal(t, 0, a.writesOf(kvAppAchievements))

	a.faults.lock.Lock()
	a.faults.readFails[kvAppAchievements] = true
	a.faults.lock.Unlock()
	a.p.refreshAwardDocs(true)
	require.NotContains(t, a.wordFor(t, "/api/v1/access", sceneLinked, davesLaptop, plasmaAgent), "earn")
}

// Two nodes over one store: what another wrote in between stays, and somebody
// it was first with keeps their first time.
func TestAppAchievementsOfTwoNodes(t *testing.T) {
	a := newAppCheckScene(t, appCheckReport)
	a.earning()

	a.faults.lock.Lock()
	a.store[kvAppAchievements] = []byte(`{"v":1,"families":{"android":{"uid-bob":5,"` + sceneLinked + `":6},"plasma":{"uid-bob":7}}}`)
	a.faults.lock.Unlock()
	a.prove(t, sceneLinked, davesPhone, officialPhone, appSite)

	want := map[string]map[string]int64{achAndroid: {"uid-bob": 5, sceneLinked: 6}, achPlasma: {"uid-bob": 7}}
	require.Equal(t, want, a.earned(t))
	require.Equal(t, want, a.p.provenApps(), "and this node has the store's")
	require.Equal(t, 0, a.writesOf(kvAppAchievements))
}

func TestADamagedListOfAppAchievementsIsKeptAside(t *testing.T) {
	a := newAppCheckScene(t, appCheckReport)
	a.faults.lock.Lock()
	a.store[kvAppAchievements] = []byte(`{"v":1,"families":{"android":`)
	a.faults.lock.Unlock()
	a.earning()

	require.Equal(t, `{"v":1,"families":{"android":`, string(a.store[kvQuarantinePrefix+kvAppAchievements]))
	a.prove(t, sceneLinked, davesPhone, officialPhone, appSite)
	require.Equal(t, map[string]map[string]int64{achAndroid: {sceneLinked: a.now.UnixMilli()}, achPlasma: {}}, a.earned(t))

	later, ok := decodeAppAchievements([]byte(`{"v":2,"families":{"android":{"uid-x":1}}}`))
	require.False(t, ok, "a later build's is not this one's to read")
	require.Empty(t, later.Families[achAndroid])
}

func TestTheListOfAppAchievementsHasARoof(t *testing.T) {
	a := newAppCheckScene(t, appCheckReport)
	full := map[string]int64{}
	for i := range maxAppAchievementPeople {
		full[fmt.Sprintf("uid-%026d", i)] = int64(1_900_000_000_000 + i)
	}
	encoded, err := json.Marshal(appAchievementsDoc{Version: 1, Families: map[string]map[string]int64{achAndroid: full, achPlasma: full}})
	require.NoError(t, err)
	require.Less(t, len(encoded), 1<<20)
	a.faults.lock.Lock()
	a.store[kvAppAchievements] = encoded
	a.faults.lock.Unlock()
	a.earning()

	require.Equal(t, "verified", decoded(t, a.prove(t, sceneLinked, davesPhone, officialPhone, appSite))["state"])
	require.NotContains(t, a.wordFor(t, "/api/v1/access", sceneLinked, davesLaptop, plasmaAgent), "earn", "nobody is sent for what there is no room for")
	require.Equal(t, 0, a.writesOf(kvAppAchievements))

	// One app's being full is nothing to the other.
	a.faults.lock.Lock()
	a.store[kvAppAchievements], err = json.Marshal(appAchievementsDoc{Version: 1, Families: map[string]map[string]int64{achPlasma: full}})
	a.faults.lock.Unlock()
	require.NoError(t, err)
	a.p.refreshAwardDocs(true)
	a.wordFor(t, "/api/v1/access", sceneLinked, davesPhone, mattyAgent)
	require.Contains(t, a.earned(t)[achAndroid], sceneLinked)
}

// The two on the boards: last in the catalogue, one step each, held by the
// people who proved them and count now, and gone with the switches they need.
func TestAppAchievementsOnTheBoards(t *testing.T) {
	p, store, _ := achievementWorld(t, []string{"uid-bob", "uid-dave", "uid-gone"}, "uid-gone")
	seedTable(t, store, kvStatsTotals, statTable{"videokey-bob": {Seconds: 20 * hour}})
	store[kvAppAchievements] = []byte(`{"v":1,"families":{"android":{"uid-bob":1,"uid-dave":2,"uid-gone":3},"plasma":{"uid-dave":4}}}`)
	p.refreshAwardDocs(true)

	current := refreshAchievements(p, time.Now())
	kinds := current.AchievementKinds
	require.Equal(t, []achievementKind{
		{ID: achAndroid, Name: "Matty for Android", Unit: unitApp, Tiers: []int64{1}},
		{ID: achPlasma, Name: "Matty Plasma", Unit: unitApp, Tiers: []int64{1}},
	}, kinds[len(kinds)-2:])
	require.Equal(t, "Official Matty for Android", stepName(kinds[len(kinds)-2], 1))
	require.Equal(t, "Official Matty Plasma", stepName(kinds[len(kinds)-1], 1))
	require.Equal(t, map[string]map[string]int{
		"uid-bob":  {achStreamed: 1, achAndroid: 1},
		"uid-dave": {achAndroid: 1, achPlasma: 1},
	}, tiersOf(current))

	mine := func(userID string) map[string]achievementProgress {
		recorder := httptest.NewRecorder()
		p.handleAchievementsMine(recorder, userID)
		var answer achievementsMineResponse
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer))
		byID := map[string]achievementProgress{}
		for _, progress := range answer.Progress {
			byID[progress.ID] = progress
		}

		return byID
	}
	require.Equal(t, achievementProgress{ID: achAndroid, Value: 1}, mine("uid-bob")[achAndroid])
	require.Equal(t, achievementProgress{ID: achPlasma, Next: 1}, mine("uid-bob")[achPlasma])

	cfg := p.getConfiguration().Clone()
	cfg.AppCheck = appCheckOff
	p.setConfiguration(cfg)
	require.Equal(t, map[string]map[string]int{"uid-bob": {achStreamed: 1}}, tiersOf(refreshAchievements(p, time.Now())), "with the check off")
	require.NotContains(t, mine("uid-bob"), achAndroid)
	require.True(t, p.achievementFamilyIDs(cfg)[achPlasma], "a choice made for one stays a choice")

	cfg = cfg.Clone()
	cfg.AppCheck = appCheckReport
	p.setConfiguration(cfg)
	require.Equal(t, 1, tiersOf(refreshAchievements(p, time.Now()))["uid-dave"][achPlasma], "back on, nothing lost")

	// Where every computer is refused, nobody is told to open Matty Plasma.
	cfg = cfg.Clone()
	cfg.AppCheck = appCheckRequire
	p.setConfiguration(cfg)
	require.Equal(t, map[string]int{achAndroid: 1}, tiersOf(refreshAchievements(p, time.Now()))["uid-dave"])
	require.NotContains(t, mine("uid-bob"), achPlasma)
	require.Contains(t, mine("uid-bob"), achAndroid)
	cfg = cfg.Clone()
	cfg.DesktopAppCheck = desktopCheckSigned
	p.setConfiguration(cfg)
	require.Equal(t, 1, tiersOf(refreshAchievements(p, time.Now()))["uid-dave"][achPlasma])
}

// While Broadcast Box cannot be reached the last figures stand, and whoever
// has proved an app since is put on them.
func TestAppAchievementsShowDuringAnOutage(t *testing.T) {
	p, store, _ := achievementWorld(t, []string{"uid-bob", "uid-dave"})
	seedTable(t, store, kvStatsTotals, statTable{"videokey-bob": {Seconds: 20 * hour}})
	p.refreshAwardDocs(true)
	require.Equal(t, map[string]map[string]int{"uid-bob": {achStreamed: 1}}, tiersOf(refreshAchievements(p, time.Now())))
	before := p.achievementFacts

	store[kvAppAchievements] = []byte(`{"v":1,"families":{"android":{"uid-bob":1,"uid-dave":2}}}`)
	p.refreshAwardDocs(true)
	cfg := p.getConfiguration()
	p.noteOnceHolders(cfg, p.newPollPeople())
	current := &snapshot{}
	p.addAchievements(current, cfg)
	require.Equal(t, map[string]map[string]int{
		"uid-bob":  {achStreamed: 1, achAndroid: 1},
		"uid-dave": {achAndroid: 1},
	}, tiersOf(current))
	require.NotContains(t, before.linked, "uid-dave", "a reader's copy is left as it was")
}

// At most maxAchievementHolders people are on the boards, and no more are
// looked up at each poll: those with hours first.
func TestPeopleWithHoursKeepTheirPlaceAmongManyApps(t *testing.T) {
	p, store, _ := achievementWorld(t, nil)
	apps := map[string]int64{}
	for i := range maxAchievementHolders + 40 {
		apps[fmt.Sprintf("uid-%04d", i)] = 1
	}
	raw, err := json.Marshal(appAchievementsDoc{Version: 1, Families: map[string]map[string]int64{achAndroid: apps}})
	require.NoError(t, err)
	store[kvAppAchievements] = raw
	p.refreshAwardDocs(true)

	looked := 0
	people := p.newPollPeople()
	people.linked = func(string) bool { looked++; return true }
	facts := achievementFigures{linked: map[string]bool{}, names: map[string]achievementName{}}
	for i := maxAchievementHolders; i < maxAchievementHolders+30; i++ {
		facts.linked[fmt.Sprintf("uid-%04d", i)] = true
	}
	people.resolve = newIdentityResolver(p)
	for userID := range apps {
		people.resolve.people[userID] = &model.User{Id: userID, Username: userID}
	}
	p.addOnceHolders(&facts, p.getConfiguration(), people)
	require.Len(t, facts.linked, maxAchievementHolders)
	require.Equal(t, maxAchievementHolders-30, looked)
	require.True(t, facts.linked["uid-0529"])
	require.True(t, facts.linked["uid-0469"])
	require.False(t, facts.linked["uid-0470"])
}
