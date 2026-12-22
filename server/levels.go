package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
)

// Levels: the more somebody chats, the higher their level, in the way MEE6
// counts it. Off until an admin turns it on (Levels, Let people earn levels by
// chatting); while it is off nothing is counted, nothing is written, and GET
// /levels and GET /levels/person refuse.
//
// What earns, cheapest first, so that a post that does not count costs a few
// comparisons and a map lookup: levels on; a post made with a session; a
// plain message (no system post, no shared clip or plan card); not from a
// webhook, a bot or a plugin, and not the plugin's own bot; not from a shared
// channel; made in the last five minutes (no imports); at least 3 letters or
// digits once links, mentions, emoji and formatting are taken out; a channel
// that earns: not a direct message ever, a group message only while the
// setting allows it, not in a channel listed as earning nothing (each
// channel's kind is read once and remembered); a burst guard (more than 8
// such posts in 30 seconds stops earning for 5 minutes); the cooldown since
// the person's last award; not the same words as any of their last 10
// counted messages. Then, and only then, what costs a lookup every time: an
// author who is a person, not a bot, not a guest, not deactivated. No hook
// here reads the store.
//
// A message earns a whole number of XP between the two settings, times the
// rate, chosen at random. The XP from level n to n+1 is 5n² + 50n + 100, so
// level 10 takes 4,675 in all; only the server knows it, and GET
// /levels/person says what a rank card shows.
//
// Deleting a message within 24 hours of posting it takes its XP back; the
// last 20 awards of each person are kept for that. An older message keeps its
// XP, and the hook returns before anything else for one.
//
// A deactivated account keeps its XP, and is left out of the levels, the
// Chat board and the ranks until it is active again; until then its rank
// card is the card of somebody with no XP.
//
// Kept in the store as one document, levels: each person's XP, counted
// messages, their last award and their recent awards. Each node keeps what it
// counted in memory and writes it on top of what the store holds, by
// compare-and-set, at most every 30 seconds, and at once when somebody's
// level changes. The cooldown, the burst guard and the recent words are
// memory only.

const (
	kvLevels = "levels"

	// The document's own format, not the plugin's version.
	levelsFormat = 1

	levelsOffText   = "Levels are off on this server."
	levelsIDText    = "That is not somebody's id."
	levelsStoreText = "Mattermost did not answer just now. Try again in a moment."
	levelsCodeOff   = "off"

	// How often the document is written, read and the board worked out.
	levelWriteEvery = 30 * time.Second

	// A compare-and-set lost to another node is tried again this many times.
	levelWriteTries = 3

	// A message whose XP can be taken back by deleting it, and how many
	// such awards are kept a person.
	levelTakeBackFor = 24 * time.Hour
	levelRecentKept  = 20

	// A post older than this when it arrives is an import, not somebody
	// talking now.
	levelFreshFor = 5 * time.Minute

	// The same words as any of somebody's last this-many counted messages
	// earn nothing.
	levelWordsKept = 10

	// The burst guard.
	levelBurstWindow = 30 * time.Second
	levelBurstMost   = 8
	levelBurstPause  = 5 * time.Minute

	// At least this many letters or digits.
	levelLeastLetters = 3

	// The rows of the Chat board.
	levelBoardRows = 10

	// How long a name on the board is taken as it is before it is read again.
	levelNameFresh = 10 * time.Minute

	// How long whether somebody's account is deactivated is taken as it is
	// before Mattermost is asked again, and how many accounts one ask names.
	levelAccountFresh = 10 * time.Minute
	levelAccountBatch = 200

	// Channels remembered by their kind, and a line of the no-XP list that
	// names no channel, for how long.
	levelChannelsKept = 4096
	levelMissFor      = time.Minute

	// The most XP anybody can be given by hand or by an import.
	levelMostXP = 1_000_000_000

	// The settings' bounds.
	levelXPMost        = 1000
	levelCooldownMost  = 3600
	levelDefaultXPMin  = 15
	levelDefaultXPMax  = 25
	levelDefaultRate   = "1"
	levelAnnounceOff   = "off"
	levelAnnounceMe    = "person"
	levelAnnounceHere  = "channel"
	levelAnnounceNamed = "named"
)

// levelRates are the rates an admin can choose.
var levelRates = map[string]float64{"0.25": 0.25, "0.5": 0.5, "1": 1, "1.5": 1.5, "2": 2, "3": 3}

// normalizeLevels keeps the Levels settings to what they can be.
func (c *configuration) normalizeLevels() {
	if c.LevelXPMin < 1 {
		c.LevelXPMin = 1
	}
	if c.LevelXPMin > levelXPMost {
		c.LevelXPMin = levelXPMost
	}
	if c.LevelXPMax < c.LevelXPMin {
		c.LevelXPMax = c.LevelXPMin
	}
	if c.LevelXPMax > levelXPMost {
		c.LevelXPMax = levelXPMost
	}
	if c.LevelCooldownSeconds < 0 {
		c.LevelCooldownSeconds = 0
	}
	if c.LevelCooldownSeconds > levelCooldownMost {
		c.LevelCooldownSeconds = levelCooldownMost
	}

	c.LevelRate = strings.TrimSpace(c.LevelRate)
	if _, known := levelRates[c.LevelRate]; !known {
		c.LevelRate = levelDefaultRate
	}

	switch c.LevelAnnounce {
	case levelAnnounceOff, levelAnnounceMe, levelAnnounceHere, levelAnnounceNamed:
	default:
		c.LevelAnnounce = levelAnnounceMe
	}
	c.LevelAnnounceChannel = strings.TrimSpace(c.LevelAnnounceChannel)

	lines := []string{}
	for _, line := range strings.Split(c.LevelNoXPChannels, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	c.LevelNoXPChannels = strings.Join(lines, "\n")
}

func (c *configuration) levelRate() float64 {
	if rate, known := levelRates[c.LevelRate]; known {
		return rate
	}

	return 1
}

// ---- The curve ----

// levelNeeds is the XP that takes somebody from level to level+1.
func levelNeeds(level int) int64 {
	n := int64(level)

	return 5*n*n + 50*n + 100
}

// levelOf is the level a total of XP comes to, the XP inside it and the XP
// the level needs in all.
func levelOf(xp int64) (level int, into, needs int64) {
	into = max(xp, 0)
	for {
		needs = levelNeeds(level)
		if into < needs {
			return level, into, needs
		}
		into -= needs
		level++
	}
}

// ---- What a message is ----

var (
	levelLinkPattern    = regexp.MustCompile(`(?i)\b(?:https?|ftp)://\S+|\bwww\.\S+|\bmailto:\S+`)
	levelMentionPattern = regexp.MustCompile(`[@~][\p{L}\p{N}._-]+`)
	levelEmojiPattern   = regexp.MustCompile(`:[a-z0-9_+-]+:`)
)

// levelWords is a message with links, mentions, channel links, emoji and
// formatting taken out, as lowercase letters and digits, words kept apart by
// one space; and how many letters and digits that is.
func levelWords(message string) (string, int) {
	text := levelLinkPattern.ReplaceAllString(message, " ")
	text = levelMentionPattern.ReplaceAllString(text, " ")
	text = levelEmojiPattern.ReplaceAllString(strings.ToLower(text), " ")

	var words strings.Builder
	count := 0
	space := false
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if space && words.Len() > 0 {
				words.WriteByte(' ')
			}
			space = false
			words.WriteRune(r)
			count++

			continue
		}
		space = true
	}

	return words.String(), count
}

