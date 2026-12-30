package main

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// Sharing a finished clip in the main chat. While ShareNewClips is on, a clip
// is posted there by itself the moment it is published, whichever client
// published it: they all go through handleDraftPublish. A draft is its
// maker's alone, and is never posted.
//
// It is the share its clipper could make by hand (clips_share.go), and nothing
// more: posted as them, only where they may post themselves, as the same card,
// which counts as one of the clip's ten posts and is told when the clip goes.
// It spends none of their shares, which are metered against people pressing
// Share again and again; publishing has a meter of its own.

// clipSharedTo is where a clip was posted as it was published: the names of a
// channel its clipper is in and, for somebody in several teams, of its team,
// since each of them has a Town Square.
type clipSharedTo struct {
	clipShareResponse
	ChannelName string `json:"channelName"`
	TeamName    string `json:"teamName,omitempty"`
}

// clipMainShare is what became of sharing a new clip in the main chat, for its
// clipper: where its post is, or that there is none though there was to be
// one, or neither while new clips are not shared.
type clipMainShare struct {
	SharedTo  *clipSharedTo `json:"sharedTo,omitempty"`
	NotShared bool          `json:"notShared,omitempty"`
}

// publishedClipView is the answer to a publish: the clip, and what became of
// sharing it.
type publishedClipView struct {
	clipView
	clipMainShare
}

// noteShare keeps what became of sharing a published draft's clip for as long
// as the draft's tombstone is there, for a client that missed the answer to
// its publish.
func (ds *clipDrafts) noteShare(id string, share clipMainShare) {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	if draft := ds.byID[id]; draft != nil && draft.state == draftPublished {
		draft.share = share
	}
}

// sharePublishedClip posts a clip that has just been published in the main
// chat, or answers nil. Whatever stops it, the clip is published and stays so:
// it is logged, and its clipper still has Share.
func (p *Plugin) sharePublishedClip(ctx context.Context, entry *clipEntry, cfg *configuration, now time.Time) *clipSharedTo {
	if !cfg.ShareNewClips {
		return nil
	}

	channel, teamName := p.mainChatOf(entry.ClipperID, cfg)
	if channel == nil {
		return nil
	}

	key := shareKey{userID: entry.ClipperID, clipID: entry.ID, channelID: channel.Id}
	postID, err := p.shareInMainChat(ctx, key, clipCardOf(entry, p.clipNamesNow(now)), now)
	if err != nil {
		p.API.LogInfo("A new clip was not shared in the main chat", "user_id", key.userID, "clip_id", key.clipID, "channel_id", key.channelID, "reason", err.Error())
		return nil
	}

	return &clipSharedTo{
		clipShareResponse: clipShareResponse{PostID: postID, ChannelID: channel.Id},
		ChannelName:       channel.DisplayName,
		TeamName:          teamName,
	}
}

// shareInMainChat makes the share, with the checks handleClipShare makes of
// the person and the channel. It takes the same claim, so a press of Share for
// the same channel in the next minute is answered with this post rather than
// making a second.
func (p *Plugin) shareInMainChat(ctx context.Context, key shareKey, card clipCardView, now time.Time) (string, error) {
	if err := p.mayShareAs(key.userID, now); err != nil {
		return "", err
	}

	mmConfig := p.API.GetConfig()
	if err := p.mayPostShareIn(key.userID, key.channelID, mmConfig); err != nil {
		return "", err
	}

	shares := &p.clips().shares
	earlier, mine, err := shares.claim(ctx, key, now)
	if err != nil {
		return "", err
	}
	if mine == nil {
		return earlier, nil
	}

	postID := ""
	defer func() {
		shares.release(key, mine, postID, now)
	}()

	postID, err = p.makeShare(key, card, nil, mmConfig, now)

	return postID, err
}

// mainChatOf is the channel somebody's new clips are shared in: the one the
// admin named, or else the channel every team starts with and everybody in it
// is in, Town Square, whatever it is called now. Somebody in several teams
// has it in the oldest of them, so that it is always the same one, and is
// told the team's name too.
//
// nil when there is none, which is logged. A named channel that cannot be
// found is never swapped for Town Square: the admin may have named a private
// one, and a clip must not go to more people than they chose.
func (p *Plugin) mainChatOf(userID string, cfg *configuration) (*model.Channel, string) {
	teams, appErr := p.API.GetTeamsForUser(userID)
	if appErr != nil {
		p.API.LogWarn("Could not read somebody's teams to share their new clip", "user_id", userID, "error", appErr.Error())
		return nil, ""
	}

	live := make([]*model.Team, 0, len(teams))
	for _, team := range teams {
		if team != nil && team.DeleteAt == 0 {
			live = append(live, team)
		}
	}

	channel, team := p.mainChatAmong(userID, strings.TrimSpace(cfg.ClipShareChannel), live)
	if channel == nil || len(live) < 2 {
		return channel, ""
	}

	return channel, team.DisplayName
}

// mainChatAmong finds that channel and its team among the teams somebody is
// in: named as team/channel, or "" for the oldest team's own.
func (p *Plugin) mainChatAmong(userID, named string, teams []*model.Team) (*model.Channel, *model.Team) {
	if named != "" {
		teamName, name, _ := strings.Cut(named, "/")

		channel, appErr := p.API.GetChannelByNameForTeamName(strings.TrimSpace(teamName), strings.TrimSpace(name), false)
		if appErr != nil || channel == nil {
			p.API.LogWarn("Could not find the channel new clips are shared in, which is set as team/channel", "value", named)
			return nil, nil
		}

		// Mattermost finds the channels of an archived team too, where
		// nobody could open the post.
		for _, team := range teams {
			if team.Id == channel.TeamId {
				return channel, team
			}
		}
		p.API.LogInfo("A new clip was not shared, as its clipper is not in the team of the channel for new clips, or that team is archived", "user_id", userID, "value", named)

		return nil, nil
	}

	oldest := oldestTeam(teams)
	if oldest == nil {
		p.API.LogInfo("A new clip was not shared, as its clipper is in no team", "user_id", userID)
		return nil, nil
	}

	channel, appErr := p.API.GetChannelByName(oldest.Id, model.DefaultChannelName, false)
	if appErr != nil || channel == nil {
		p.API.LogWarn("Could not find a team's main channel to share a new clip in", "user_id", userID, "team_id", oldest.Id)
		return nil, nil
	}

	return channel, oldest
}

// oldestTeam is the team of them that was made first and is not archived, or
// nil.
func oldestTeam(teams []*model.Team) *model.Team {
	var oldest *model.Team
	for _, team := range teams {
		if team == nil || team.DeleteAt != 0 {
			continue
		}
		if oldest == nil || cmp.Or(cmp.Compare(team.CreateAt, oldest.CreateAt), cmp.Compare(team.Id, oldest.Id)) < 0 {
			oldest = team
		}
	}

	return oldest
}
