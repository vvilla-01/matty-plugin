package main

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/vvilla-01/matty-plugin/server/release"
)

// The achievements for Matty's official apps, one for each: Matty for
// Android and Matty Plasma. They are not worked out from hours like the
// others (achievements.go) but proved: the app check (app_check.go) reads the
// proof, and an app that shows it is Matty's own signed build gives its
// person the achievement. So they need Check the Matty app, and say no more
// than it does: what a phone's proof is worth, and how much less a
// computer's is, is in docs/security.md.
//
// Matty's own signature is what counts here, and not every build the check
// accepts: one signed with one of More signing certificates passes the check
// and is somebody's own, and the development build's allowances give nothing.
// Which phones may pass is the check's to say, so one that runs its owner's
// system, by a boot key an admin added, earns with Matty's own build. And a
// computer that is not approved, or a server where no computer passes, still
// sees a signed release for what it is.
//
// app_achievements holds who has proved which and when, and nothing of the
// phone or the computer. Once earned they stay: they are for having used the
// app, and a verdict lasts 30 days at most. A person who no longer counts,
// or a check that is switched off, only hides them, as with every other
// family. It is read and kept with the award choices (awards.go).

const (
	kvAppAchievements = "app_achievements"

	appAchievementsVersion = 1

	// For each app: two short entries a person, so well under a megabyte. A
	// full family is neither offered nor given to anybody else.
	maxAppAchievementPeople = 5000

	// The rest between two tries at writing one, on this node: Matty reads
	// /access every few minutes, and a store that refuses is not asked each
	// time.
	appAchievementRetry = time.Minute
)

// appAchievements is the catalogue's part for the apps: one step each, held
// or not.
var appAchievements = []achievementKind{
	{ID: achAndroid, Name: "Matty for Android", Unit: unitApp, Tiers: []int64{1}},
	{ID: achPlasma, Name: "Matty Plasma", Unit: unitApp, Tiers: []int64{1}},
}

// appAchievementsDoc is app_achievements: for each family, who proved it and
// when, in milliseconds.
type appAchievementsDoc struct {
	Version  int                         `json:"v"`
	Families map[string]map[string]int64 `json:"families"`
}

// decodeAppAchievements reads app_achievements. False is bytes that will not
// decode, or that a later build wrote; nothing at all is an empty document.
func decodeAppAchievements(raw []byte) (*appAchievementsDoc, bool) {
	doc := &appAchievementsDoc{Version: appAchievementsVersion}
	ok := true
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, doc); err != nil || doc.Version > appAchievementsVersion {
			doc, ok = &appAchievementsDoc{Version: appAchievementsVersion}, false
		}
	}

	if doc.Families == nil {
		doc.Families = map[string]map[string]int64{}
	}
	for _, kind := range appAchievements {
		if doc.Families[kind.ID] == nil {
			doc.Families[kind.ID] = map[string]int64{}
		}
	}

	return doc, ok
}

// installAppAchievements makes these stored bytes this node's copy. Bytes that
// will not decode are copied aside once and read as nobody proved anything:
// each app gives its own back when it next proves itself or reads /access.
// The caller holds the documents' io, as for installAwardPrefs.
func (p *Plugin) installAppAchievements(raw []byte) {
	doc, ok := decodeAppAchievements(raw)
	if !ok && p.noteBadDocument(kvAppAchievements, raw) {
		p.API.LogError("Who earned the achievements for Matty's apps could not be read, so they are gone until each app proves itself again",
			"key", kvAppAchievements, "bytes", len(raw), "quarantine_key", kvQuarantinePrefix+kvAppAchievements)
	}

	a := p.awards()
	a.lock.Lock()
	a.apps = doc.Families
	a.lock.Unlock()
}

// provenApps is this node's copy: for each family, who proved it. It is
// replaced whole and never changed, so a reader may keep it.
func (p *Plugin) provenApps() map[string]map[string]int64 {
	a := p.awards()
	a.lock.Lock()
	defer a.lock.Unlock()

	return a.apps
}

// appAchievementsOn is whether the apps' achievements are given and shown:
// achievements are, and the check that proves an app is on.
func (c *configuration) appAchievementsOn() bool {
	return c.EnableAchievements && c.appCheckMode() != appCheckOff
}

// appFamilies is the part of appAchievements this server shows: all of it
// while appAchievementsOn, but for Matty Plasma where the check refuses every
// computer, since such a Matty shows nothing of this plugin and nobody could
// earn it.
func (c *configuration) appFamilies() []achievementKind {
	switch {
	case !c.appAchievementsOn():
		return nil
	case c.appCheckMode() == appCheckRequire && c.desktopCheckMode() == desktopCheckOff:
		return appAchievements[:1]
	default:
		return appAchievements
	}
}

// appMissing is whether this node knows of no app achievement of somebody's
// that there is room for, and whether one can be written now: not before the
// first reading of who has which, nor just after a write that failed.
func (a *awardDocs) appMissing(family, userID string) (missing, ready bool) {
	a.lock.Lock()
	defer a.lock.Unlock()

	people := a.apps[family]
	_, has := people[userID]

	return !has && len(people) < maxAppAchievementPeople, a.loaded && !a.now().Before(a.appsAfter)
}