func levelWordsSum(words string) uint64 {
	sum := fnv.New64a()
	_, _ = sum.Write([]byte(words))

	return sum.Sum64()
}

// ---- The document ----

// levelAward is one message that earned, kept so that deleting it takes its
// XP back when it is one of the person's last 20 awards, deleted within 24
// hours of posting.
type levelAward struct {
	Post string `json:"post"`
	XP   int64  `json:"xp"`
	At   int64  `json:"at"` // when the message was posted, Unix ms
}

// levelEntry is one person in the document.
type levelEntry struct {
	XP       int64        `json:"xp"`
	Messages int64        `json:"messages"`
	At       int64        `json:"at,omitempty"` // their last award, Unix ms
	Recent   []levelAward `json:"recent,omitempty"`
}

type levelsDocument struct {
	Format int                   `json:"format"`
	People map[string]levelEntry `json:"people"`
}

// levelChange is what this node counted for one person and has not written
// yet.
type levelChange struct {
	xp        int64
	messages  int64
	at        int64
	awarded   []levelAward
	takenBack map[string]bool
}

// then is this change followed by a later one.
func (c *levelChange) then(later *levelChange) *levelChange {
	if later == nil {
		return c
	}
	merged := &levelChange{
		xp:       c.xp + later.xp,
		messages: c.messages + later.messages,
		at:       max(c.at, later.at),
		awarded:  append(slices.Clone(c.awarded), later.awarded...),
	}
	for id := range c.takenBack {
		merged.takeBack(id)
	}
	for id := range later.takenBack {
		merged.takeBack(id)
	}

	return merged
}

func (c *levelChange) takeBack(postID string) {
	if c.takenBack == nil {
		c.takenBack = map[string]bool{}
	}
	c.takenBack[postID] = true
}

// on is an entry with this change on top: the awards it took back are taken
// out of the XP and the count wherever they are, and the recent awards are
// kept to the last 24 hours and the last 20.
func (c *levelChange) on(entry levelEntry, now time.Time) levelEntry {
	if c == nil {
		return entry
	}

	entry.XP += c.xp
	entry.Messages += c.messages
	entry.At = max(entry.At, c.at)

	recent := make([]levelAward, 0, len(entry.Recent)+len(c.awarded))
	for _, award := range append(slices.Clone(entry.Recent), c.awarded...) {
		if c.takenBack[award.Post] {
			entry.XP -= award.XP
			entry.Messages--

			continue
		}
		recent = append(recent, award)
	}
	entry.XP = max(entry.XP, 0)
	entry.Messages = max(entry.Messages, 0)
	entry.Recent = keptAwards(recent, now)

	return entry
}

// keptAwards is the awards that can still be taken back, the newest 20.
func keptAwards(awards []levelAward, now time.Time) []levelAward {
	since := now.Add(-levelTakeBackFor).UnixMilli()
	kept := make([]levelAward, 0, len(awards))
	for _, award := range awards {
		if award.At >= since {
			kept = append(kept, award)
		}
	}
	if len(kept) > levelRecentKept {
		kept = kept[len(kept)-levelRecentKept:]
	}
	if len(kept) == 0 {
		return nil
	}

	return kept
}

// ---- The store ----

type levelName struct {
	username string
	display  string
	readAt   time.Time
}

// levelNoXP is the no-XP list as resolved.
type levelNoXP struct {
	setting string
	ids     map[string]bool
	missAt  time.Time // a line named no channel: resolved again after a minute
}

// levelStore is this node's memory of levels.
type levelStore struct {
	now  func() time.Time
	roll func(lo, hi int) int

	// One write of the document at a time on this node.
	writing sync.Mutex

	lock      sync.Mutex
	loaded    bool
	raw       []byte
	readAt    time.Time
	writtenAt time.Time
	stored    map[string]levelEntry
	pending   map[string]*levelChange
	urgent    bool

	// What a write has taken from pending and not yet written, so that
	// nobody's XP seems to drop while it is on its way.
	inFlight map[string]*levelChange

	// The view's levels, of everybody with any XP, and their word.
	levels  map[string]int
	version string

	// Memory only.
	last   map[string]time.Time // the last award this node gave
	words  map[string][]uint64
	bursts map[string][]time.Time
	paused map[string]time.Time
	kinds  map[string]model.ChannelType
	noXP   levelNoXP
	names  map[string]levelName

	// The deactivated accounts among the people with XP, and when each
	// account was last looked up. A deactivated account keeps its XP in the
	// store and is left out of the levels, the Chat board and the ranks.
	gone     map[string]bool
	lookedAt map[string]time.Time

	// The Chat board as last worked out, and the levels' word as a snapshot
	// last carried it.
	board      []chatEntry
	boardTotal int
	published  string

	kick chan struct{}
	stop chan struct{}
	done chan struct{}
}

func (p *Plugin) levels() *levelStore {
	p.levelsOnce.Do(func() {
		s := &levelStore{
			now:  time.Now,
			roll: func(lo, hi int) int { return lo + rand.IntN(hi-lo+1) }, //nolint:gosec // XP, not a secret
			kick: make(chan struct{}, 1),
		}
		s.forgetLocked()
		p.levelsState = s
	})

	return p.levelsState
}

// forgetLocked empties the memory.
func (s *levelStore) forgetLocked() {
	s.loaded = false
	s.raw = nil
	s.stored = map[string]levelEntry{}
	s.pending = map[string]*levelChange{}
	s.inFlight = nil
	s.levels = map[string]int{}
	s.version = levelsVersion(s.levels)
	s.last = map[string]time.Time{}
	s.words = map[string][]uint64{}
	s.bursts = map[string][]time.Time{}
	s.paused = map[string]time.Time{}
	s.kinds = map[string]model.ChannelType{}
	s.names = map[string]levelName{}
	s.gone = map[string]bool{}
	s.lookedAt = map[string]time.Time{}
	s.board = nil
	s.boardTotal = 0
}

