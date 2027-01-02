package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/appcheck"
)

// Twitch live changed VillaNET's oldest promise: with either Twitch switch on,
// the server contacts Twitch, and a browser may too (design/twitch-live.md
// §10). 3.4.0 adds two more exceptions, Steam and Hytale, each with a browser
// of its own going there to sign in (design/3.4.0.md §7). With push
// notifications on, the server also posts to the UnifiedPush push servers
// people's phones name (docs/push.md): a fourth. With Look for updates on, the
// server asks GitHub for the plugin's newest release (docs/updates.md): a
// fifth. Notices go to the ntfy server an admin enters (docs/ntfy.md): a
// sixth. Every change is to be stated honestly everywhere, so every sentence
// that promises nobody is contacted must name all six, or be on the short
// list below with the reason it stays true as it is. A count of the cases ("in exactly two cases") is such a
// promise too: one that leaves a service out is the same mistake in a number.

// noOutsideContact is the shape of such a promise. "Only outside
// connections" is here because the Mumble setting's help text says it in
// those words, and an early 3.4.0 build left that sentence naming Twitch alone.
// "Contacts besides" is the list in the security chapter, which once left
// GitHub out. "Other outbound connections" is a list of them too, in the
// pop-out link's chapter.
var noOutsideContact = regexp.MustCompile(`(?i)never contact|no outside requests|no external network requests|only outbound connection|only outside connections?|other outbound connections?|talks? only to this server|in exactly \w+ cases|contacts? besides`)

// noOutsideContactExceptions are what every such promise must name.
var noOutsideContactExceptions = []string{"Twitch", "Steam", "Hytale", "UnifiedPush", "ntfy", "GitHub", "GIPHY"}

// noOutsideContactExempt are the promises that stay true with Twitch, Steam,
// Hytale, push notifications, notices to ntfy, plugin updates and the GIF picker
// on, each with why.
var noOutsideContactExempt = map[string]string{
	"Browsers never contact Broadcast Box at all": "about Broadcast Box only, which none of the seven changes",
}

// namesEveryException is whether a sentence names Twitch, Steam, Hytale,
// UnifiedPush, ntfy, GitHub and GIPHY.
// documents is every document a reader is given: the front page, the manual
// (each chapter in docs/, so a chapter added later is read too) and LOCKDOWN.md.
func documents(t *testing.T) []string {
	manual, err := filepath.Glob("../docs/*.md")
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(manual), 9, "the manual's chapters in docs/")
	return append(append([]string{"../README.md"}, manual...), "../LOCKDOWN.md")
}

func namesEveryException(sentence string) bool {
	for _, name := range noOutsideContactExceptions {
		if !strings.Contains(sentence, name) {
			return false
		}
	}

	return true
}

// sentencesOf splits prose into sentences, roughly but well enough: a full
// stop, a question or an exclamation mark, and the space after it.
func sentencesOf(text string) []string {
	flat := strings.Join(strings.Fields(text), " ")

	var sentences []string
	for _, found := range regexp.MustCompile(`[^.!?]+(?:[.!?]+|$)`).FindAllString(flat, -1) {
		if sentence := strings.TrimSpace(found); sentence != "" {
			sentences = append(sentences, sentence)
		}
	}

	return sentences
}

func TestEveryNoOutsideContactPromiseNamesEveryException(t *testing.T) {
	var texts []string

	raw, err := os.ReadFile("../plugin.json")
	require.NoError(t, err)
	var manifest struct {
		SettingsSchema struct {
			Sections []struct {
				Settings []struct {
					HelpText string `json:"help_text"`
				} `json:"settings"`
			} `json:"sections"`
		} `json:"settings_schema"`
	}
	require.NoError(t, json.Unmarshal(raw, &manifest))
	for _, section := range manifest.SettingsSchema.Sections {
		for _, setting := range section.Settings {
			texts = append(texts, setting.HelpText)
		}
	}

	for _, name := range documents(t) {
		document, err := os.ReadFile(name)
		require.NoError(t, err)
		texts = append(texts, string(document))
	}

	for _, text := range texts {
		for _, sentence := range sentencesOf(text) {
			if !noOutsideContact.MatchString(sentence) || namesEveryException(sentence) {
				continue
			}

			exempt := false
			for phrase := range noOutsideContactExempt {
				exempt = exempt || strings.Contains(sentence, phrase)
			}
			require.True(t, exempt, "this promise is not true with Twitch, Steam, Hytale, push notifications, notices to ntfy, plugin updates and the GIF picker on, and does not name all seven: %q", sentence)
		}
	}
}

