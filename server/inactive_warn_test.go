package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

// The warnings before an inactive account loses its password and before it is
// deactivated (inactive_warn.go): who gets one when, what it says, that nothing
// is done before the day it names, and that nobody gets one twice.

const inactiveDay = 24 * time.Hour

// inactiveWarnedSteps is a scene as the settings are on a new server, with the
// day's wait over: the password goes after thirty days and the account after
// sixty, and a warning goes out seven days before each.
func inactiveWarnedSteps(t *testing.T) *inactiveScene {
	t.Helper()
	s := newInactiveScene(t)
	s.configure(func(c *configuration) { c.InactiveDays, c.InactiveDeactivateDays, c.InactiveWarn = 0, 0, true })
	require.Equal(t, inactiveStart.Add(inactiveDay).UnixMilli(), s.status().StartsAt, "warnings start no wait")
	s.goOn(inactiveDay)

	return s
}

// warnings are whose owners were warned since it was last asked.
func (s *inactiveScene) warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for _, message := range s.warned {
		id, _, _ := strings.Cut(message, ": ")
		ids = append(ids, id)
	}
	s.warned = nil

	return ids
}

func (s *inactiveScene) state() inactiveState {
	state, _, err := s.p.inactiveStateNow()
	require.NoError(s.t, err)

	return state
}

func (s *inactiveScene) used(id string) {
	s.edit(id, func(p *fakeInactivePerson) { p.SessionAt = s.clock.UnixMilli() })
}

func TestHowManyDaysAheadPeopleAreWarned(t *testing.T) {
	require.Equal(t, true, manifestDefaults(t)["InactiveWarn"])
	require.EqualValues(t, 7, manifestDefaults(t)["InactiveWarnDays"])
	for _, c := range []struct {
		on              bool
		set, days, want int
	}{
		{true, 0, 0, 7}, {true, -3, 0, 7}, {true, 7, 30, 7}, {true, 1, 30, 1}, {true, 14, 30, 14},
		{true, 40, 30, 15}, {true, 7, 7, 3}, {true, 7, 3, 3}, {true, 7, 13, 6}, {true, 7, 14, 7},
		{false, 7, 30, 0},
	} {
		cfg := configuration{InactiveWarn: c.on, InactiveWarnDays: c.set, InactiveDays: c.days}
		require.Equal(t, c.want, cfg.inactiveWarnDays(), "%+v", c)
	}
}

// The whole of it: seven days before the password goes its owner is told, and
// again seven days before the account does.
func TestAnOwnerIsWarnedAWeekBeforeEachStep(t *testing.T) {
	s := inactiveWarnedSteps(t)
	s.lastUsed("uid-bob", "bob", 0).Zone = "Pacific/Auckland" // thirteen hours ahead: a day later there
	last := s.now()
	day := func(n int) int64 { return last.AddDate(0, 0, n).UnixMilli() }

	status := s.status()
	require.Equal(t, 7, status.WarnDays)
	require.Equal(t, []inactiveNext{{UserID: "uid-bob", Username: "bob", Last: day(0), WarnAt: day(23), PasswordAt: day(30), At: day(60)}}, status.Next)

	s.goOn(23*inactiveDay - inactiveJobEvery)
	require.Empty(t, s.warned)
	s.jump(inactiveJobEvery)
	require.Equal(t, 1, s.status().WarningsDue)
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"uid-bob: " + strings.Join([]string{
		"Hi @bob,",
		"",
		"Nobody has used your account here since 23 December 2026. If that stays so, **your password is reset on 22 January 2027** and you are signed out everywhere.",
		"",
		"**To keep your account as it is, open the chat before then**, in any app or in the browser. If you are reading this in the chat and not in an email, you have just done that.",
		"",
		"After the reset, you choose a new password with \"Forgot your password?\" on the sign-in page. If nobody uses the account by 21 February 2027, it is deactivated, and then only an admin can let you back in.",
	}, "\n")}, s.warned)
	require.Equal(t, []string{"uid-bob"}, s.warnings())
	status = s.status()
	require.Zero(t, status.WarningsDue)
	require.Equal(t, inactiveNext{UserID: "uid-bob", Username: "bob", Last: day(0), WarnedAt: day(23), PasswordAt: day(30), At: day(60)}, status.Next[0])

	s.goOn(7*inactiveDay - inactiveJobEvery)
	require.Empty(t, s.asks())
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
	require.Equal(t, inactiveNext{UserID: "uid-bob", Username: "bob", Last: day(0), Reset: true, WarnAt: day(53), At: day(60)}, s.status().Next[0])

	s.goOn(23*inactiveDay - inactiveJobEvery)
	require.Empty(t, s.warnings())
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"uid-bob: " + strings.Join([]string{
		"Hi @bob,",
		"",
		"Nobody has used your account here since 23 December 2026, and its password has been reset. If you do not come back, **your account is deactivated on 21 February 2027**, and then only an admin can let you back in.",
		"",
		"**To keep it, choose a new password before then** with \"Forgot your password?\" on the sign-in page, and sign in.",
	}, "\n")}, s.warned)
	require.Equal(t, inactiveNext{UserID: "uid-bob", Username: "bob", Last: day(0), Reset: true, WarnedAt: day(53), At: day(60)}, s.status().Next[0])

	s.goOn(7*inactiveDay - inactiveJobEvery)
	require.Empty(t, s.asks())
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"deactivate uid-bob"}, s.asks())
	s.goOn(inactiveDay)
	require.Len(t, s.warned, 1)
	require.Len(t, s.told, 2, "the admins are told of the two steps, not of the warnings")
	require.Empty(t, s.state().Warned)
}

