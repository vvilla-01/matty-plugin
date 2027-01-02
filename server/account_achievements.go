package main

import (
	"errors"
	"slices"
)

// The achievements for connecting an account, one for each service: Steam,
// Twitch and Hytale. Like the one for free times they are worked out at every
// refresh and not stored: whoever has the service connected now holds its
// step, from before it was new too, and disconnecting takes it away. So
// "disconnecting deletes all of it" stays true, which Twitch's agreement asks
// for, and an account that moves to somebody else takes the step with it.
//
// A step says that its holder connected the service and never which account.
// That is still more than everybody is told: who has connected what is for
// whoever may open the panel (accounts_view.go), and a locked reader is told
// nothing of it, outside the panel included. The boards are open to everybody
// signed in, so a locked reader is sent them without these families
// (withoutAccounts). The one thing that reaches everybody is what somebody
// chose to show beside their own name.
//
// A service that is switched off shows nobody connected anywhere, and has no
// achievement either.

const (
	achSteam  = accountSteam
	achTwitch = "twitch"
	achHytale = accountHytale
)

// accountAchievements is the catalogue's part for the services: one step
// each, held or not.
var accountAchievements = []achievementKind{
	{ID: achSteam, Name: "Steam", Unit: unitAccount, Tiers: []int64{1}},
	{ID: achTwitch, Name: "Twitch", Unit: unitAccount, Tiers: []int64{1}},
	{ID: achHytale, Name: "Hytale", Unit: unitAccount, Tiers: []int64{1}},
}

// isAccountFamily is whether a family is one of accountAchievements.
func isAccountFamily(id string) bool {
	return slices.ContainsFunc(accountAchievements, func(kind achievementKind) bool { return kind.ID == id })
}

// accountFamilies is the part of accountAchievements this server shows: the
// services that are on, while achievements are.
func (c *configuration) accountFamilies() []achievementKind {
	if !c.EnableAchievements {
		return nil
	}

	on := map[string]bool{achSteam: c.steamOn(), achTwitch: c.twitchLiveOn(), achHytale: c.hytaleOn()}

	var kinds []achievementKind
	for _, kind := range accountAchievements {
		if on[kind.ID] {
			kinds = append(kinds, kind)
		}
	}

	return kinds
}

// connectedFigures is who has connected each service that is on, by family.
// It is asked of what the services' own loops hold in memory, and of the store
// only until they have read it once. before stands for a service whose list
// cannot be read just now. The answer is made anew and never changed, so a
// reader may keep it.
func (p *Plugin) connectedFigures(cfg *configuration, before map[string]map[string]bool) map[string]map[string]bool {
	connected := map[string]map[string]bool{}
	for _, kind := range cfg.accountFamilies() {
		var people map[string]bool
		var err error
		switch kind.ID {
		case achSteam:
			people, err = p.accounts().connectedNow(steamProvider)
		case achHytale:
			people, err = p.accounts().connectedNow(hytaleProvider)
		case achTwitch:
			people, err = p.twitchLive().connectedNow()
		}
		if err != nil {
			people = before[kind.ID]
		}
		connected[kind.ID] = people
	}

	return connected
}

// connectedNow is who has connected a service, as GET /accounts has it:
// nobody blocked, and nobody at all while the stored list will not decode. An
// error is a store that did not answer.
func (s *accountsStore) connectedNow(prov *accountProvider) (map[string]bool, error) {
	s.lock.Lock()
	service := s.serviceLocked(prov)
	doc, bad := service.links, service.bad
	s.lock.Unlock()

	if bad {
		return nil, nil
	}
	if doc == nil {
		// The first poll after a start can come before the loop's first step.
		// What is read here is not kept for the loop: its own read comes with
		// who of these people still has an account.
		read, _, err := s.plugin.readAccountLinks(prov)
		switch {
		case errors.Is(err, errAccountLinksUnreadable):
			// Setting it aside is the loop's.
			return nil, nil
		case err != nil:
			return nil, err
		}
		doc = read
	}

	people := make(map[string]bool, len(doc.Users))
	for userID := range doc.Users {
		if _, blocked := doc.Blocked[userID]; !blocked {
			people[userID] = true
		}
	}

	return people, nil
}

// connectedNow is the same for Twitch.
func (s *twitchStore) connectedNow() (map[string]bool, error) {
	links, err := s.cachedLinks()
	switch {
	case errors.Is(err, errTwitchLinksUnreadable):
		return nil, nil
	case err != nil:
		return nil, err
	}

	people := make(map[string]bool, len(links.Users))
	for userID := range channelsOf(links) {
		people[userID] = true
	}

	return people, nil
}

// withoutAccounts is the boards as a locked reader is sent them: with no word
// of the achievements for connected accounts, as if this server had none.
// Somebody who holds nothing else is not named. The version is the boards' own,
// which is what the snapshot tells everybody to read again by. False is a
// server that has none, whose boards are the same for everybody.
func (v *boardsView) withoutAccounts() (*boardsView, bool) {
	isAccount := func(kind boardsKind) bool { return isAccountFamily(kind.ID) }
	if !slices.ContainsFunc(v.AchievementKinds, isAccount) {
		return v, false
	}

	open := *v
	open.AchievementKinds = slices.DeleteFunc(slices.Clone(v.AchievementKinds), isAccount)

	open.Achievements = nil
	for _, holder := range v.Achievements {
		holder.Have = slices.DeleteFunc(slices.Clone(holder.Have), func(step achievementStep) bool { return isAccountFamily(step.ID) })
		if len(holder.Have) > 0 {
			open.Achievements = append(open.Achievements, holder)
		}
	}

	open.People = make(map[string]boardsPerson, len(v.People))
	for userID, person := range v.People {
		rows := make([]awardRow, 0, len(person.Rows))
		for _, row := range person.Rows {
			if row.Kind == rowAchievements {
				row.Steps = slices.DeleteFunc(slices.Clone(row.Steps), func(step awardStep) bool { return isAccountFamily(step.ID) })
				if len(row.Steps) == 0 {
					continue
				}
			}
			rows = append(rows, row)
		}
		if len(rows) > 0 {
			open.People[userID] = boardsPerson{Rows: rows}
		}
	}

	return &open, true
}