// The pattern is only as good as the wordings it knows, so here are the ones
// the documents have used, the stale Mumble sentence among them.
func TestTheNoOutsideContactPatternKnowsEveryWording(t *testing.T) {
	for _, sentence := range []string{
		"Browsers never contact Broadcast Box at all.",
		"The panel makes no outside requests.",
		"This is the plugin's only outbound connection besides Broadcast Box itself.",
		"Besides Broadcast Box, this, the title lookups and **Show people live on Twitch** are the only outside connections VillaNET makes.",
		"The browser talks only to this server.",
		"A browser leaves this server in exactly four cases.",
		"**What the server contacts besides Broadcast Box**, each only when an admin has switched it on: the Mumble server.",
	} {
		require.True(t, noOutsideContact.MatchString(sentence), "the pattern misses %q", sentence)
	}
}

// The same for the settings page alone, section subtitles included, which the
// test above does not read.
func TestEverySettingPromiseOfNoOutsideContactNamesEveryException(t *testing.T) {
	raw, err := os.ReadFile("../plugin.json")
	require.NoError(t, err)

	var manifest struct {
		SettingsSchema struct {
			Sections []struct {
				Subtitle string `json:"subtitle"`
				Settings []struct {
					HelpText string `json:"help_text"`
				} `json:"settings"`
			} `json:"sections"`
		} `json:"settings_schema"`
	}
	require.NoError(t, json.Unmarshal(raw, &manifest))

	var texts []string
	for _, section := range manifest.SettingsSchema.Sections {
		texts = append(texts, section.Subtitle)
		for _, setting := range section.Settings {
			texts = append(texts, setting.HelpText)
		}
	}

	for _, text := range texts {
		for _, sentence := range sentencesOf(text) {
			if noOutsideContact.MatchString(sentence) {
				require.True(t, namesEveryException(sentence), "this promise does not name Twitch, Steam, Hytale, UnifiedPush, ntfy, GitHub and GIPHY: %q", sentence)
			}
		}
	}
}

// With the soundboard on, VillaNET's Mumble connection sends audio, and it was
// never true that it received none: Mumble sends it the audio of whoever talks
// where it is parked, which it drops unheard (design/3.2.0.md §10.2). So no
// document may promise that it never receives a byte, the System Console's
// help texts included.
func TestNoDocSaysThePluginNeverReceivesAudio(t *testing.T) {
	for _, name := range append(documents(t), "../plugin.json") {
		document, err := os.ReadFile(name)
		require.NoError(t, err)
		require.NotContains(t, strings.Join(strings.Fields(string(document)), " "), "never receives a byte", name)
	}
}

// Addresses on a home network and home folders in the manual and the notes are
// made up: those LOCKDOWN.md uses, and /home/user.
func TestTheNotesUseExampleAddresses(t *testing.T) {
	private := regexp.MustCompile(`\b(?:10\.\d{1,3}|192\.168|172\.(?:1[6-9]|2\d|3[01]))\.\d{1,3}\.\d{1,3}\b`)
	home := regexp.MustCompile("(?m)(?:^|[\\s\"'`(])/home/\\w+")

	names := documents(t)
	for _, pattern := range []string{"../design/*.md", "../design/*.json", "../contract/*.md"} {
		found, err := filepath.Glob(pattern)
		require.NoError(t, err)
		require.NotEmpty(t, found, pattern)
		names = append(names, found...)
	}

	for _, name := range names {
		document, err := os.ReadFile(name)
		require.NoError(t, err)
		for _, address := range private.FindAllString(string(document), -1) {
			// A whole range is nobody's, and 10.0.2.2 is every emulator's.
			if !strings.HasSuffix(address, ".0") && address != "10.0.2.2" {
				require.True(t, strings.HasPrefix(address, "192.168.1."), "%s: %s", name, address)
			}
		}
		for _, folder := range home.FindAllString(string(document), -1) {
			require.True(t, strings.HasSuffix(folder, "/home/user"), "%s: %s", name, folder)
		}
	}
}

// What the app check goes by is built in, and the words on it say as of when and
// how many roots there are. They go along with every newer copy.
func TestTheWordsOnTheAppCheckGoWithWhatIsBuiltIn(t *testing.T) {
	flat := func(name string) string {
		document, err := os.ReadFile(name)
		require.NoError(t, err)

		return strings.Join(strings.Fields(string(document)), " ")
	}

	security, console := flat("../docs/security.md"), flat("../plugin.json")
	require.Contains(t, security, "list of revoked attestation keys (as of "+appcheck.RevocationListDate+")")
	require.Contains(t, security, "GrapheneOS's keys (as of "+appcheck.GrapheneOSListDate+")")
	require.Contains(t, console, "list of revoked attestation keys as of "+appcheck.RevocationListDate+",")
	require.Contains(t, console, "GrapheneOS's keys as of "+appcheck.GrapheneOSListDate+")")

	roots, err := appcheck.GoogleRoots()
	require.NoError(t, err)
	require.Len(t, roots, 3, "write another number here and below")
	contract := flat("../contract/README.md")
	for _, document := range []string{security, contract} {
		require.Contains(t, document, "one of Google's three hardware attestation roots")
	}
	for root := range roots {
		require.Contains(t, contract, "`"+root[:8]+"..."+root[len(root)-4:]+"`")
	}
}