// levelsVersion is the word that moves whenever the list of levels does: a
// person added or taken off, or a level changed.
func levelsVersion(levels map[string]int) string {
	raw, err := json.Marshal(levels)
	if err != nil {
		return ""
	}

	return shortSum(raw)
}

// viewLocked is somebody as this node sees them: what the store held when
// it was last read or written, and what this node counted since.
func (s *levelStore) viewLocked(userID string, now time.Time) levelEntry {
	entry := s.stored[userID]
	entry.Recent = slices.Clone(entry.Recent)

	return s.pending[userID].on(s.inFlight[userID].on(entry, now), now)
}

// everybodyLocked is everybody as this node sees them.
func (s *levelStore) everybodyLocked(now time.Time) map[string]levelEntry {
	people := make(map[string]levelEntry, len(s.stored)+len(s.pending))
	for userID := range s.stored {
		people[userID] = s.viewLocked(userID, now)
	}
	for userID := range s.inFlight {
		people[userID] = s.viewLocked(userID, now)
	}
	for userID := range s.pending {
		people[userID] = s.viewLocked(userID, now)
	}

	return people
}

// relevelLocked works the levels out again from the view, and is whether
// their word moved. A deactivated account is left out.
func (s *levelStore) relevelLocked(now time.Time) bool {
	levels := map[string]int{}
	for userID, entry := range s.everybodyLocked(now) {
		if entry.XP > 0 && !s.gone[userID] {
			level, _, _ := levelOf(entry.XP)
			levels[userID] = level
		}
	}
	s.levels = levels

	return s.setVersionLocked()
}

// relevelOneLocked is relevelLocked for one person.
func (s *levelStore) relevelOneLocked(userID string, now time.Time) bool {
	entry := s.viewLocked(userID, now)
	before, listed := s.levels[userID]
	if entry.XP <= 0 || s.gone[userID] {
		if !listed {
			return false
		}
		delete(s.levels, userID)

		return s.setVersionLocked()
	}

	level, _, _ := levelOf(entry.XP)
	if listed && level == before {
		return false
	}
	s.levels[userID] = level

	return s.setVersionLocked()
}

func (s *levelStore) setVersionLocked() bool {
	next := levelsVersion(s.levels)
	moved := next != s.version
	s.version = next

	return moved
}

// changeLocked is the change this node holds for somebody, made when there
// is none.
func (s *levelStore) changeLocked(userID string) *levelChange {
	change := s.pending[userID]
	if change == nil {
		change = &levelChange{}
		s.pending[userID] = change
	}

	return change
}

// ---- Counting ----

// knownBotID is the plugin's bot as already known, without asking anybody.
func (p *Plugin) knownBotID() string {
	p.bridgeLock.RLock()
	defer p.bridgeLock.RUnlock()

	return p.botUserID
}

// levelPostCounts is the cheap half of the rules: everything that needs no
// lookup and no memory. The words are returned for the rest.
func (p *Plugin) levelPostCounts(c *plugin.Context, post *model.Post, now time.Time) (string, bool) {
	if c == nil || c.SessionId == "" || post == nil || post.Id == "" || post.UserId == "" {
		return "", false
	}
	if post.Type != "" || strings.TrimSpace(post.Message) == "" || post.IsRemote() {
		return "", false
	}
	if propSaysTrue(post.GetProp(model.PostPropsFromWebhook)) ||
		propSaysTrue(post.GetProp(model.PostPropsFromBot)) ||
		propSaysTrue(post.GetProp(model.PostPropsFromPlugin)) {
		return "", false
	}
	if bot := p.knownBotID(); bot != "" && post.UserId == bot {
		return "", false
	}

	posted := time.UnixMilli(post.CreateAt)
	if post.CreateAt <= 0 || now.Sub(posted) > levelFreshFor || posted.Sub(now) > levelFreshFor {
		return "", false
	}

	return post.Message, true
}

// mayEarnLocked is the memory half: the burst guard, the cooldown and the
// recent words. Every post that reaches it is in a channel that earns, and
// counts toward the burst guard, earning or not.
func (s *levelStore) mayEarnLocked(userID string, sum uint64, now time.Time, cooldown time.Duration) bool {
	recent := s.bursts[userID][:0:0]
	for _, at := range s.bursts[userID] {
		if now.Sub(at) < levelBurstWindow {
			recent = append(recent, at)
		}
	}
	recent = append(recent, now)
	s.bursts[userID] = recent
	if len(recent) > levelBurstMost {
		s.paused[userID] = now.Add(levelBurstPause)
	}
	if until, paused := s.paused[userID]; paused {
		if now.Before(until) {
			return false
		}
		delete(s.paused, userID)
	}

	if !s.cooledLocked(userID, now, cooldown) {
		return false
	}

	return !slices.Contains(s.words[userID], sum)
}

// cooledLocked is whether somebody's last award is at least the cooldown
// ago, by this node's memory and by what the store held.
func (s *levelStore) cooledLocked(userID string, now time.Time, cooldown time.Duration) bool {
	last := s.last[userID]
	if stored := s.stored[userID].At; stored > 0 && time.UnixMilli(stored).After(last) {
		last = time.UnixMilli(stored)
	}

	return last.IsZero() || now.Sub(last) >= cooldown
}

// countForLevels is MessageHasBeenPosted's part: see the rules at the top.
func (p *Plugin) countForLevels(c *plugin.Context, post *model.Post) {
	cfg := p.getConfiguration()
	if !cfg.EnableLevels {
		return
	}

	s := p.levels()
	now := s.now()

	message, counts := p.levelPostCounts(c, post, now)
	if !counts {
		return
	}

	words, letters := levelWords(message)
	if letters < levelLeastLetters {
		return
	}
	sum := levelWordsSum(words)
	cooldown := time.Duration(cfg.LevelCooldownSeconds) * time.Second

	if !p.levelChannelEarns(cfg, post.ChannelId) {
		return
	}

	s.lock.Lock()
	earns := s.mayEarnLocked(post.UserId, sum, now, cooldown)
	s.lock.Unlock()
	if !earns {
		return
	}

	// Now the lookup.
	user, appErr := p.API.GetUser(post.UserId)
	if appErr != nil || user == nil || user.IsBot || user.DeleteAt != 0 || user.IsGuest() {
		return
	}

	s.lock.Lock()
	// Two posts at once: only one of them earns.
	if !s.cooledLocked(post.UserId, now, cooldown) || slices.Contains(s.words[post.UserId], sum) {
		s.lock.Unlock()

		return
	}

	before := s.levels[post.UserId]
	xp := max(int64(math.Round(float64(s.roll(cfg.LevelXPMin, cfg.LevelXPMax))*cfg.levelRate())), 1)

	change := s.changeLocked(post.UserId)
	change.xp += xp
	change.messages++
	change.at = max(change.at, now.UnixMilli())
	change.awarded = append(change.awarded, levelAward{Post: post.Id, XP: xp, At: post.CreateAt})

	s.last[post.UserId] = now
	kept := append(s.words[post.UserId], sum)
	if len(kept) > levelWordsKept {
		kept = kept[len(kept)-levelWordsKept:]
	}
	s.words[post.UserId] = kept
	s.names[post.UserId] = levelName{username: user.Username, display: displayNameOf(user), readAt: now}

	moved := s.relevelOneLocked(post.UserId, now)
	after := s.levels[post.UserId]
	if after != before {
		s.urgent = true
	}
	s.lock.Unlock()

	if moved {
		s.kickWrite()
	}

	if after > before {
		p.goSafely("saying somebody reached a level", func() {
			p.announceLevel(cfg, user, post.ChannelId, post.RootId, after)
		})
	}
}

