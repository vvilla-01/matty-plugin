package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
)

// The settings page for a client that is not the System Console: Matty Plasma's
// admin page. GET says every setting with its words, its choices and its value;
// PUT changes only the settings it names.
//
// The words and the choices are plugin.json's own, read from the plugin's
// folder, so a setting added there reaches the client with nothing to add here
// or there.
//
// A secret is write-only: whether one is saved is said, never what it is. A
// setting whose card does something other than hold a value, and the birthday
// list, stay in the System Console and are named as being there. All but one
// that only tries its section's settings out, which any client can offer.

const (
	maxSettingsFormBytes = 256 << 10
	maxSettingText       = 64 << 10

	// codeSettingsConfirm is the refusal of a change that would turn the app
	// asking, or every browser, away: sent again with confirm, it is saved.
	codeSettingsConfirm = "confirm"

	// codeBadSetting names, in setting, the one that cannot be saved as sent.
	codeBadSetting = "bad_setting"

	// settingTypeMinimum is Minimum Matty version's type in the form: "",
	// "latest" or a version. plugin.json has it as custom, for the System
	// Console's own editor.
	settingTypeMinimum = "minimum"

	// settingTypeTest is no setting but a button that tries the ones beside it
	// out: sent to its route, with the changes not saved yet.
	settingTypeTest = "test"
)

// settingsTests are the cards in plugin.json that are such a button, and their
// routes. A route takes {"changes"} and answers with done, what worked, and
// failed, what did not, in words.
var settingsTests = map[string]string{"NtfyTest": "/admin/ntfy/test", "BroadcastBoxAdminTest": "/admin/publish-keys/test"}

type settingsForm struct {
	// Revision names the values below. A save carries it back, and one made
	// from other values than those now in force is refused.
	Revision string            `json:"revision"`
	Sections []settingsSection `json:"sections"`
}

type settingsSection struct {
	Key      string        `json:"key"`
	Title    string        `json:"title"`
	Subtitle string        `json:"subtitle,omitempty"`
	Settings []settingItem `json:"settings"`

	// Console names what this section also has in the System Console alone.
	Console []string `json:"console,omitempty"`
}

type settingItem struct {
	Key         string          `json:"key"`
	Name        string          `json:"name"`
	Type        string          `json:"type"`
	Help        string          `json:"help,omitempty"`
	Placeholder string          `json:"placeholder,omitempty"`
	Options     []settingOption `json:"options,omitempty"`

	// Value is left out for a secret, for which Set says whether one is saved.
	Value  any  `json:"value,omitempty"`
	Secret bool `json:"secret,omitempty"`
	Set    bool `json:"set,omitempty"`

	// Route is where a settingTypeTest goes.
	Route string `json:"route,omitempty"`
}

type settingOption struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type settingsPatch struct {
	Revision string                     `json:"revision"`
	Changes  map[string]json.RawMessage `json:"changes"`

	// Confirm saves a change that was refused with codeSettingsConfirm.
	Confirm bool `json:"confirm"`
}

type settingsPatched struct {
	OK      bool `json:"ok"`
	Changed int  `json:"changed"`

	// Adjusted names the settings kept as something other than what was sent: a
	// number past its limit, say, or an address that is not one.
	Adjusted []string     `json:"adjusted,omitempty"`
	Warning  string       `json:"warning,omitempty"`
	Form     settingsForm `json:"form"`
}