// With Minimum Matty version set to the latest release, the server asks
// GitHub for Matty's newest release, whatever Look for updates says
// (docs/security.md, "The minimum Matty"). So a sentence that ties GitHub to
// Look for updates or to the plugin's updates alone (nothing is asked of
// GitHub with it off, GitHub only if it is on, "GitHub, for the plugin's
// updates" in a list of what is contacted) must also name the minimum.
var githubForUpdatesAlone = regexp.MustCompile(`(?i)github[^.]*(?:\bonly\b|\bnothing\b|\bnever\b)[^.]*(?:look for updates|updates)|(?:\bonly\b|\bnothing\b|\bnever\b)[^.]*github[^.]*(?:look for updates|updates)|(?:look for updates|updates)[^.]*(?:\bonly\b|\bnothing\b|\bnever\b)[^.]*github|nothing is asked of github|github,? (?:only )?(?:if|while) [^.]*look for updates|github,? for (?:\*\*)?(?:look for updates|the plugin's updates|plugin updates)|(?:look for updates|plugin's updates)(?:\*\*)? \(github\)`)

// namesTheMinimum is whether a sentence names the other reason GitHub is
// asked, or keeps to the plugin's own releases ("about Matty Plugin's
// releases").
func namesTheMinimum(sentence string) bool {
	lower := strings.ReplaceAll(strings.ToLower(sentence), "’", "'")
	for _, words := range []string{"minimum matty version", "matty's releases", "matty's newest release", "about matty plugin's releases"} {
		if strings.Contains(lower, words) {
			return true
		}
	}

	return false
}

func TestNoSentenceTiesGitHubToThePluginsUpdatesAlone(t *testing.T) {
	raw, err := os.ReadFile("../plugin.json")
	require.NoError(t, err)
	var manifest struct {
		SettingsSchema struct {
			Sections []struct {
				Subtitle string `json:"subtitle"`
				Settings []struct {
					HelpText string `json:"help_text"`
				} `json:"settings"`
			} `json:"sections"`
		} `json:"settings_schema"`
	}
	require.NoError(t, json.Unmarshal(raw, &manifest))

	texts := map[string]string{}
	for _, section := range manifest.SettingsSchema.Sections {
		texts["plugin.json subtitle "+section.Subtitle] = section.Subtitle
		for _, setting := range section.Settings {
			texts["plugin.json "+setting.HelpText[:min(40, len(setting.HelpText))]] = setting.HelpText
		}
	}
	for _, name := range append(documents(t), "../contract/README.md", "../webapp/src/updateAdmin.ts") {
		document, err := os.ReadFile(name)
		require.NoError(t, err)
		texts[name] = string(document)
	}

	var found []string
	for name, text := range texts {
		for _, sentence := range sentencesOf(text) {
			if githubForUpdatesAlone.MatchString(sentence) && !namesTheMinimum(sentence) {
				found = append(found, name+": "+sentence)
			}
		}
	}
	require.Empty(t, found, "these tie GitHub to Look for updates or to the plugin's updates alone, and do not name Minimum Matty version")
}

// The pattern knows the wordings the documents used before the minimum
// could be the latest release, and lets through the ones that name it.
func TestTheGitHubPatternKnowsEveryWording(t *testing.T) {
	for _, sentence := range []string{
		"Off by default, and then nothing is asked of GitHub.",
		"Look for updates is off: nothing is asked of GitHub.",
		"**GitHub, only if an admin switches on \"Look for updates\"** (off by default, under **Updates**).",
		"That is the Mumble server for voice, and GitHub for **Look for updates**.",
		"Matty contacts Twitch, and GitHub, for the plugin's updates, by the Mattermost server.",
		"Hytale names (Hytale), the plugin's updates (GitHub) and UnifiedPush push servers.",
		"**Look for updates** (GitHub) are the only outside connections Matty makes.",
	} {
		require.True(t, githubForUpdatesAlone.MatchString(sentence), "the pattern misses %q", sentence)
		require.False(t, namesTheMinimum(sentence), sentence)
	}
	require.True(t, namesTheMinimum("GitHub, for Look for updates and for Minimum Matty version at the latest release."))
}
