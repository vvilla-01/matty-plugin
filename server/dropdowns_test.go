package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// The System Console shows a dropdown's first option for a key that was never
// saved, and an upgrade saves no new keys. So every dropdown in plugin.json
// lists its default first: what the page shows is what the server runs, and
// saving the page without touching it stores the default.
func TestEveryDropdownListsItsDefaultFirst(t *testing.T) {
	raw, err := os.ReadFile("../plugin.json")
	require.NoError(t, err)

	var manifest struct {
		SettingsSchema struct {
			Sections []struct {
				Settings []struct {
					Key     string `json:"key"`
					Type    string `json:"type"`
					Default any    `json:"default"`
					Options []struct {
						Value string `json:"value"`
					} `json:"options"`
				} `json:"settings"`
			} `json:"sections"`
		} `json:"settings_schema"`
	}
	require.NoError(t, json.Unmarshal(raw, &manifest))

	dropdowns := 0
	for _, section := range manifest.SettingsSchema.Sections {
		for _, setting := range section.Settings {
			if setting.Type != "dropdown" {
				continue
			}
			dropdowns++

			fallback, ok := setting.Default.(string)
			require.True(t, ok, "%s has a default, as one of its values, which are text", setting.Key)
			require.NotEmpty(t, setting.Options, setting.Key)
			require.Equal(t, fallback, setting.Options[0].Value,
				"%s lists its default first, or the page shows another choice than the server runs", setting.Key)
		}
	}
	require.Positive(t, dropdowns)
}