// Who is overdue when this is switched on has the days from the warning, and
// nobody is written to while the admin still has the first day to think.
func TestWhoIsOverdueIsWarnedFirst(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-old", "old", 90)
	s.person("uid-month", "month", 45)
	s.person("uid-week", "week", 29)
	s.person("uid-sso", "sso", 90).AuthService = "gitlab"
	s.person("uid-new", "new", 3)
	s.configure(func(c *configuration) { c.EnableInactiveAccounts = false })
	s.configure(func(c *configuration) { c.InactiveDays, c.InactiveDeactivateDays, c.InactiveWarn = 30, 60, true })
	then := inactiveStart.Add(inactiveDay)
	week := then.AddDate(0, 0, 7).UnixMilli()

	check := func(status inactiveStatus) {
		require.Equal(t, 4, status.WarningsDue)
		require.Zero(t, status.Due+status.PasswordsDue)
		require.Equal(t, []string{"old", "sso", "month", "week", "new"}, inactiveNames(status))
		require.Equal(t, inactiveNext{UserID: "uid-old", Username: "old", Last: inactiveDaysAgo(90), WarnAt: then.UnixMilli(), PasswordAt: week, At: week}, status.Next[0])
		require.Equal(t, week, status.Next[2].PasswordAt)
		require.Equal(t, inactiveStart.AddDate(0, 0, 15).UnixMilli(), status.Next[2].At)
	}
	check(s.status())
	s.configure(func(c *configuration) { c.EnableInactiveAccounts = true })
	check(s.status())

	s.goOn(inactiveDay - inactiveJobEvery)
	require.Empty(t, s.warned)
	s.goOn(inactiveJobEvery)
	require.Len(t, s.warned, 4)
	require.Contains(t, s.warned[0], "uid-old: Hi @old,\n\nNobody has used your account here since 22 September 2026. If that stays so, **your account is deactivated on 29 December 2026**, and then only an admin can let you back in.\n\n**To keep your account as it is, open the chat")
	require.Contains(t, s.warned[1], "uid-sso: Hi @sso,\n\nNobody has used your account here since 22 September 2026. If that stays so, **your account is deactivated on 29 December 2026**, and")
	require.Contains(t, s.warned[2], "**your password is reset on 29 December 2026**")
	require.Contains(t, s.warned[2], "**it is deactivated on 5 January 2027**", "too soon after for another warning")
	require.Contains(t, s.warned[3], "**your password is reset on 29 December 2026**")
	s.warnings()

	s.goOn(7*inactiveDay - inactiveJobEvery)
	require.Empty(t, s.asks())
	require.Empty(t, s.warnings())
	s.goOn(inactiveJobEvery)
	require.ElementsMatch(t, []string{"erase uid-old", "deactivate uid-old", "deactivate uid-sso", "erase uid-month", "erase uid-week"}, s.asks())
	s.goOn(7 * inactiveDay)
	require.Equal(t, []string{"deactivate uid-month"}, s.asks())
	require.Empty(t, s.warnings())
}

