package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// The settings as Matty Plasma's admin page reads and changes them
// (settings_form.go), from the repository's own plugin.json.

func settingsFormPlugin(t *testing.T) (*Plugin, *savedConfig) {
	t.Helper()

	cfg := fullConfig()
	cfg.AppCheck = appCheckReport
	cfg.normalize()
	p, saved := settingsPlugin(t, cfg, map[string]any{"fromalaterversion": "kept"})
	p.API.(*plugintest.API).On("GetBundlePath").Return("..", nil)

	return p, saved
}

func askSettingsForm(p *Plugin, method, userID, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(method, "/api/v1/admin/settings/form", strings.NewReader(body))
	p.handleSettingsForm(recorder, request, &plugin.Context{}, userID)

	return recorder
}

func readSettingsForm(t *testing.T, p *Plugin) settingsForm {
	t.Helper()

	recorder := askSettingsForm(p, http.MethodGet, "uid-admin", "")
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
	var form settingsForm
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &form))

	return form
}

func patchBody(t *testing.T, revision string, confirm bool, changes map[string]any) string {
	t.Helper()

	encoded, err := json.Marshal(map[string]any{"revision": revision, "confirm": confirm, "changes": changes})
	require.NoError(t, err)

	return string(encoded)
}

func formItem(form settingsForm, key string) *settingItem {
	for _, section := range form.Sections {
		for i := range section.Settings {
			if section.Settings[i].Key == key {
				return &section.Settings[i]
			}
		}
	}

	return nil
}

func settingsRefusalOf(t *testing.T, recorder *httptest.ResponseRecorder) settingsRefusal {
	t.Helper()

	var refusal settingsRefusal
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &refusal))

	return refusal
}

func TestTheSettingsFormHasEverySettingAndNoSecret(t *testing.T) {
	p, _ := settingsFormPlugin(t)

	recorder := askSettingsForm(p, http.MethodGet, "uid-admin", "")
	for _, secret := range []string{"the-basic-auth-password", "the-broadcast-box-admin-token", "the-mumble-password", "the-tmdb-token", "the-twitch-client-secret", "the-steam-web-api-key", "the-hytale-client-secret"} {
		require.NotContains(t, recorder.Body.String(), secret)
	}

	form := readSettingsForm(t, p)
	raw, err := os.ReadFile("../plugin.json")
	require.NoError(t, err)
	var manifest model.Manifest
	require.NoError(t, json.Unmarshal(raw, &manifest))

	keys := settingKeys()
	for _, section := range manifest.SettingsSchema.Sections {
		for _, setting := range section.Settings {
			item := formItem(form, setting.Key)
			if route, test := settingsTests[setting.Key]; test {
				require.Equal(t, &settingItem{Key: setting.Key, Name: setting.DisplayName, Type: settingTypeTest, Help: setting.HelpText, Route: route}, item)
				require.Equal(t, "custom", setting.Type)
				continue
			}
			if setting.Type == "custom" && setting.Key != "MinimumAppVersion" {
				require.Nil(t, item, setting.Key)
				continue
			}
			require.Equal(t, setting.Key, keys[strings.ToLower(setting.Key)])
			require.NotNil(t, item, setting.Key)
			require.Contains(t, []string{"text", "longtext", "number", "bool", "dropdown", settingTypeMinimum}, item.Type)
			if item.Secret {
				require.Nil(t, item.Value)
				require.True(t, item.Set)
			} else {
				require.NotNil(t, item.Value, setting.Key)
			}
		}
	}
	for _, key := range settingsSecrets {
		require.True(t, formItem(form, key).Secret, key)
	}
	for key := range settingsTests {
		require.NotNil(t, formItem(form, key), key)
	}

	encoded, err := json.Marshal(form)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), `"Villa"`, "the birthday list stays in the System Console")
}

func TestOnlyASystemAdminGetsTheSettingsForm(t *testing.T) {
	p, saved := settingsFormPlugin(t)

	require.Equal(t, http.StatusForbidden, askSettingsForm(p, http.MethodGet, "uid-user", "").Code)
	require.Equal(t, http.StatusForbidden, askSettingsForm(p, http.MethodPut, "uid-user",
		patchBody(t, readSettingsForm(t, p).Revision, true, map[string]any{"BannerText": "x"})).Code)
	require.Equal(t, http.StatusMethodNotAllowed, askSettingsForm(p, http.MethodPost, "uid-admin", "").Code)
	require.Empty(t, *saved)
}