// levelChannelEarns is whether a message in this channel can earn: never in a
// direct message, in a group message only while allowed, and never in a
// channel on the no-XP list. A channel that cannot be read earns nothing.
func (p *Plugin) levelChannelEarns(cfg *configuration, channelID string) bool {
	if channelID == "" {
		return false
	}

	s := p.levels()
	s.lock.Lock()
	kind, known := s.kinds[channelID]
	s.lock.Unlock()

	if !known {
		channel, appErr := p.API.GetChannel(channelID)
		if appErr != nil || channel == nil {
			return false
		}
		kind = channel.Type

		s.lock.Lock()
		if len(s.kinds) >= levelChannelsKept {
			s.kinds = map[string]model.ChannelType{}
		}
		s.kinds[channelID] = kind
		s.lock.Unlock()
	}

	switch kind {
	case model.ChannelTypeDirect:
		return false
	case model.ChannelTypeGroup:
		if !cfg.LevelCountGroupMessages {
			return false
		}
	}

	return !p.levelNoXPChannels(cfg)[channelID]
}

// levelNoXPChannels is the no-XP list as channel ids, resolved once for each
// version of the setting, and again a minute after a line named no channel.
// Resolving never puts the bot in a channel.
func (p *Plugin) levelNoXPChannels(cfg *configuration) map[string]bool {
	s := p.levels()
	now := s.now()

	s.lock.Lock()
	held := s.noXP
	s.lock.Unlock()

	if held.setting == cfg.LevelNoXPChannels && held.ids != nil && (held.missAt.IsZero() || now.Sub(held.missAt) < levelMissFor) {
		return held.ids
	}

	resolved := levelNoXP{setting: cfg.LevelNoXPChannels, ids: map[string]bool{}}
	for _, line := range strings.Split(cfg.LevelNoXPChannels, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		team, name, found := strings.Cut(line, "/")
		if !found {
			resolved.missAt = now
			continue
		}
		channel, appErr := p.API.GetChannelByNameForTeamName(strings.TrimSpace(team), strings.TrimSpace(name), false)
		if appErr != nil || channel == nil {
			resolved.missAt = now
			continue
		}
		resolved.ids[channel.Id] = true
	}

	s.lock.Lock()
	s.noXP = resolved
	s.lock.Unlock()

	return resolved.ids
}

// levelUpText is the level-up message.
func levelUpText(name string, level int) string {
	return fmt.Sprintf("%s reached level %d.", name, level)
}

// announceLevel says that somebody reached a level, as the admin chose: a
// message only they see where they posted, a post there, or a post in the
// channel named, by the plugin's bot. Where they posted is the channel and,
// for a reply, its thread.
func (p *Plugin) announceLevel(cfg *configuration, user *model.User, channelID, rootID string, level int) {
	if cfg.LevelAnnounce == levelAnnounceOff {
		return
	}

	botID := p.getBotUserID()
	if botID == "" {
		return
	}

	message := levelUpText(escapeMarkdown(defuseName(displayNameOf(user))), level)

	switch cfg.LevelAnnounce {
	case levelAnnounceMe:
		p.API.SendEphemeralPost(user.Id, &model.Post{UserId: botID, ChannelId: channelID, RootId: rootID, Message: message})

		return
	case levelAnnounceNamed:
		channelID = p.channelIDFor(cfg.LevelAnnounceChannel)
		if channelID == "" {
			return
		}
		rootID = ""
	}

	if _, appErr := p.API.CreatePost(&model.Post{UserId: botID, ChannelId: channelID, RootId: rootID, Message: message}); appErr != nil {
		p.API.LogWarn("Could not say that somebody reached a level", "error", appErr.Error())
	}
}

// MessageHasBeenDeleted takes back the XP of a message that is one of the
// person's last 20 awards, deleted within 24 hours of posting. It returns at
// once for a message posted more than 24 hours ago, which is every post a
// history cleanup deletes.
func (p *Plugin) MessageHasBeenDeleted(_ *plugin.Context, post *model.Post) {
	p.takeBackLevels(post)
}

func (p *Plugin) takeBackLevels(post *model.Post) {
	if post == nil || post.Id == "" || post.UserId == "" || post.CreateAt <= 0 {
		return
	}

	s := p.levels()
	now := s.now()
	if now.Sub(time.UnixMilli(post.CreateAt)) > levelTakeBackFor || !p.getConfiguration().EnableLevels {
		return
	}

	s.lock.Lock()
	found := false
	for _, award := range s.viewLocked(post.UserId, now).Recent {
		if award.Post == post.Id {
			found = true

			break
		}
	}
	if !found {
		s.lock.Unlock()

		return
	}
	before := s.levels[post.UserId]
	s.changeLocked(post.UserId).takeBack(post.Id)
	moved := s.relevelOneLocked(post.UserId, now)
	if s.levels[post.UserId] != before {
		s.urgent = true
	}
	s.lock.Unlock()

	if moved {
		s.kickWrite()
	}
}

// forgetLevels takes somebody off the levels, the Chat board and the ranks
// when their account is deactivated. Their XP stays in the store, so once
// the account is active again (lookUpLevelAccounts) they are back with the
// level they had. Only what this node counted for them and has not written,
// their cooldown and their recent words are dropped. Nothing is written.
func (p *Plugin) forgetLevels(userID string) {
	if userID == "" {
		return
	}

	s := p.levels()
	s.lock.Lock()
	now := s.now()
	delete(s.pending, userID)
	delete(s.last, userID)
	delete(s.words, userID)
	s.gone[userID] = true
	s.lookedAt[userID] = now
	moved := s.relevelOneLocked(userID, now)
	s.lock.Unlock()

	if p.refreshLevelBoard() || moved {
		p.publishRosterSoon()
	}
}