func TestSomebodyBackAfterTheWarningStartsAfresh(t *testing.T) {
	s := inactiveWarnedSteps(t)
	s.lastUsed("uid-bob", "bob", 22)
	s.lastUsed("uid-carol", "carol", 22)
	s.goOn(inactiveDay)
	require.ElementsMatch(t, []string{"uid-bob", "uid-carol"}, s.warnings())

	s.goOn(3 * inactiveDay)
	s.used("uid-bob")
	s.edit("uid-carol", func(p *fakeInactivePerson) { p.PostedAt = s.clock.UnixMilli() }) // which the first read does not see
	back := s.now()
	s.goOn(23*inactiveDay - inactiveJobEvery)
	require.Empty(t, s.asks())
	require.Empty(t, s.warnings())
	require.Equal(t, back.AddDate(0, 0, 30).UnixMilli(), s.status().Next[0].PasswordAt)
	s.goOn(inactiveJobEvery)
	require.ElementsMatch(t, []string{"uid-bob", "uid-carol"}, s.warnings(), "it is another time away")
	s.goOn(7 * inactiveDay)
	require.ElementsMatch(t, []string{"erase uid-bob", "erase uid-carol"}, s.asks())
}

// A message that cannot be sent is tried again every day, names the same day
// each time, and holds nothing up.
func TestAWarningThatCannotBeSent(t *testing.T) {
	for _, what := range []string{"read uid-bob", "open uid-bob", "write uid-bob"} {
		s := inactiveWarnedSteps(t)
		last := s.now().AddDate(0, 0, -22)
		s.lastUsed("uid-bob", "bob", 22)
		s.refuse[what] = true
		s.goOn(inactiveDay)
		require.Empty(t, s.warned, what)
		next := s.status().Next[0]
		require.True(t, next.WarnFailed)
		require.Zero(t, next.WarnedAt)
		require.Equal(t, s.now().Add(inactiveDay).UnixMilli(), next.WarnAt, "tried again in a day")

		s.goOn(2 * inactiveDay)
		s.refuse[what] = false
		s.goOn(inactiveDay - inactiveJobEvery)
		require.Empty(t, s.warned)
		s.goOn(inactiveJobEvery)
		require.Len(t, s.warned, 1, what)
		require.Contains(t, s.warned[0], "**your password is reset on "+last.AddDate(0, 0, 30).Format(inactiveDateLayout)+"**")
		s.goOn(4 * inactiveDay)
		require.Len(t, s.warned, 1)
		require.Equal(t, []string{"erase uid-bob"}, s.asks())
	}

	s := inactiveWarnedSteps(t)
	s.lastUsed("uid-bob", "bob", 90)
	s.refuse["open uid-bob"] = true
	s.goOn(7 * inactiveDay)
	require.Empty(t, s.asks())
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
	require.Empty(t, s.warned)
}

// A plugin that ends between noting a warning and sending it, or before it
// could keep that it was sent, sends it a day later.
func TestAWarningIsNotLostWhenThePluginEnds(t *testing.T) {
	s := inactiveWarnedSteps(t)
	s.lastUsed("uid-bob", "bob", 23)
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"uid-bob"}, s.warnings())
	_, err := s.p.changeInactiveState(func(state *inactiveState) {
		noted := state.Warned["uid-bob"]
		noted.Sent = false
		state.Warned["uid-bob"] = noted
	})
	require.NoError(t, err)
	s.goOn(inactiveDay - inactiveJobEvery)
	require.Empty(t, s.warnings())
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"uid-bob"}, s.warnings())

	// Nothing is sent that cannot be noted.
	s = inactiveWarnedSteps(t)
	s.lastUsed("uid-bob", "bob", 23)
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"uid-bob"}, s.warnings())
	s.lastUsed("uid-carol", "carol", 23)
	s.onRead = func(id string) { s.faults.writeFails[kvInactiveState] = id != "" }
	s.goOn(inactiveDay)
	require.Empty(t, s.warnings())
	s.onRead, s.faults.writeFails[kvInactiveState] = nil, false
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"uid-carol"}, s.warnings())
}