type settingsRefusal struct {
	Error    string   `json:"error"`
	Code     string   `json:"code"`
	Setting  string   `json:"setting,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// settingsSchemaNow is plugin.json's settings, from the plugin's folder.
func (p *Plugin) settingsSchemaNow() (*model.PluginSettingsSchema, error) {
	dir, err := p.API.GetBundlePath()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return nil, err
	}

	var manifest model.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, err
	}
	if manifest.SettingsSchema == nil {
		return nil, errors.New("plugin.json has no settings")
	}

	return manifest.SettingsSchema, nil
}

// settingsFormOf is the form for a schema and the values in force.
func settingsFormOf(schema *model.PluginSettingsSchema, cfg *configuration) (settingsForm, error) {
	values, err := settingsMap(cfg)
	if err != nil {
		return settingsForm{}, err
	}

	form := settingsForm{Revision: settingsRevision(values), Sections: []settingsSection{}}
	for _, section := range schema.Sections {
		shown := settingsSection{Key: section.Key, Title: section.Title, Subtitle: section.Subtitle, Settings: []settingItem{}}
		for _, setting := range section.Settings {
			if route, test := settingsTests[setting.Key]; test {
				shown.Settings = append(shown.Settings, settingItem{
					Key: setting.Key, Name: setting.DisplayName, Type: settingTypeTest, Help: setting.HelpText, Route: route,
				})
				continue
			}

			value, held := values[setting.Key]
			kind := setting.Type
			if setting.Key == "MinimumAppVersion" {
				kind = settingTypeMinimum
			}
			if !held || kind == "custom" {
				shown.Console = append(shown.Console, setting.DisplayName)
				continue
			}

			item := settingItem{
				Key:         setting.Key,
				Name:        setting.DisplayName,
				Type:        kind,
				Help:        setting.HelpText,
				Placeholder: setting.Placeholder,
			}
			for _, option := range setting.Options {
				item.Options = append(item.Options, settingOption{Name: option.DisplayName, Value: option.Value})
			}

			// Either list is enough to keep a value back: a secret is never
			// shown because one of the two was forgotten.
			if setting.Secret || slices.Contains(settingsSecrets, setting.Key) {
				text, _ := value.(string)
				item.Secret = true
				item.Set = text != "" && text != redactedSetting
			} else {
				item.Value = value
			}
			shown.Settings = append(shown.Settings, item)
		}
		form.Sections = append(form.Sections, shown)
	}

	return form, nil
}

// settingsRevision names a set of values. The secrets are left out of it,
// because a digest of a short password can be guessed at by whoever holds it.
func settingsRevision(values map[string]any) string {
	open := make(map[string]any, len(values))
	for key, value := range values {
		if !slices.Contains(settingsSecrets, key) {
			open[key] = value
		}
	}
	// A map marshals with its keys in order, and these values always marshal.
	encoded, _ := json.Marshal(open)
	sum := sha256.Sum256(encoded)

	return hex.EncodeToString(sum[:16])
}

// handleSettingsForm answers GET and PUT /api/v1/admin/settings/form.
func (p *Plugin) handleSettingsForm(w http.ResponseWriter, r *http.Request, c *plugin.Context, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, "Only a system admin can see or change the settings.")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	schema, err := p.settingsSchemaNow()
	if err != nil {
		p.API.LogWarn("The list of settings could not be read from the plugin's folder", "error", err.Error())
		writeError(w, http.StatusInternalServerError, "The list of settings could not be read. The server log has the reason.")

		return
	}

	if r.Method == http.MethodPut {
		p.patchSettings(w, r, c, userID, schema)
		return
	}

	form, err := settingsFormOf(schema, p.getConfiguration())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The settings could not be read.")
		return
	}
	writeJSON(w, http.StatusOK, form)
}

func (p *Plugin) patchSettings(w http.ResponseWriter, r *http.Request, c *plugin.Context, userID string, schema *model.PluginSettingsSchema) {
	var patch settingsPatch
	if err := json.NewDecoder(io.LimitReader(r.Body, maxSettingsFormBytes)).Decode(&patch); err != nil || len(patch.Changes) == 0 {
		writeError(w, http.StatusBadRequest, "That is not a change to the settings.")
		return
	}

	// One save at a time, so that of two made from the same values the second
	// is refused rather than undoing the first.
	p.settingsSaveLock.Lock()
	defer p.settingsSaveLock.Unlock()

	current := p.getConfiguration()
	before, err := settingsMap(current)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The current settings could not be read, so nothing was changed.")
		return
	}
	form, err := settingsFormOf(schema, current)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The current settings could not be read, so nothing was changed.")
		return
	}
	if patch.Revision != form.Revision {
		writeError(w, http.StatusConflict, "The settings were changed somewhere else meanwhile. Nothing was saved.")
		return
	}

	items := map[string]settingItem{}
	for _, section := range form.Sections {
		for _, item := range section.Settings {
			if item.Type != settingTypeTest {
				items[item.Key] = item
			}
		}
	}

	merged := make(map[string]any, len(before))
	for key, value := range before {
		merged[key] = value
	}
	names := make([]string, 0, len(patch.Changes))
	for key := range patch.Changes {
		names = append(names, key)
	}
	sort.Strings(names)

	for _, key := range names {
		item, known := items[key]
		if !known {
			writeJSON(w, http.StatusBadRequest, settingsRefusal{
				Error: "This server has no setting “" + cutRunes(printableText(key), 40) + "” that can be changed here. Nothing was saved.",
				Code:  codeBadSetting,
			})

			return
		}
		value, err := settingValue(item, patch.Changes[key])
		if err != nil {
			writeJSON(w, http.StatusBadRequest, settingsRefusal{
				Error: item.Name + " " + err.Error() + ". Nothing was saved.", Code: codeBadSetting, Setting: key,
			})

			return
		}
		merged[key] = value
	}

	next, err := typedConfiguration(merged)
	if err != nil {
		p.API.LogWarn("Settings sent from Matty could not be prepared", "user_id", userID)
		writeError(w, http.StatusBadRequest, "Those values do not fit the settings. Nothing was saved.")

		return
	}
	next.normalize()

	if !patch.Confirm {
		warnings, err := p.settingsWarnings(r, c, userID, current, next)
		if err != nil {
			writeCodedError(w, http.StatusServiceUnavailable, "This server could not read its app check records. Try again in a moment.", accessCodeStore)
			return
		}
		if len(warnings) > 0 {
			writeJSON(w, http.StatusConflict, settingsRefusal{
				Error: "This change needs confirming. " + strings.Join(warnings, " "), Code: codeSettingsConfirm, Warnings: warnings,
			})

			return
		}
	}

	typed, err := settingsMap(next)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The settings could not be prepared, so nothing was changed.")
		return
	}

	result := settingsPatched{OK: true}
	changed := []string{}
	for key, value := range typed {
		if !reflect.DeepEqual(before[key], value) {
			changed = append(changed, key)
		}
	}
	sort.Strings(changed)
	result.Changed = len(changed)
	for _, key := range names {
		if !sameSetting(merged[key], typed[key]) {
			result.Adjusted = append(result.Adjusted, items[key].Name)
		}
	}

	if appErr := p.savePluginSettings(typed); appErr != nil {
		p.API.LogWarn("The settings changed from Matty could not be saved", "user_id", userID, "error", appErr.Error())
		writeError(w, http.StatusInternalServerError, "Mattermost refused to save the settings. The server log has the reason.")

		return
	}

	// Which settings, for the log, and never what to.
	p.API.LogInfo("A system admin changed the plugin settings from Matty", "user_id", userID, "settings", strings.Join(changed, ", "))

	if _, touched := patch.Changes["BroadcastBoxURL"]; touched {
		if err := next.validate(); err != nil {
			result.Warning = "Saved, but there is nothing to watch: " + err.Error() + "."
		}
	}
	if result.Form, err = settingsFormOf(schema, next); err != nil {
		writeError(w, http.StatusInternalServerError, "The settings were saved, but could not be read back.")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// settingValue reads one value as its setting's type. The error completes a
// sentence that begins with the setting's name, and never holds the value.
func settingValue(item settingItem, raw json.RawMessage) (any, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, errors.New("was sent with no value")
	}

	switch item.Type {
	case "bool":
		var on bool
		if json.Unmarshal(raw, &on) != nil {
			return nil, errors.New("is a switch, on or off")
		}

		return on, nil

	case "number":
		var number int
		if json.Unmarshal(raw, &number) != nil {
			return nil, errors.New("must be a whole number")
		}

		return number, nil
	}

	var text string
	if json.Unmarshal(raw, &text) != nil {
		return nil, errors.New("must be text")
	}
	if len(text) > maxSettingText {
		return nil, fmt.Errorf("is longer than %d KB", maxSettingText>>10)
	}

	switch item.Type {
	case "dropdown":
		if !slices.ContainsFunc(item.Options, func(option settingOption) bool { return option.Value == text }) {
			return nil, errors.New("is not one of its choices")
		}

	case settingTypeMinimum:
		text = strings.TrimSpace(text)
		if (&configuration{MinimumAppVersion: text}).appMinimumProblem() != "" {
			return nil, errors.New("must be a version such as 0.1.32, “latest” or blank")
		}

	case "longtext":

	default:
		if strings.ContainsAny(text, "\r\n") {
			return nil, errors.New("must be one line")
		}
	}

	// Asterisks are what a secret looks like once it is hidden, never the
	// secret itself.
	if item.Secret && text == redactedSetting {
		return nil, errors.New("was sent as asterisks, which is how a saved one is hidden")
	}

	// Most secrets are kept without the spaces around them, so spaces alone
	// would remove the saved one, which is asked for with "".
	if item.Secret && text != "" && strings.TrimSpace(text) == "" {
		return nil, errors.New("was sent as spaces only")
	}

	return text, nil
}

// sameSetting is whether a setting was kept as sent, spaces around it aside.
func sameSetting(sent, kept any) bool {
	sentText, ok := sent.(string)
	if ok {
		keptText, _ := kept.(string)
		return strings.TrimSpace(sentText) == strings.TrimSpace(keptText)
	}

	return fmt.Sprint(sent) == fmt.Sprint(kept)
}

// settingsWarnings is what a change would shut out that an admin should hear
// of first: the Matty that asks for it, which could then not undo it, and every
// browser. Neither is refused outright, because the System Console still opens
// the settings after either.
func (p *Plugin) settingsWarnings(r *http.Request, c *plugin.Context, userID string, current, next *configuration) ([]string, error) {
	var warnings []string

	if saysMatty, version := mattyOf(r.UserAgent()); saysMatty {
		refusal := appOutdatedText(p.appMinimumFor(next), version)
		if refusal == "" && next.appCheckMode() == appCheckRequire {
			// Read from the store and judged here: verdictOf would remember
			// what the settings not saved yet make of it.
			var result *appCheckResult
			if sessionID := sessionOf(c); sessionID != "" {
				var err error
				if result, err = p.readResult(sessionID, p.appCheck().now()); err != nil {
					return nil, err
				}
			}
			switch {
			case result == nil || result.User != userID || !result.Verified:
				refusal = "This copy of Matty has not passed the app check."
			case !p.stillCounts(result, next):
				refusal = "This copy of Matty passes the app check now, and would not under these settings."
			default:
				refusal = p.appProvenText(result, next)
			}
		}
		if refusal != "" {
			warnings = append(warnings, "Saving this locks out the Matty you are using now. "+refusal+
				" Afterwards, only the System Console can change it back.")
		}
	}

	if next.appCheckRefusesOthers() && !current.appCheckRefusesOthers() {
		warnings = append(warnings, "The web panel stops working for everybody, in browsers and in Mattermost's own apps.")
	}

	return warnings, nil
}