// lookUpLevelAccounts asks Mattermost whether the accounts of the people
// with XP are deactivated: each one never asked about here, or last asked
// about ten minutes ago. It is whether the levels' word moved. When
// Mattermost does not answer, what was known stands and is asked again on
// the next pass. Mattermost answers a deactivated account with DeleteAt set
// and leaves out one that was deleted; both are left out of the levels.
func (p *Plugin) lookUpLevelAccounts() bool {
	s := p.levels()

	s.lock.Lock()
	started := s.now()
	due := map[string]bool{}
	for userID := range s.stored {
		due[userID] = true
	}
	for userID := range s.inFlight {
		due[userID] = true
	}
	for userID := range s.pending {
		due[userID] = true
	}
	for userID := range due {
		if at, looked := s.lookedAt[userID]; looked && started.Sub(at) < levelAccountFresh {
			delete(due, userID)
		}
	}
	s.lock.Unlock()

	if len(due) == 0 {
		return false
	}

	ids := sortedIDs(due)
	looked := map[string]bool{} // by id: whether the account is deactivated or gone
	for start := 0; start < len(ids); start += levelAccountBatch {
		batch := ids[start:min(start+levelAccountBatch, len(ids))]
		users, appErr := p.API.GetUsersByIds(batch)
		if appErr != nil {
			break
		}
		for _, userID := range batch {
			looked[userID] = true
		}
		for _, user := range users {
			if user != nil && user.DeleteAt == 0 && looked[user.Id] {
				looked[user.Id] = false
			}
		}
	}

	s.lock.Lock()
	defer s.lock.Unlock()

	for userID, gone := range looked {
		// A deactivation told while this was asked about wins.
		if s.lookedAt[userID].After(started) {
			continue
		}
		s.lookedAt[userID] = started
		if gone {
			s.gone[userID] = true
		} else {
			delete(s.gone, userID)
		}
	}

	return s.relevelLocked(s.now())
}

// ---- Writing and reading ----

// kickWrite asks the loop to write at once. It never blocks.
func (s *levelStore) kickWrite() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func decodeLevels(raw []byte) (map[string]levelEntry, error) {
	if len(raw) == 0 {
		return map[string]levelEntry{}, nil
	}

	var doc levelsDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.Format > levelsFormat {
		return nil, fmt.Errorf("the levels were saved by a newer version of the plugin (format %d)", doc.Format)
	}
	if doc.People == nil {
		doc.People = map[string]levelEntry{}
	}

	return doc.People, nil
}

func encodeLevels(people map[string]levelEntry) ([]byte, error) {
	return json.Marshal(levelsDocument{Format: levelsFormat, People: people})
}

// flushLevels is the loop's pass: what this node counted is written when
// it is due (all: whatever there is), and otherwise what the store holds is
// read again every 30 seconds; then the board is worked out again.
func (p *Plugin) flushLevels(all bool) {
	s := p.levels()
	s.writing.Lock()
	defer s.writing.Unlock()

	now := s.now()
	s.lock.Lock()
	due := len(s.pending) > 0 && (all || s.urgent || !s.loaded || now.Sub(s.writtenAt) >= levelWriteEvery)
	stale := !s.loaded || now.Sub(s.readAt) >= levelWriteEvery
	s.lock.Unlock()

	on := p.getConfiguration().EnableLevels
	var moved bool
	var err error
	switch {
	case due:
		moved, err = p.writeLevelsLocked()
	case on && stale:
		moved, err = p.readLevelsLocked()
	}
	if err != nil {
		p.API.LogWarn("Could not keep the levels; they are tried again later", "error", err.Error())
	}

	if on && p.lookUpLevelAccounts() {
		moved = true
	}
	if on && p.refreshLevelBoard() {
		moved = true
	}

	// A word no snapshot has carried yet: a level that changed, somebody's
	// first XP, or levels just switched on.
	s.lock.Lock()
	unpublished := on && s.loaded && s.version != s.published
	s.lock.Unlock()

	if moved || unpublished {
		p.publishRosterSoon()
	}
}

// readLevels reads the document, and is whether the levels' word moved. It
// waits for a write on its way, so that what it read is never older than
// what that write leaves in memory.
func (p *Plugin) readLevels() (bool, error) {
	s := p.levels()
	s.writing.Lock()
	defer s.writing.Unlock()

	return p.readLevelsLocked()
}

// readLevelsLocked is readLevels for a caller that holds s.writing.
func (p *Plugin) readLevelsLocked() (bool, error) {
	s := p.levels()

	raw, appErr := p.API.KVGet(kvLevels)
	if appErr != nil {
		return false, appErr
	}
	people, err := decodeLevels(raw)
	if err != nil {
		return false, err
	}

	s.lock.Lock()
	defer s.lock.Unlock()

	now := s.now()
	s.readAt = now
	if s.loaded && string(raw) == string(s.raw) {
		return false, nil
	}
	s.loaded = true
	s.raw = raw
	s.stored = people

	return s.relevelLocked(now), nil
}

// writeLevelsLocked writes what this node counted on top of what the store
// holds, by compare-and-set. Called with s.writing held. What could not be
// written stays to be written next time.
func (p *Plugin) writeLevelsLocked() (bool, error) {
	s := p.levels()

	for try := 0; try < levelWriteTries; try++ {
		raw, appErr := p.API.KVGet(kvLevels)
		if appErr != nil {
			return false, appErr
		}
		people, err := decodeLevels(raw)
		if err != nil {
			// Never written over: everybody's XP is in it.
			return false, err
		}

		s.lock.Lock()
		now := s.now()
		taken := s.pending
		s.pending = map[string]*levelChange{}
		s.inFlight = taken
		urgent := s.urgent
		s.urgent = false
		s.lock.Unlock()

		for userID, change := range taken {
			entry := change.on(people[userID], now)
			if entry.XP == 0 && entry.Messages == 0 && len(entry.Recent) == 0 {
				delete(people, userID)
				continue
			}
			people[userID] = entry
		}

		encoded, err := encodeLevels(people)
		if err != nil {
			p.giveBackLevels(taken, urgent)

			return false, err
		}

		var old []byte
		if len(raw) > 0 {
			old = raw
		}
		written, appErr := p.API.KVCompareAndSet(kvLevels, old, encoded)
		if appErr != nil || !written {
			p.giveBackLevels(taken, urgent)
			if appErr != nil {
				return false, appErr
			}

			continue
		}

		s.lock.Lock()
		s.loaded = true
		s.raw = encoded
		s.stored = people
		s.inFlight = nil
		s.writtenAt = now
		s.readAt = now
		moved := s.relevelLocked(now)
		s.lock.Unlock()

		return moved, nil
	}

	return false, errors.New("the levels kept changing under this write")
}