func TestNobodyIsWarnedOnAGuess(t *testing.T) {
	// Back, or put on the list, after everybody was read.
	s := inactiveWarnedSteps(t)
	s.lastUsed("uid-bob", "bob", 23)
	s.lastUsed("uid-carol", "carol", 23)
	s.onRead = func(id string) {
		switch id {
		case "uid-bob":
			s.used("uid-bob")
		case "uid-carol":
			s.onRead = nil
			s.configure(func(c *configuration) { c.InactiveKeep = "carol" })
		}
	}
	s.goOn(inactiveJobEvery)
	require.Empty(t, s.warnings())
	s.goOn(8 * inactiveDay)
	require.Empty(t, s.warnings())
	require.Empty(t, s.asks())

	// The ones left alone.
	s = inactiveWarnedSteps(t)
	s.lastUsed("uid-boss", "boss", 90).Roles = "system_user system_admin"
	s.lastUsed("uid-robot", "robot", 90).Bot = true
	s.lastUsed("uid-script", "script", 90).Token = true
	s.lastUsed("uid-ldap", "ldap", 90).AuthService = "ldap"
	s.goOn(9 * inactiveDay)
	require.Empty(t, s.warnings())
	require.Empty(t, s.asks())
	status := s.status()
	require.Equal(t, []string{"script"}, status.ProgramNames, "it would be due")
	require.Zero(t, status.WarningsDue)
}

// Somebody who was warned and is put on the list keeps the day they were told
// when they leave it soon, and is warned again when that day has passed.
func TestTheListAndTheWarning(t *testing.T) {
	s := inactiveWarnedSteps(t)
	s.lastUsed("uid-bob", "bob", 23)
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"uid-bob"}, s.warnings())
	s.configure(func(c *configuration) { c.InactiveKeep = "bob" })
	s.goOn(2 * inactiveDay)
	s.configure(func(c *configuration) { c.InactiveKeep = "" })
	s.goOn(2 * inactiveDay)
	s.configure(func(c *configuration) { c.InactiveKeep = "bob" })
	s.goOn(20 * inactiveDay)
	require.Empty(t, s.warnings())
	require.Empty(t, s.asks())
	s.configure(func(c *configuration) { c.InactiveKeep = "" })
	s.goOn(inactiveDay - inactiveJobEvery)
	require.Empty(t, s.warnings())
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"uid-bob"}, s.warnings())
	s.goOn(7*inactiveDay - inactiveJobEvery)
	require.Empty(t, s.asks())
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
}

// Something that comes a little later than the warning said needs no other
// warning, and something that comes much later does. It is much later too when
// the server was away on the day itself, also for somebody who was overdue.
func TestAnOutageAfterTheWarning(t *testing.T) {
	for _, c := range []struct {
		unused int
		outage time.Duration
		again  bool
		after  time.Duration // from the first warning to what it warned of
	}{
		{23, 5 * time.Hour, false, 7*inactiveDay + 5*time.Hour},
		{23, 25 * time.Hour, false, 8*inactiveDay + time.Hour},
		{23, 10 * inactiveDay, true, 17*inactiveDay + 30*time.Minute},
		{35, 5 * time.Hour, false, 7 * inactiveDay},
		{35, 25 * time.Hour, false, 7 * inactiveDay},
		{35, 7*inactiveDay - time.Hour, false, 7*inactiveDay + 11*time.Hour + 30*time.Minute},
		{35, 10 * inactiveDay, true, 17*inactiveDay + 30*time.Minute},
		{90, 5 * time.Hour, false, 7 * inactiveDay},
		{90, 7*inactiveDay - time.Hour, false, 7*inactiveDay + 11*time.Hour + 30*time.Minute},
		{90, 10 * inactiveDay, true, 17*inactiveDay + 30*time.Minute},
		{90, 40 * inactiveDay, true, 47*inactiveDay + 30*time.Minute},
	} {
		t.Run(fmt.Sprintf("%d days unused, away for %v", c.unused, c.outage), func(t *testing.T) {
			s := inactiveWarnedSteps(t)
			s.lastUsed("uid-bob", "bob", c.unused)
			s.goOn(inactiveJobEvery)
			require.Equal(t, []string{"uid-bob"}, s.warnings())
			warned := s.now()

			s.jump(c.outage)
			var asks []string
			for len(asks) == 0 && s.now().Sub(warned) < 60*inactiveDay {
				s.goOn(inactiveJobEvery)
				asks = s.asks()
			}
			want := []string{"erase uid-bob"}
			if c.unused >= 60 {
				want = append(want, "deactivate uid-bob")
			}
			require.Equal(t, want, asks)
			require.Equal(t, c.after, s.now().Sub(warned))
			require.Equal(t, c.again, len(s.warnings()) == 1)
		})
	}
}