// appToEarn is what /access and /me tell a computer's Matty it can earn with
// a proof for that alone. Only where the check is on and no computer passes:
// where some do, Matty proves itself anyway, and a phone does so wherever the
// check is on. Not where the check refuses every computer (appFamilies).
func (p *Plugin) appToEarn(userID, agent string, cfg *configuration) string {
	if !strings.HasPrefix(agent, mattyUserAgent) || !strings.Contains(agent, desktopUserAgent) ||
		!cfg.appAchievementsOn() || cfg.appCheckMode() == appCheckRequire || cfg.desktopCheckMode() != desktopCheckOff {
		return ""
	}
	if missing, ready := p.awards().appMissing(achPlasma, userID); !missing || !ready || !p.countsAsPerson(userID) {
		return ""
	}

	return achPlasma
}

// officialAppOf is the family a verdict proves, or "": the app is Matty's
// own, by the signature the proof showed.
func officialAppOf(result *appCheckResult) string {
	switch {
	case result == nil:
		return ""
	case result.Desktop && (result.Signed || result.Verified):
		// Verified alone is a verdict from before 4.14.0. A computer passes
		// with Matty's own two certificates, or not at all.
		return achPlasma
	case result.Verified && !result.Development && result.Package == mattyPackage && result.Digest == release.OfficialRSASHA256:
		return achAndroid
	default:
		return ""
	}
}

// earnAppAchievement gives somebody the achievement for an app they have just
// proved, once. False is one that is still owed to them, because it could not
// be written: a kept verdict gives it at a later reading of /access, and a
// proof that leaves none has to be sent again.
func (p *Plugin) earnAppAchievement(family, userID string, cfg *configuration) (settled bool) {
	if family == "" || userID == "" || !cfg.appAchievementsOn() {
		return true
	}

	a := p.awards()
	if missing, _ := a.appMissing(family, userID); !missing || !p.countsAsPerson(userID) {
		return true
	}

	a.io.Lock()
	defer a.io.Unlock()

	// Asked again: the request this one waited behind may have just given it,
	// or found that the store refuses.
	if missing, ready := a.appMissing(family, userID); !missing || !ready {
		return !missing
	}

	var written []byte
	err := p.casUpdate(kvAppAchievements, func(raw []byte) ([]byte, error) {
		written = nil

		doc, ok := decodeAppAchievements(raw)
		if !ok {
			p.noteBadDocument(kvAppAchievements, raw)
			p.API.LogWarn("Starting a fresh list of who earned the achievements for Matty's apps; the unreadable one is kept aside",
				"quarantine_key", kvQuarantinePrefix+kvAppAchievements)
		}

		people := doc.Families[family]
		if _, has := people[userID]; has || len(people) >= maxAppAchievementPeople {
			// Another node was first, or gave the last place away.
			written = raw

			return nil, nil
		}
		people[userID] = a.now().UnixMilli()
		if len(people) == maxAppAchievementPeople {
			p.API.LogWarn("Nobody else can earn this achievement for one of Matty's apps: its list is full", "family", family, "people", len(people))
		}

		doc.Version = appAchievementsVersion
		next, err := json.Marshal(doc)
		written = next

		return next, err
	})
	if err != nil {
		a.lock.Lock()
		a.appsAfter = a.now().Add(appAchievementRetry)
		a.lock.Unlock()
		p.API.LogWarn("Could not keep an achievement for one of Matty's apps", "family", family, "error", err.Error())

		return false
	}

	// The next poll puts it on the boards.
	p.installAppAchievements(written)

	return true
}

// addAppHolders puts on the figures whoever holds an app's achievement and is
// not there for anything else. Nobody ever leaves app_achievements, so it
// stops at the most people the boards take (maxAchievementHolders), the ones
// who hold other steps first.
func (p *Plugin) addAppHolders(facts *achievementFigures, cfg *configuration, people *pollPeople) {
	facts.apps = p.provenApps()

	holders := map[string]bool{}
	for _, kind := range cfg.appFamilies() {
		for userID := range facts.apps[kind.ID] {
			holders[userID] = true
		}
	}

	for _, userID := range slices.Sorted(maps.Keys(holders)) {
		if len(facts.linked) >= maxAchievementHolders {
			return
		}
		if !facts.linked[userID] {
			facts.addPerson(userID, people)
		}
	}
}

// noteAppHolders is addAppHolders for a poll that reached no Broadcast Box and
// so gathered no figures: the last ones stand, and whoever has proved an app
// since is put on them.
func (p *Plugin) noteAppHolders(cfg *configuration, people *pollPeople) {
	if !cfg.appAchievementsOn() {
		return
	}

	p.achievementsLock.Lock()
	facts := p.achievementFacts
	p.achievementsLock.Unlock()

	// Copies: a reader may hold the maps there are.
	facts.linked, facts.names = maps.Clone(facts.linked), maps.Clone(facts.names)
	if facts.linked == nil {
		facts.linked, facts.names = map[string]bool{}, map[string]achievementName{}
	}
	p.addAppHolders(&facts, cfg, people)

	p.achievementsLock.Lock()
	p.achievementFacts = facts
	p.achievementsLock.Unlock()
}