// giveBackLevels puts back what a write took and could not write, before
// whatever was counted since.
func (p *Plugin) giveBackLevels(taken map[string]*levelChange, urgent bool) {
	s := p.levels()
	s.lock.Lock()
	defer s.lock.Unlock()

	for userID, change := range taken {
		s.pending[userID] = change.then(s.pending[userID])
	}
	s.inFlight = nil
	s.urgent = s.urgent || urgent
}

// changeLevels changes the document itself, for a system admin's tools and a
// deactivation: change is given everybody as the store holds them and says
// how many people it changed. What this node counted and has not written
// for the people named (for nobody named, everybody) is dropped first.
func (p *Plugin) changeLevels(change func(people map[string]levelEntry) int, userIDs ...string) (int, error) {
	return p.changeLevelsKeeping(false, change, userIDs...)
}

// mergeLevels is changeLevels for a change that keeps what everybody has,
// such as an import that keeps the larger XP: what this node counted is
// written first and nobody's cooldown starts again.
func (p *Plugin) mergeLevels(change func(people map[string]levelEntry) int) (int, error) {
	return p.changeLevelsKeeping(true, change)
}

func (p *Plugin) changeLevelsKeeping(keep bool, change func(people map[string]levelEntry) int, userIDs ...string) (int, error) {
	s := p.levels()
	s.writing.Lock()
	defer s.writing.Unlock()

	s.lock.Lock()
	counted := len(s.pending) > 0
	if !keep && len(userIDs) == 0 {
		s.pending = map[string]*levelChange{}
		s.last = map[string]time.Time{}
		s.words = map[string][]uint64{}
	}
	for _, userID := range userIDs {
		delete(s.pending, userID)
		delete(s.last, userID)
		delete(s.words, userID)
	}
	s.lock.Unlock()

	flushed := false
	if keep && counted {
		var err error
		if flushed, err = p.writeLevelsLocked(); err != nil {
			return 0, err
		}
	}

	for try := 0; try < levelWriteTries; try++ {
		raw, appErr := p.API.KVGet(kvLevels)
		if appErr != nil {
			return 0, appErr
		}
		people, err := decodeLevels(raw)
		if err != nil {
			return 0, err
		}

		changed := change(people)

		var written bool
		var encoded []byte
		switch {
		case len(raw) == 0 && len(people) == 0:
			written = true
		default:
			if encoded, err = encodeLevels(people); err != nil {
				return 0, err
			}
			var old []byte
			if len(raw) > 0 {
				old = raw
			}
			written, appErr = p.API.KVCompareAndSet(kvLevels, old, encoded)
			if appErr != nil {
				return 0, appErr
			}
		}
		if !written {
			continue
		}

		s.lock.Lock()
		now := s.now()
		s.loaded = true
		s.raw = encoded
		s.stored = people
		s.readAt = now
		moved := s.relevelLocked(now)
		s.lock.Unlock()

		p.refreshLevelBoard()
		if moved || flushed || changed > 0 {
			p.publishRosterSoon()
		}

		return changed, nil
	}

	return 0, errors.New("the levels kept changing under this change")
}

// ---- The board ----