// A server that is off every night or every weekend does not put off for ever
// what it warned of.
func TestOutagesThatComeAgainAndAgain(t *testing.T) {
	for name, c := range map[string]struct{ on, off time.Duration }{
		"nights":         {16 * time.Hour, 8 * time.Hour},
		"weekends":       {5*inactiveDay - 12*time.Hour, 2*inactiveDay + 12*time.Hour},
		"every 5 days":   {3 * inactiveDay, 2 * inactiveDay},
		"one day a week": {inactiveDay, 6 * inactiveDay},
	} {
		for _, warn := range []int{1, 5, 6, 7, 13} {
			t.Run(fmt.Sprintf("%s, %d days of warning", name, warn), func(t *testing.T) {
				// The days that are left run only while it is on. Then come
				// the ones of another warning.
				days := time.Duration(warn) * inactiveDay
				within := days*((c.on+c.off)/time.Hour)/(c.on/time.Hour) + days + 2*(c.on+c.off)
				for _, unused := range []int{30 - warn, 90} {
					for _, start := range []time.Duration{0, c.on / 2, c.on - time.Hour} {
						s := inactiveWarnedSteps(t)
						s.configure(func(c *configuration) { c.InactiveWarnDays = warn })
						s.lastUsed("uid-bob", "bob", unused)
						begun := s.now()
						on := c.on - start
						for len(s.asks()) == 0 {
							require.Less(t, s.now().Sub(begun), within, "%d days unused", unused)
							s.goOn(on)
							s.jump(c.off)
							on = c.on
						}
						require.LessOrEqual(t, len(s.warnings()), 2)
					}
				}
			})
		}
	}
}

