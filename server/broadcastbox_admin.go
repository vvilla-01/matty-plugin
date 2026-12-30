package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Broadcast Box's admin API, which the plugin asks only while an admin has
// entered its admin token, and only to list the reserved streams, to reserve
// one and to replace a token (publishkeys.go). It never removes one.
//
// Its list holds everybody's bearer token, so nothing of an answer is ever
// logged. A file Broadcast Box could not read is listed with no token and its
// file's name for a stream key, and that name ends in the token: such an entry
// is dropped as it is read.

const (
	adminProfilesPath = "/api/admin/profiles"

	// Far above any list there is: an entry is a few hundred bytes.
	maxAdminProfilesBytes = 8 << 20

	// A token nobody has, to have Broadcast Box make its folder of profiles.
	noPublishToken = "00000000-0000-4000-8000-000000000000"
)

var (
	errAdminToken     = errors.New("Broadcast Box refused the admin token")
	errAdminClosed    = errors.New("Broadcast Box's admin address is closed at this URL")
	errProfilesUnread = errors.New("Broadcast Box could not list its stream profiles")
	errProfileTwice   = errors.New("Broadcast Box has more than one stream profile that answers to this name")
)

// bbAdminProfile is a reserved stream as the admin API lists it.
type bbAdminProfile struct {
	StreamKey string `json:"streamKey"`
	Token     string `json:"token"`
	IsPublic  bool   `json:"isPublic"`
	MOTD      string `json:"motd"`
}

// askAdmin asks the admin API and is the answer's body, with an error for
// anything but a 200.
//
// The token goes in base64, like every bearer: one that happened to read as
// base64 would arrive as something else.
func (p *Plugin) askAdmin(ctx context.Context, cfg *configuration, method, path string, body any) ([]byte, error) {
	var sent io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		sent = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, cfg.BroadcastBoxURL+path, sent)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+publishToken(cfg.BroadcastBoxAdminToken))
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach Broadcast Box: %w", err)
	}
	defer resp.Body.Close()

	// Anybody with a bearer token can save a title of any length straight on
	// Broadcast Box. A long one is left out as it goes by, or one person's could
	// keep everybody's tokens from being replaced.
	read, err := readStatus(resp.Body, maxAdminProfilesBytes, maxStatusRead)
	switch {
	case errors.Is(err, errStatusTooLong):
		return nil, errProfilesUnread
	case err != nil:
		return nil, fmt.Errorf("could not read Broadcast Box's answer: %w", err)
	}

	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusUnauthorized && resp.Header.Get("WWW-Authenticate") == "":
		return nil, errAdminToken
	case resp.StatusCode == http.StatusBadRequest:
		// Its own word for a name it won't take or can't find. Not logged, as
		// it names the stream.
		return nil, errors.New("Broadcast Box refused to do that (HTTP 400)")
	case resp.StatusCode < http.StatusInternalServerError:
		// A proxy's: a redirect to a page, its own sign-in, a 403 or a 404.
		return nil, fmt.Errorf("%w (HTTP %d)", errAdminClosed, resp.StatusCode)
	default:
		return nil, fmt.Errorf("Broadcast Box answered with HTTP %d", resp.StatusCode)
	}

	return read, nil
}

// listProfiles is every reserved stream Broadcast Box has. An answer that is no
// list is an error, never an empty one: a name must not count as free, nor a
// profile as gone, because it could not be seen.
func (p *Plugin) listProfiles(ctx context.Context, cfg *configuration) ([]bbAdminProfile, error) {
	body, err := p.askAdmin(ctx, cfg, http.MethodGet, adminProfilesPath, nil)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		// What it answers when it can't read its folder of profiles, which a new
		// Broadcast Box doesn't have yet. Asked whose a token is, it makes one.
		if _, err := p.fetchProfileByToken(ctx, cfg, noPublishToken); err != nil {
			return nil, err
		}
		if body, err = p.askAdmin(ctx, cfg, http.MethodGet, adminProfilesPath, nil); err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(body)) == 0 {
			return nil, errProfilesUnread
		}
	}

	var listed []bbAdminProfile
	if err := json.Unmarshal(body, &listed); err != nil {
		// A page, not a list: the site's own, for an address it doesn't know.
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("<")) {
			return nil, errAdminClosed
		}

		return nil, errProfilesUnread
	}
	kept := listed[:0]
	for _, profile := range listed {
		if profile.Token != "" {
			kept = append(kept, profile)
		}
	}

	return kept, nil
}

// addProfile reserves a stream. The answer doesn't hold its token, which only
// the list does.
func (p *Plugin) addProfile(ctx context.Context, cfg *configuration, key string) error {
	_, err := p.askAdmin(ctx, cfg, http.MethodPost, adminProfilesPath+"/add-profile", map[string]string{"streamKey": key})

	return err
}

// resetToken replaces a reserved stream's token, which the answer doesn't hold
// either. A stream that is running goes on.
func (p *Plugin) resetToken(ctx context.Context, cfg *configuration, key string) error {
	_, err := p.askAdmin(ctx, cfg, http.MethodPost, adminProfilesPath+"/reset-token", map[string]string{"streamKey": key})

	return err
}

// likeProfile is whether Broadcast Box could take one name for the other: it
// compares them in any case, and 2.0.2 compares a name only up to the first
// underscore of what it has.
func likeProfile(streamKey, name string) bool {
	upTo, _, _ := strings.Cut(streamKey, "_")

	return strings.EqualFold(streamKey, name) || strings.EqualFold(upTo, name)
}

func anyProfileLike(listed []bbAdminProfile, name string) bool {
	for _, profile := range listed {
		if likeProfile(profile.StreamKey, name) {
			return true
		}
	}

	return false
}

// profileNamed is the one profile with exactly this name, or nil when there is
// none. With another beside it that Broadcast Box could take for it, it is an
// error, since which one would be changed there is not known.
func profileNamed(listed []bbAdminProfile, name string) (*bbAdminProfile, error) {
	var found *bbAdminProfile
	for i := range listed {
		if !likeProfile(listed[i].StreamKey, name) {
			continue
		}
		if found != nil {
			return nil, errProfileTwice
		}
		found = &listed[i]
	}
	if found != nil && found.StreamKey != name {
		return nil, errProfileTwice
	}

	return found, nil
}

// profileThere is profileNamed for a profile that has to be there.
func profileThere(listed []bbAdminProfile, name string) (*bbAdminProfile, error) {
	profile, err := profileNamed(listed, name)
	if err == nil && profile == nil {
		err = errPublishKeyGone
	}

	return profile, err
}