func TestASettingsPatchChangesOnlyWhatItNames(t *testing.T) {
	p, saved := settingsFormPlugin(t)
	form := readSettingsForm(t, p)

	recorder := askSettingsForm(p, http.MethodPut, "uid-admin", patchBody(t, form.Revision, false, map[string]any{
		"BannerText":         " Members only ",
		"OfflineGraceChecks": 500,
		"EnableClips":        true,
		"TMDBToken":          "a-new-token",
		"MumblePassword":     "",
		"MinimumAppVersion":  "latest",
	}))
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.NotContains(t, recorder.Body.String(), "a-new-token")

	var result settingsPatched
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &result))
	require.Equal(t, 6, result.Changed)
	require.Equal(t, []string{formItem(form, "OfflineGraceChecks").Name}, result.Adjusted, "cut to its limit, and said")
	require.EqualValues(t, 20, formItem(result.Form, "OfflineGraceChecks").Value)
	require.NotEqual(t, form.Revision, result.Form.Revision)
	require.False(t, formItem(result.Form, "MumblePassword").Set)

	require.Equal(t, "Members only", saved.at("BannerText"))
	require.Equal(t, "a-new-token", saved.at("TMDBToken"))
	require.Equal(t, "", saved.at("MumblePassword"))
	require.Equal(t, "the-basic-auth-password", saved.at("BasicAuthPassword"), "a secret nobody changed is kept")
	require.Equal(t, `[{"name":"Villa","month":3,"day":27}]`, saved.at("Birthdays"))
	require.Equal(t, "kept", saved.at("fromalaterversion"))
	for key := range *saved {
		require.Equal(t, strings.ToLower(key), key, "the console reads lower-case keys")
	}

	// The next save goes by the form that came back with this one.
	next := &configuration{}
	encoded, err := json.Marshal(*saved)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(encoded, next))
	p.setConfiguration(next)
	require.Equal(t, result.Form.Revision, readSettingsForm(t, p).Revision)
}

func TestASettingsPatchFromOldValuesIsRefused(t *testing.T) {
	p, saved := settingsFormPlugin(t)
	form := readSettingsForm(t, p)

	cfg := p.getConfiguration().Clone()
	cfg.BannerText = "changed in the console"
	p.setConfiguration(cfg)

	recorder := askSettingsForm(p, http.MethodPut, "uid-admin", patchBody(t, form.Revision, true, map[string]any{"EnableClips": true}))
	requireRefused(t, recorder, http.StatusConflict, "conflict", "made from other values")
	require.Empty(t, *saved)
}

func TestASettingThatDoesNotFitIsRefusedByName(t *testing.T) {
	p, saved := settingsFormPlugin(t)
	revision := readSettingsForm(t, p).Revision

	for key, value := range map[string]any{
		"EnableClips":         "yes",
		"PollIntervalSeconds": 1.5,
		"ClipRetentionDays":   "30",
		"AppCheck":            "maybe",
		"BannerText":          "two\nlines",
		"MinimumAppVersion":   "newest",
		"TMDBToken":           redactedSetting,
		"SteamWebAPIKey":      " ",
		"BroadcastBoxURL":     nil,
		"BannerColor":         strings.Repeat("a", maxSettingText+1),
		"Birthdays":           "[]",
		"NoSuchSetting":       true,
		"NtfyTest":            "now",
	} {
		recorder := askSettingsForm(p, http.MethodPut, "uid-admin", patchBody(t, revision, true, map[string]any{key: value, "Name": "TV"}))
		require.Equal(t, http.StatusBadRequest, recorder.Code, key)
		refusal := settingsRefusalOf(t, recorder)
		require.Equal(t, codeBadSetting, refusal.Code, key)
		if !slices.Contains([]string{"Birthdays", "NoSuchSetting", "NtfyTest"}, key) {
			require.Equal(t, key, refusal.Setting)
		}
	}
	for _, body := range []string{"", "{}", "[]", `{"revision":"` + revision + `","changes":{}}`} {
		require.Equal(t, http.StatusBadRequest, askSettingsForm(p, http.MethodPut, "uid-admin", body).Code)
	}
	require.Empty(t, *saved, "one that does not fit saves none of the others")
}

func TestASettingsPatchSaysWhenThereIsNothingToWatch(t *testing.T) {
	p, _ := settingsFormPlugin(t)

	recorder := askSettingsForm(p, http.MethodPut, "uid-admin", patchBody(t, readSettingsForm(t, p).Revision, false, map[string]any{"BroadcastBoxURL": "tv.example.com"}))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Body.String(), "nothing to watch")
}