func TestTheDayAWarningNamedIsKept(t *testing.T) {
	warned := func(t *testing.T) *inactiveScene {
		s := inactiveWarnedSteps(t)
		s.lastUsed("uid-bob", "bob", 23)
		s.p.inactiveTick(context.Background())
		require.Equal(t, []string{"uid-bob"}, s.warnings())

		return s
	}

	t.Run("fewer days", func(t *testing.T) {
		s := warned(t)
		s.configure(func(c *configuration) { c.InactiveDays = 10 })
		s.goOn(7*inactiveDay - inactiveJobEvery)
		require.Empty(t, s.asks())
		s.goOn(inactiveJobEvery)
		require.Equal(t, []string{"erase uid-bob"}, s.asks())
		require.Empty(t, s.warnings())
	})
	t.Run("more days", func(t *testing.T) {
		s := warned(t)
		s.configure(func(c *configuration) { c.InactiveDays = 45 })
		s.goOn(15*inactiveDay - inactiveJobEvery)
		require.Empty(t, s.warnings())
		require.Empty(t, s.asks())
		s.goOn(inactiveJobEvery)
		require.Equal(t, []string{"uid-bob"}, s.warnings(), "it comes much later than was said")
		s.goOn(7 * inactiveDay)
		require.Equal(t, []string{"erase uid-bob"}, s.asks())
	})
	t.Run("no warnings any more", func(t *testing.T) {
		s := warned(t)
		s.lastUsed("uid-carol", "carol", 22)
		s.configure(func(c *configuration) { c.InactiveWarn, c.InactiveDays, c.InactiveDeactivateDays = false, 20, 20 })
		require.Equal(t, s.now().Add(inactiveDay).UnixMilli(), s.status().StartsAt)
		s.goOn(inactiveDay)
		require.Equal(t, []string{"erase uid-carol", "deactivate uid-carol"}, s.asks(), "nobody told her a day")
		s.goOn(6*inactiveDay - inactiveJobEvery)
		require.Empty(t, s.asks())
		s.goOn(inactiveJobEvery)
		require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
		require.Empty(t, s.warnings())
	})
	t.Run("switching the warnings off starts the wait", func(t *testing.T) {
		s := inactiveWarnedSteps(t)
		s.lastUsed("uid-bob", "bob", 90)
		s.configure(func(c *configuration) { c.InactiveWarn = false })
		s.goOn(inactiveDay - inactiveJobEvery)
		require.Empty(t, s.asks())
		s.goOn(inactiveJobEvery)
		require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
	})
	t.Run("off and on", func(t *testing.T) {
		s := warned(t)
		s.configure(func(c *configuration) { c.EnableInactiveAccounts = false })
		s.configure(func(c *configuration) { c.EnableInactiveAccounts = true })
		s.goOn(7 * inactiveDay)
		require.Empty(t, s.warnings(), "it stands")
		require.Equal(t, []string{"erase uid-bob"}, s.asks())
	})
	t.Run("off for weeks", func(t *testing.T) {
		s := warned(t)
		s.configure(func(c *configuration) { c.EnableInactiveAccounts = false })
		s.goOn(20 * inactiveDay)
		s.configure(func(c *configuration) { c.EnableInactiveAccounts = true })
		s.goOn(inactiveDay)
		require.Empty(t, s.asks())
		require.Equal(t, []string{"uid-bob"}, s.warnings(), "nothing came of the first")
		s.goOn(7 * inactiveDay)
		require.Equal(t, []string{"erase uid-bob"}, s.asks())
	})
	t.Run("a clock that was ahead", func(t *testing.T) {
		s := warned(t)
		_, err := s.p.changeInactiveState(func(state *inactiveState) {
			ahead := s.now().AddDate(3, 0, 0).UnixMilli()
			state.Warned["uid-bob"] = inactiveWarning{At: ahead, Last: s.now().AddDate(0, 0, -23).UnixMilli(), Password: ahead + 7, Sent: true}
		})
		require.NoError(t, err)
		s.goOn(inactiveJobEvery)
		require.Equal(t, []string{"uid-bob"}, s.warnings())
		s.goOn(7 * inactiveDay)
		require.Equal(t, []string{"erase uid-bob"}, s.asks())
	})
}

// Two steps that lie so close together that the second warning would go out
// before the first step is done are in one message.
func TestTwoStepsCloseTogetherAreOneWarning(t *testing.T) {
	for _, c := range []struct {
		days int
		want string
	}{
		{30, "**your account is deactivated on 22 January 2027**, and then only"},
		{33, "**it is deactivated on 25 January 2027**, and then only"},
		{37, "**it is deactivated on 29 January 2027**, and then only"},
	} {
		s := inactiveWarnedSteps(t)
		s.configure(func(cfg *configuration) { cfg.InactiveDeactivateDays = c.days })
		s.goOn(inactiveDay)
		s.lastUsed("uid-bob", "bob", 0)
		s.goOn(23 * inactiveDay)
		require.Len(t, s.warned, 1)
		require.Contains(t, s.warned[0], c.want)
		require.Equal(t, c.days != 30, strings.Contains(s.warned[0], "**your password is reset on 22 January 2027**"))
		s.goOn(time.Duration(c.days-23)*inactiveDay - inactiveJobEvery)
		require.Zero(t, s.of("uid-bob").DeletedAt)
		s.goOn(inactiveJobEvery)
		require.NotZero(t, s.of("uid-bob").DeletedAt)
		require.Len(t, s.warned, 1)
	}
}

func TestALookWarnsSoManyAndTheNextGoesOn(t *testing.T) {
	s := inactiveWarnedSteps(t)
	for i := range inactiveMost + 30 {
		s.lastUsed(fmt.Sprintf("uid-%03d", i), fmt.Sprintf("name%03d", i), 90)
	}
	s.goOn(inactiveJobEvery)
	require.Len(t, s.warnings(), inactiveMost)
	require.Equal(t, 30, s.status().WarningsDue)
	s.goOn(inactiveJobEvery)
	require.Len(t, s.warnings(), 30)
	s.goOn(7*inactiveDay - inactiveJobEvery)
	require.Len(t, s.asks(), 2*inactiveMost)
	s.goOn(inactiveJobEvery)
	require.Len(t, s.asks(), 60)
	require.Empty(t, s.warnings())
}

