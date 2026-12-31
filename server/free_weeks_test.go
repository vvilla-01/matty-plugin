package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The clients ask when somebody is free and the server keeps when they are
// not, and contract/fixtures/free-weeks.json is how all of them go from one to
// the other. Here it is held against what the server itself makes of the
// hours: a week of them, minute by minute, on a clock that never changes.

const weekMinutes = 7 * 24 * 60

// A day's three parts, in minutes from its midnight, as the contract has them.
var weekParts = []struct {
	name     string
	from, to int
}{
	{"morning", 6 * 60, 12 * 60},
	{"afternoon", 12 * 60, 18 * 60},
	{"evening", 18 * 60, 26 * 60},
}

type freeWeeks struct {
	Parts map[string]struct {
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"parts"`
	Weeks []struct {
		What   string              `json:"what"`
		Shifts []workShift         `json:"shifts"`
		Week   map[string][]string `json:"week"`
		Times  []workShift         `json:"times"`
		Saved  []workShift         `json:"saved"`
	} `json:"weeks"`
	Presses []struct {
		What    string      `json:"what"`
		Shifts  []workShift `json:"shifts"`
		Presses [][][2]any  `json:"presses"`
		Saved   []workShift `json:"saved"`
	} `json:"presses"`
}

// workingMinutes is the minutes of a week, from Sunday's midnight, that the
// server counts these hours in: PUT /me/hours takes them, and free_times.go
// asks the plan it makes of them.
func workingMinutes(t *testing.T, shifts []workShift) []bool {
	t.Helper()

	// Sunday 7 March 2027, in the middle of three weeks alike.
	sunday := time.Date(2027, 3, 7, 0, 0, 0, 0, time.UTC)
	entered, err := hoursRequest{Zone: "UTC", Shifts: shifts}.checked(sunday)
	require.NoError(t, err)
	plan, err := entered.plan()
	require.NoError(t, err)

	minutes := make([]bool, weekMinutes)
	for _, busy := range plan.working(nil, sunday, sunday.AddDate(0, 0, 7)) {
		for minute := range minutes {
			at := sunday.Add(time.Duration(minute) * time.Minute).UnixMilli()
			if at >= busy.from && at < busy.to {
				minutes[minute] = true
			}
		}
	}

	return minutes
}

func clockOf(minute int) string {
	minute %= 24 * 60

	return fmt.Sprintf("%02d:%02d", minute/60, minute%60)
}

// partWords is a part of a day as the fixture says it: free for all of it, for
// none of it, until a time, from one, or partly.
func partWords(working []bool, from, to int) string {
	var free []int
	for minute := from; minute < to; minute++ {
		if !working[minute%weekMinutes] {
			free = append(free, minute)
		}
	}

	whole := len(free) > 0 && free[len(free)-1]-free[0] == len(free)-1
	switch {
	case len(free) == 0:
		return "none"
	case len(free) == to-from:
		return "all"
	case whole && free[0] == from:
		return "until " + clockOf(free[len(free)-1]+1)
	case whole && free[len(free)-1] == to-1:
		return "from " + clockOf(free[0])
	default:
		return "partly"
	}
}

func TestFreeWeeksAreWhatTheServerMakesOfTheHours(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "contract", "fixtures", "free-weeks.json"))
	require.NoError(t, err)
	var weeks freeWeeks
	require.NoError(t, json.Unmarshal(raw, &weeks))
	require.NotEmpty(t, weeks.Weeks)
	require.NotEmpty(t, weeks.Presses)

	for _, part := range weekParts {
		require.Equal(t, clockOf(part.from), weeks.Parts[part.name].From, part.name)
		require.Equal(t, clockOf(part.to), weeks.Parts[part.name].To, part.name)
	}

	for _, week := range weeks.Weeks {
		working := workingMinutes(t, week.Shifts)
		require.Equal(t, working, workingMinutes(t, week.Saved), "%s: what is saved is the same week", week.What)

		for day := range 7 {
			said := make([]string, 0, len(weekParts))
			for _, part := range weekParts {
				said = append(said, partWords(working, day*24*60+part.from, day*24*60+part.to))
			}
			require.Equal(t, said, week.Week[fmt.Sprint(day)], "%s: %s", week.What, time.Weekday(day))
		}

		// The exact times are the other side of the hours, but for the night,
		// from two to six, which nobody is asked about.
		free := workingMinutes(t, week.Times)
		for minute, isFree := range free {
			if hour := minute / 60 % 24; hour >= 2 && hour < 6 && !isFree {
				continue
			}
			require.Equal(t, !working[minute], isFree, "%s: %s %s", week.What, time.Weekday(minute/(24*60)), clockOf(minute))
		}
	}

	for _, pressed := range weeks.Presses {
		working := workingMinutes(t, pressed.Shifts)
		for _, cells := range pressed.Presses {
			spans := make([][2]int, 0, len(cells))
			all := true
			for _, cell := range cells {
				day, isDay := cell[0].(float64)
				require.True(t, isDay, pressed.What)
				for _, part := range weekParts {
					if part.name == cell[1] {
						from, to := int(day)*24*60+part.from, int(day)*24*60+part.to
						spans = append(spans, [2]int{from, to})
						all = all && partWords(working, from, to) == "all"
					}
				}
			}
			require.Len(t, spans, len(cells), pressed.What)
			for _, span := range spans {
				for minute := span[0]; minute < span[1]; minute++ {
					working[minute%weekMinutes] = all
				}
			}
		}
		require.Equal(t, working, workingMinutes(t, pressed.Saved), pressed.What)
		require.LessOrEqual(t, len(pressed.Saved), maxShifts, pressed.What)
	}
}