// chatEntry is a row of the Chat board: the other boards' row, with XP and a
// level in place of seconds.
type chatEntry struct {
	Rank        int    `json:"rank"`
	Title       string `json:"title"`
	XP          int64  `json:"xp"`
	Level       int    `json:"level"`
	UserID      string `json:"userId"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
}

// levelRanked is one person by XP.
type levelRanked struct {
	userID string
	entry  levelEntry
}

// rankedLocked is everybody with XP whose account is not deactivated, the
// most first, then by id.
func (s *levelStore) rankedLocked(now time.Time) []levelRanked {
	everybody := s.everybodyLocked(now)
	ranked := make([]levelRanked, 0, len(everybody))
	for userID, entry := range everybody {
		if entry.XP > 0 && !s.gone[userID] {
			ranked = append(ranked, levelRanked{userID: userID, entry: entry})
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].entry.XP != ranked[j].entry.XP {
			return ranked[i].entry.XP > ranked[j].entry.XP
		}

		return ranked[i].userID < ranked[j].userID
	})

	return ranked
}

// refreshLevelBoard works the Chat board out again, reading the names of the
// people on it that are not known or are ten minutes old, and is whether it
// changed other than in XP.
func (p *Plugin) refreshLevelBoard() bool {
	s := p.levels()

	s.lock.Lock()
	now := s.now()
	ranked := s.rankedLocked(now)
	total := len(ranked)
	if len(ranked) > levelBoardRows {
		ranked = ranked[:levelBoardRows]
	}
	var unnamed []string
	for _, row := range ranked {
		if name, known := s.names[row.userID]; !known || now.Sub(name.readAt) >= levelNameFresh {
			unnamed = append(unnamed, row.userID)
		}
	}
	s.lock.Unlock()

	read := map[string]levelName{}
	for _, userID := range unnamed {
		if user, appErr := p.API.GetUser(userID); appErr == nil && user != nil {
			read[userID] = levelName{username: user.Username, display: displayNameOf(user), readAt: now}
		}
	}

	s.lock.Lock()
	defer s.lock.Unlock()

	for userID, name := range read {
		s.names[userID] = name
	}

	board := make([]chatEntry, 0, len(ranked))
	for i, row := range ranked {
		name := s.names[row.userID]
		level, _, _ := levelOf(row.entry.XP)
		title := name.display
		if title == "" {
			title = name.username
		}
		board = append(board, chatEntry{
			Rank: i + 1, Title: title, XP: row.entry.XP, Level: level,
			UserID: row.userID, Username: name.username, DisplayName: name.display,
		})
	}

	changed := total != s.boardTotal || !slices.EqualFunc(board, s.board, func(a, b chatEntry) bool {
		a.XP, b.XP = 0, 0

		return a == b
	})
	s.board, s.boardTotal = board, total

	return changed
}

// levelsRef is what the snapshot says of the levels: when to read them again.
type levelsRef struct {
	Version string `json:"version"`
}

// levelsOnSnapshot is the levels' word and the Chat board, while levels are
// on and the document has been read.
func (p *Plugin) levelsOnSnapshot() (*levelsRef, []chatEntry, int) {
	if !p.getConfiguration().EnableLevels {
		return nil, nil, 0
	}

	s := p.levels()
	s.lock.Lock()
	defer s.lock.Unlock()

	if !s.loaded {
		return nil, nil, 0
	}
	s.published = s.version

	return &levelsRef{Version: s.version}, slices.Clone(s.board), s.boardTotal
}

// ---- The loop ----

// startLevels starts the loop that writes, reads and works the board out.
// It runs whatever the setting says, and does nothing while levels are off
// but write what was counted before they went off.
func (p *Plugin) startLevels() {
	s := p.levels()

	s.lock.Lock()
	if s.stop != nil {
		s.lock.Unlock()

		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	s.stop, s.done = stop, done
	s.lock.Unlock()

	p.goSafely("levels", func() {
		defer close(done)

		ticker := time.NewTicker(levelWriteEvery)
		defer ticker.Stop()

		p.safely("levels", func() { p.flushLevels(false) })
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				p.safely("levels", func() { p.flushLevels(false) })
			case <-s.kick:
				p.safely("levels", func() { p.flushLevels(false) })
			}
		}
	})
}

// stopLevels stops the loop and writes what is left.
func (p *Plugin) stopLevels() {
	s := p.levels()

	s.lock.Lock()
	stop, done := s.stop, s.done
	s.stop, s.done = nil, nil
	s.lock.Unlock()

	if stop != nil {
		close(stop)
		<-done
	}

	p.flushLevels(true)
}

// levelsChanged follows a settings save: switched on, the levels are read
// at once; switched off, the snapshot stops naming them.
func (p *Plugin) levelsChanged(previous, cfg *configuration) {
	if previous != nil && previous.EnableLevels == cfg.EnableLevels {
		return
	}
	if cfg.EnableLevels {
		p.levels().kickWrite()
	}
	p.publishRosterSoon()
}

// ---- The routes ----

// levelsView is GET /api/v1/levels.
type levelsView struct {
	Version string         `json:"version"`
	People  map[string]int `json:"people"`
}

// levelPersonView is GET /api/v1/levels/person: what a rank card shows.
type levelPersonView struct {
	Level    int   `json:"level"`
	XP       int64 `json:"xp"`
	LevelXP  int64 `json:"levelXP"`
	NextXP   int64 `json:"nextXP"`
	Rank     int   `json:"rank"`
	Messages int64 `json:"messages"`
}

// levelsRefused refuses while levels are off, or when they have never been
// read and cannot be now, and is whether it did.
func (p *Plugin) levelsRefused(w http.ResponseWriter) bool {
	if !p.getConfiguration().EnableLevels {
		w.Header().Set("Cache-Control", "no-store")
		writeCodedError(w, http.StatusConflict, levelsOffText, levelsCodeOff)

		return true
	}

	s := p.levels()
	s.lock.Lock()
	loaded := s.loaded
	s.lock.Unlock()
	if !loaded {
		if _, err := p.readLevels(); err != nil {
			w.Header().Set("Cache-Control", "no-store")
			writeCodedError(w, http.StatusServiceUnavailable, levelsStoreText, accessCodeStore)

			return true
		}
	}

	return false
}

// handleLevels answers GET /api/v1/levels: everybody's level, for everybody
// with any XP, and its word, with ETag and 304.
func (p *Plugin) handleLevels(w http.ResponseWriter, r *http.Request) {
	if p.levelsRefused(w) {
		return
	}

	s := p.levels()
	s.lock.Lock()
	view := levelsView{Version: s.version, People: make(map[string]int, len(s.levels))}
	for userID, level := range s.levels {
		view.People[userID] = level
	}
	s.lock.Unlock()

	w.Header().Set("Cache-Control", "private, no-cache")
	if unchangedSince(w, r, view.Version) {
		return
	}

	writeJSON(w, http.StatusOK, view)
}

// levelPersonOf is somebody's rank card. A deactivated account has the card
// of somebody with no XP; its XP stays in the store.
func (s *levelStore) levelPersonOf(userID string) levelPersonView {
	s.lock.Lock()
	defer s.lock.Unlock()

	now := s.now()
	var entry levelEntry
	if !s.gone[userID] {
		entry = s.viewLocked(userID, now)
	}
	level, into, needs := levelOf(entry.XP)
	view := levelPersonView{Level: level, XP: max(entry.XP, 0), LevelXP: into, NextXP: needs, Messages: entry.Messages}
	if entry.XP > 0 {
		for i, row := range s.rankedLocked(now) {
			if row.userID == userID {
				view.Rank = i + 1

				break
			}
		}
	}

	return view
}

// handleLevelPerson answers GET /api/v1/levels/person?id=.
func (p *Plugin) handleLevelPerson(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !model.IsValidId(id) {
		w.Header().Set("Cache-Control", "no-store")
		writeError(w, http.StatusBadRequest, levelsIDText)

		return
	}
	if p.levelsRefused(w) {
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, p.levels().levelPersonOf(id))
}

// ---- The System Console's card ----

const (
	levelsAdminOnlyText  = "Only a system admin can change the levels."
	levelsNobodyText     = "Nobody has that username."
	levelsBadXPText      = "XP is a whole number from 0 to 1000000000."
	levelsBadActionText  = "That is not something the levels card can do."
	levelsNotExportText  = "That file is not a levels export."
	levelsNewerFileText  = "That export was made by a newer version of the plugin."
	levelsExportKind     = "matty-levels"
	levelsExportVersion  = 1
	maxLevelsImportBytes = 4 << 20
)

// levelsAdminView is the card: how many people have XP, all their XP, and
// the Chat board's top ten.
type levelsAdminView struct {
	Enabled  bool        `json:"enabled"`
	People   int         `json:"people"`
	XP       int64       `json:"xp"`
	Messages int64       `json:"messages"`
	Top      []chatEntry `json:"top"`
	Message  string      `json:"message,omitempty"`
}

// levelsExport is the file Export saves and Import takes.
type levelsExport struct {
	Kind          string                       `json:"kind"`
	Version       int                          `json:"version"`
	PluginVersion string                       `json:"pluginVersion"`
	ExportedAt    int64                        `json:"exportedAt"`
	People        map[string]levelsExportEntry `json:"people"`

	// On import: "larger" (the default) keeps whichever XP is larger for
	// each person; "replace" makes the levels exactly the file's.
	Mode string `json:"mode,omitempty"`
}

type levelsExportEntry struct {
	Username string `json:"username,omitempty"`
	XP       int64  `json:"xp"`
	Messages int64  `json:"messages"`
}

func (p *Plugin) levelsAdminNow(message string) levelsAdminView {
	p.refreshLevelBoard()

	s := p.levels()
	s.lock.Lock()
	defer s.lock.Unlock()

	view := levelsAdminView{Enabled: p.getConfiguration().EnableLevels, Top: slices.Clone(s.board), Message: message}
	if view.Top == nil {
		view.Top = []chatEntry{}
	}
	for _, entry := range s.everybodyLocked(s.now()) {
		if entry.XP > 0 {
			view.People++
			view.XP += entry.XP
		}
		view.Messages += entry.Messages
	}

	return view
}

// handleAdminLevels answers the card: GET for what it shows; POST
// {"action": "reset", "username"}, {"action": "resetAll"} or {"action":
// "set", "username", "xp"}.
func (p *Plugin) handleAdminLevels(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, levelsAdminOnlyText)
		return
	}
	w.Header().Set("Cache-Control", "no-store")

	switch r.Method {
	case http.MethodGet:
		if _, err := p.readLevels(); err != nil {
			writeCodedError(w, http.StatusServiceUnavailable, levelsStoreText, accessCodeStore)
			return
		}
		writeJSON(w, http.StatusOK, p.levelsAdminNow(""))
	case http.MethodPost:
		p.adminLevelsAction(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
	}
}

func (p *Plugin) adminLevelsAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action   string   `json:"action"`
		Username string   `json:"username"`
		XP       *float64 `json:"xp"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, levelsBadActionText)
		return
	}

	if body.Action == "resetAll" {
		count, err := p.changeLevels(func(people map[string]levelEntry) int {
			count := len(people)
			clear(people)

			return count
		})
		if err != nil {
			p.API.LogWarn("Could not reset the levels", "error", err.Error())
			writeCodedError(w, http.StatusServiceUnavailable, levelsStoreText, accessCodeStore)

			return
		}
		writeJSON(w, http.StatusOK, p.levelsAdminNow(fmt.Sprintf("Everybody's XP is gone: %s reset.", peopleCount(count))))

		return
	}

	if body.Action != "reset" && body.Action != "set" {
		writeError(w, http.StatusBadRequest, levelsBadActionText)
		return
	}
	if body.Action == "set" && (body.XP == nil || *body.XP < 0 || *body.XP > levelMostXP || *body.XP != math.Trunc(*body.XP)) {
		writeError(w, http.StatusBadRequest, levelsBadXPText)
		return
	}

	username := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(body.Username), "@"))
	user, appErr := p.API.GetUserByUsername(username)
	if username == "" || (appErr != nil && appErr.StatusCode == http.StatusNotFound) || (appErr == nil && user == nil) {
		writeError(w, http.StatusNotFound, levelsNobodyText)
		return
	}
	if appErr != nil {
		writeCodedError(w, http.StatusServiceUnavailable, levelsStoreText, accessCodeStore)
		return
	}

	var message string
	_, err := p.changeLevels(func(people map[string]levelEntry) int {
		if body.Action == "reset" {
			delete(people, user.Id)
			message = fmt.Sprintf("@%s has no XP now.", user.Username)

			return 1
		}

		entry := people[user.Id]
		entry.XP = int64(*body.XP)
		entry.Recent = nil
		if entry.XP == 0 && entry.Messages == 0 {
			delete(people, user.Id)
		} else {
			people[user.Id] = entry
		}
		level, _, _ := levelOf(entry.XP)
		message = fmt.Sprintf("@%s has %s XP now, level %d.", user.Username, strconv.FormatInt(entry.XP, 10), level)

		return 1
	}, user.Id)
	if err != nil {
		p.API.LogWarn("Could not change somebody's XP", "error", err.Error())
		writeCodedError(w, http.StatusServiceUnavailable, levelsStoreText, accessCodeStore)

		return
	}

	writeJSON(w, http.StatusOK, p.levelsAdminNow(message))
}