// Time goes on during a look: whoever is due when it gets to them is dealt with,
// and not warned once more.
func TestTimeGoesOnDuringALook(t *testing.T) {
	s := inactiveWarnedSteps(t)
	for _, name := range []string{"alice", "bob", "carol"} {
		s.lastUsed("uid-"+name, name, 90)
	}
	s.onWait = func() { s.jump(10 * time.Second) }
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"uid-alice", "uid-bob", "uid-carol"}, s.warnings())

	// Bob's day comes before the look does, and Carol's in the middle of it.
	s.goOn(7*inactiveDay - inactiveJobEvery)
	s.jump(time.UnixMilli(s.state().Warned["uid-bob"].Password).Sub(s.now()))
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"erase uid-alice", "deactivate uid-alice", "erase uid-bob", "deactivate uid-bob"}, s.asks())
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"erase uid-carol", "deactivate uid-carol"}, s.asks())
	require.Empty(t, s.warnings())
}

// A server that has run without warnings goes on with them.
func TestWarningsAfterAnUpdate(t *testing.T) {
	s := inactiveBothSteps(t)
	s.lastUsed("uid-bob", "bob", 29)
	s.lastUsed("uid-carol", "carol", 45)
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"erase uid-carol"}, s.asks())
	s.configure(func(c *configuration) { c.InactiveWarn = true })
	require.Zero(t, s.status().StartsAt)
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"uid-bob"}, s.warnings())
	s.goOn(7*inactiveDay - inactiveJobEvery)
	require.Empty(t, s.asks())
	s.goOn(inactiveJobEvery)
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
	require.Empty(t, s.warnings())
	s.goOn(inactiveDay)
	require.Equal(t, []string{"uid-carol"}, s.warnings())
}

// An empty address of a mail server, like a switch that is off, gets to a
// plugin as nil.
func TestWhenMattermostHasNoMailServer(t *testing.T) {
	on, word := true, model.NewPointer[string]
	for _, c := range []struct {
		server, port *string
		want         string
	}{
		{word("mail.example.org"), word("25"), ""},
		{word("localhost"), word("25"), ""},
		{word("localhost"), nil, ""},
		{word("mail.example.org"), word("10025"), ""},
		{word("localhost"), word("10025"), "server"},
		{word(""), word("25"), "server"},
		{nil, nil, "server"},
	} {
		require.Equal(t, c.want, inactiveMailOff(&model.EmailSettings{SendEmailNotifications: &on, SMTPServer: c.server, SMTPPort: c.port}))
	}
}

// Everybody who has been warned is in sight until their day, so that an admin
// can still put somebody on the list.
func TestTheCardShowsEverybodyWhoWasWarned(t *testing.T) {
	s := inactiveWarnedSteps(t)
	for i := range 2*inactiveShown + 3 {
		s.lastUsed(fmt.Sprintf("uid-%02d", i), fmt.Sprintf("person%02d", i), 40)
	}
	for i := range inactiveShown {
		s.lastUsed(fmt.Sprintf("uid-new%02d", i), fmt.Sprintf("new%02d", i), 1)
	}
	require.Len(t, s.status().Next, 2*inactiveShown+3, "due")
	s.goOn(inactiveJobEvery)
	require.Len(t, s.warnings(), 2*inactiveShown+3)
	next := s.status().Next
	require.Len(t, next, 2*inactiveShown+3)
	for _, row := range next {
		require.NotZero(t, row.WarnedAt, row.Username)
	}
}

func TestTheCardSaysWhenNoEmailsGoOut(t *testing.T) {
	s := inactiveWarnedSteps(t)
	require.Empty(t, s.status().MailOff)
	s.mailOff = inactiveMailServer
	require.Equal(t, "server", s.status().MailOff)
	s.mailOff = inactiveMailNotifications
	require.Equal(t, "notifications", s.status().MailOff)
	s.configure(func(c *configuration) { c.InactiveWarn = false })
	status := s.status()
	require.Empty(t, status.MailOff, "nobody is warned")
	raw, err := json.Marshal(status)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"warnDays":0`)
}
