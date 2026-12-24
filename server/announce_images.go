package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// Pictures uploaded for announcements' cards (announce_api.go), and the
// daily sweep that removes the ones nothing uses. A picture stays while any
// announcement uses it, in a picture field of its card or by address in its
// Markdown, or any copy that shows it still stands in its channel: one of
// the last 50 copies an announcement's history keeps, or one of a deleted
// announcement's, kept in announce_kept_posts. A copy that was deleted does
// not count. A picture is never removed in its first 24 hours, so one
// uploaded in an editor and not saved yet stays; one that no announcement
// ever used goes at the first sweep after that.

const (
	// announceImageGrace is how long a picture is kept whatever uses it.
	announceImageGrace = 24 * time.Hour

	// announceSweepKept is how long the claim on a day's sweep is kept.
	announceSweepKept = 2 * 24 * time.Hour
)

// announceImage is a picture uploaded for a card, and when.
type announceImage struct {
	ContentType string `json:"contentType"`
	Data        []byte `json:"data"`
	At          int64  `json:"at,omitempty"`
}

// announceSweepDue is whether this node sweeps the pictures now: once a day
// (in UTC), on the node that claims the day first.
func (p *Plugin) announceSweepDue(now time.Time) bool {
	day := now.UTC().Format("2006-01-02")

	r := p.announcer()
	r.mu.Lock()
	if r.swept == day {
		r.mu.Unlock()
		return false
	}
	r.swept = day
	r.mu.Unlock()

	written, appErr := p.API.KVSetWithOptions(kvAnnounceSweepPrefix+day, []byte("1"), model.PluginKVSetOptions{
		Atomic:          true,
		OldValue:        nil,
		ExpireInSeconds: int64(announceSweepKept / time.Second),
	})

	return appErr == nil && written
}

// announceKeptPosts is the copies of deleted announcements noted when each
// was deleted.
func (p *Plugin) announceKeptPosts() ([]string, error) {
	raw, appErr := p.API.KVGet(kvAnnounceKeptPosts)
	if appErr != nil {
		return nil, errAnnounceStore
	}

	var kept []string
	if len(raw) > 0 && json.Unmarshal(raw, &kept) != nil {
		return nil, errAnnounceStore
	}

	return kept, nil
}

// standingPictures is the pictures uploaded here that a copy shows, and
// whether it still stands. ok is false when Mattermost did not answer, so
// nothing can be known.
func (p *Plugin) standingPictures(postID string) (pictures []string, stands, ok bool) {
	post, appErr := p.API.GetPost(postID)
	if appErr != nil {
		return nil, false, appErr.StatusCode == http.StatusNotFound
	}
	if post == nil || post.DeleteAt != 0 {
		return nil, false, true
	}

	pictures = announceImageIDsInText(post.Message)
	for _, card := range post.Attachments() {
		if card == nil {
			continue
		}
		pictures = append(pictures, announceImageIDsIn(card.AuthorIcon, card.ImageURL, card.ThumbURL, card.FooterIcon)...)
		pictures = append(pictures, announceImageIDsInText(card.Pretext, card.Text)...)
		for _, field := range card.Fields {
			if field != nil {
				pictures = append(pictures, announceImageIDsInText(fmt.Sprint(field.Value))...)
			}
		}
	}

	return pictures, true, true
}

// sweepAnnounceImages removes the pictures nothing uses. Anything the store
// or Mattermost does not answer stops it with nothing removed.
func (p *Plugin) sweepAnnounceImages(now time.Time) {
	unused := map[string]bool{}
	for _, key := range p.kvKeysWithPrefix(kvAnnounceImagePrefix) {
		unused[strings.TrimPrefix(key, kvAnnounceImagePrefix)] = true
	}

	ids, err := p.announceIDs()
	if err != nil {
		return
	}
	var posts []string
	for _, id := range ids {
		a, err := p.loadAnnouncement(id)
		if err != nil {
			return
		}
		if a == nil {
			continue
		}
		for _, picture := range announceImageIDs(a) {
			delete(unused, picture)
		}

		copies, err := p.announceHistory(id)
		if err != nil {
			return
		}
		for _, c := range copies {
			if c.State == copyPosted && c.Post != "" {
				posts = append(posts, c.Post)
			}
		}
	}

	kept, err := p.announceKeptPosts()
	if err != nil {
		return
	}

	// The deleted announcements' copies are looked at every time, so the
	// ones gone, or showing no picture from here, are dropped from the list.
	dropped := map[string]bool{}
	for _, postID := range kept {
		pictures, stands, ok := p.standingPictures(postID)
		if !ok {
			return
		}
		if !stands || len(pictures) == 0 {
			dropped[postID] = true
		}
		for _, picture := range pictures {
			delete(unused, picture)
		}
	}
	for _, postID := range posts {
		if len(unused) == 0 {
			break
		}
		pictures, _, ok := p.standingPictures(postID)
		if !ok {
			return
		}
		for _, picture := range pictures {
			delete(unused, picture)
		}
	}

	if len(dropped) > 0 {
		if err := p.announceKVChange(kvAnnounceKeptPosts, func(old []byte) ([]byte, error) {
			var kept []string
			if len(old) > 0 && json.Unmarshal(old, &kept) != nil {
				return nil, errAnnounceStore
			}
			left := make([]string, 0, len(kept))
			for _, postID := range kept {
				if !dropped[postID] {
					left = append(left, postID)
				}
			}
			if len(left) == 0 {
				return nil, nil
			}

			return json.Marshal(left)
		}); err != nil {
			p.API.LogWarn("Could not note which announcement copies still stand", "error", err.Error())
		}
	}

	removed := 0
	for picture := range unused {
		raw, appErr := p.API.KVGet(kvAnnounceImagePrefix + picture)
		if appErr != nil {
			continue
		}
		var stored announceImage
		if len(raw) > 0 && json.Unmarshal(raw, &stored) == nil && stored.At > 0 && now.Sub(time.UnixMilli(stored.At)) < announceImageGrace {
			continue
		}
		if appErr := p.API.KVDelete(kvAnnounceImagePrefix + picture); appErr == nil {
			removed++
		}
	}
	if removed > 0 {
		p.publicPicturesChanged("", "")
		p.API.LogInfo("Removed announcement pictures nothing uses", "pictures", removed)
	}
}