// A change that would shut out the Matty that makes it, or every browser, is
// saved only when it is sent again with confirm.
func TestASettingsPatchThatLocksSomebodyOutAsksFirst(t *testing.T) {
	a := newDesktopScene(t, appCheckReport, desktopCheckApproved)
	computer := newDesktopComputer(t)
	a.set(func(cfg *configuration) { cfg.AppCheckComputers = computer.fingerprint; cfg.normalize() })
	a.api.On("GetBundlePath").Return("..", nil)
	a.api.On("GetPluginConfig").Return(map[string]any{})
	a.api.On("SavePluginConfig", mock.Anything).Return(nil)

	const session = "session-of-an-admin"
	patch := func(agent string, confirm bool, changes map[string]any) *httptest.ResponseRecorder {
		body := map[string]any{
			"revision": readSettingsFormOf(t, a).Revision, "confirm": confirm, "changes": changes,
		}

		return a.call(http.MethodPut, "/api/v1/admin/settings/form", sceneLinkedAdmin, session, agent, body)
	}
	asked := func(agent string, changes map[string]any) []string {
		t.Helper()

		recorder := patch(agent, false, changes)
		if recorder.Code == http.StatusOK {
			return nil
		}
		require.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())
		refusal := settingsRefusalOf(t, recorder)
		require.Equal(t, codeSettingsConfirm, refusal.Code)
		require.Equal(t, http.StatusOK, patch(agent, true, changes).Code)

		return refusal.Warnings
	}
	require1 := map[string]any{"AppCheck": appCheckRequire}

	// Not checked yet: refusing would refuse this very computer.
	require.Len(t, asked(plasmaAgent, require1), 1)
	require.Empty(t, asked(browserAgent, require1), "a browser goes on working")

	now := a.p.appCheck().now()
	require.NoError(t, a.p.keepResult(session, &appCheckResult{
		User: sceneLinkedAdmin, Verified: true, At: now.UnixMilli(), Expires: now.Add(time.Hour).UnixMilli(),
		Desktop: true, Computer: computer.fingerprint, Digest: desktopSigners(releaseTestPins), Said: "0.35.0", SaidKept: true,
	}, now))
	require.Empty(t, asked(plasmaAgent, require1), "this computer passes")

	for name, changes := range map[string]map[string]any{
		"no computer passes": {"AppCheck": appCheckRequire, "DesktopAppCheck": desktopCheckOff},
		"taken off the list": {"AppCheck": appCheckRequire, "AppCheckComputers": ""},
		"a newer minimum":    {"MinimumAppVersion": "9.0.0"},
	} {
		warnings := asked(plasmaAgent, changes)
		require.Len(t, warnings, 1, name)
		require.Contains(t, warnings[0], "locks out the Matty you are using", name)
	}
	require.Empty(t, asked(plasmaAgent, map[string]any{"AppCheckComputers": ""}), "nothing is refused while the check only reports")

	warnings := asked(plasmaAgent, map[string]any{"AppCheck": appCheckRequire, "AppCheckOthers": true})
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "web panel")

	// Asking judged the verdict by settings that were not in force, and
	// changed nothing about the verdict itself.
	word := a.call(http.MethodGet, "/api/v1/access", sceneLinkedAdmin, session, plasmaAgent, nil)
	require.Equal(t, "verified", decoded(t, word)["app"].(map[string]any)["state"])
}

func readSettingsFormOf(t *testing.T, a *desktopScene) settingsForm {
	t.Helper()

	recorder := a.call(http.MethodGet, "/api/v1/admin/settings/form", sceneLinkedAdmin, "", browserAgent, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var form settingsForm
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &form))

	return form
}

// What a client reads, cut down to one setting of each type, and a test.
func TestContractSettingsForm(t *testing.T) {
	p, _ := settingsFormPlugin(t)
	form := readSettingsForm(t, p)

	wanted := map[string]bool{"BroadcastBoxURL": true, "BasicAuthPassword": true, "PollIntervalSeconds": true, "LetEverybodyIn": true,
		"AppCheck": true, "AppCheckComputers": true, "MinimumAppVersion": true, "NtfyServer": true, "NtfyTest": true}
	sections := []settingsSection{}
	for _, section := range form.Sections {
		settings := []settingItem{}
		for _, item := range section.Settings {
			if wanted[item.Key] {
				item.Help = cutRunes(item.Help, 60)
				settings = append(settings, item)
			}
		}
		if section.Settings = settings; len(settings) > 0 {
			sections = append(sections, section)
		}
	}
	form.Sections, form.Revision = sections, "0123456789abcdef0123456789abcdef"
	encoded, err := json.Marshal(form)
	require.NoError(t, err)
	contractFixture(t, "admin-settings-form.json", encoded)

	confirm, err := json.Marshal(settingsRefusal{
		Error: "This change needs confirming. The web panel stops working for everybody, in browsers and in Mattermost's own apps.",
		Code:  codeSettingsConfirm, Warnings: []string{"The web panel stops working for everybody, in browsers and in Mattermost's own apps."},
	})
	require.NoError(t, err)
	contractFixture(t, "refusal-settings-confirm.json", confirm)
}