func peopleCount(count int) string {
	if count == 1 {
		return "1 person"
	}

	return strconv.Itoa(count) + " people"
}

// handleAdminLevelsExport answers GET /api/v1/admin/levels/export: the
// whole document as a file, with each person's username to read it by.
func (p *Plugin) handleAdminLevelsExport(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, levelsAdminOnlyText)
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")

	raw, appErr := p.API.KVGet(kvLevels)
	if appErr != nil {
		writeCodedError(w, http.StatusServiceUnavailable, levelsStoreText, accessCodeStore)
		return
	}
	people, err := decodeLevels(raw)
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, levelsStoreText, accessCodeStore)
		return
	}

	file := levelsExport{
		Kind: levelsExportKind, Version: levelsExportVersion, PluginVersion: manifestVersion,
		ExportedAt: time.Now().UnixMilli(), People: make(map[string]levelsExportEntry, len(people)),
	}
	for id, entry := range people {
		row := levelsExportEntry{XP: entry.XP, Messages: entry.Messages}
		if user, appErr := p.API.GetUser(id); appErr == nil && user != nil {
			row.Username = user.Username
		}
		file.People[id] = row
	}

	w.Header().Set("Content-Disposition", `attachment; filename="matty-levels.json"`)
	writeJSON(w, http.StatusOK, file)
}

// handleAdminLevelsImport answers POST /api/v1/admin/levels/import: an
// export taken back in, keeping the larger XP for each person, or, with
// "mode": "replace", exactly as the file says.
func (p *Plugin) handleAdminLevelsImport(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, levelsAdminOnlyText)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")

	var file levelsExport
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLevelsImportBytes)).Decode(&file); err != nil || file.Kind != levelsExportKind {
		writeError(w, http.StatusBadRequest, levelsNotExportText)
		return
	}
	if file.Version > levelsExportVersion {
		writeError(w, http.StatusBadRequest, levelsNewerFileText)
		return
	}
	for id, row := range file.People {
		if !model.IsValidId(id) || row.XP < 0 || row.XP > levelMostXP || row.Messages < 0 {
			writeError(w, http.StatusBadRequest, levelsNotExportText)
			return
		}
	}

	replace := file.Mode == "replace"
	changeOrMerge := p.mergeLevels
	if replace {
		changeOrMerge = func(change func(people map[string]levelEntry) int) (int, error) { return p.changeLevels(change) }
	}
	count, err := changeOrMerge(func(people map[string]levelEntry) int {
		if replace {
			clear(people)
		}

		changed := 0
		for id, row := range file.People {
			entry, held := people[id]
			if held && row.XP <= entry.XP {
				continue
			}
			if row.XP == 0 && row.Messages == 0 {
				continue
			}
			people[id] = levelEntry{XP: row.XP, Messages: max(row.Messages, entry.Messages)}
			changed++
		}

		return changed
	})
	if err != nil {
		p.API.LogWarn("Could not take the levels in", "error", err.Error())
		writeCodedError(w, http.StatusServiceUnavailable, levelsStoreText, accessCodeStore)

		return
	}

	writeJSON(w, http.StatusOK, p.levelsAdminNow(fmt.Sprintf("Taken in: %s changed.", peopleCount(count))))
}
