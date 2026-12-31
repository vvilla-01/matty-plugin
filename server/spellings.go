package main

import (
	"errors"
	"strings"
)

// What an earlier version kept of a stream under another spelling of its name.
//
// Every stream key is kept under one spelling (normalizeKey), and versions up
// to 4.11.0 had another for a few names. What they kept is moved, when the
// plugin starts, to where it is looked for now: for somebody linked, their
// link, their hours, their clips and what they chose for them; for a 24/7
// channel, its pictures and the hours it was watched. A person's own entry says
// how their stream is really spelled, and the admin's setting how a channel is,
// and nothing is moved that they do not say is theirs.

// oldSpelling is how those versions spelled a stream key, given as normalizeKey
// has it.
func oldSpelling(key string) string {
	return strings.ToLower(key)
}

// carryOldSpellings moves all of it, at activation, before the backup is
// taken. What could not be moved is tried again at the next activation.
func (p *Plugin) carryOldSpellings() {
	for _, entry := range p.kvKeysWithPrefix(kvLinkByUserPrefix) {
		userID := strings.TrimPrefix(entry, kvLinkByUserPrefix)
		if err := p.carryOldLink(userID); err != nil {
			p.API.LogWarn("Could not move all that an earlier version kept of somebody's stream; trying again at the next activation",
				"user_id", userID, "error", err.Error())
		}
	}

	if err := p.carryOldChannels(); err != nil {
		p.API.LogWarn("Could not move all that an earlier version kept of a 24/7 channel; trying again at the next activation", "error", err.Error())
	}
}

// carryOldLink moves what was kept of one person's stream. The link comes
// first, since access hangs on it, and the entry under the old spelling goes
// last: while it names them there may be something left to move, and once it
// does not, whatever is kept under that spelling is another stream's.
func (p *Plugin) carryOldLink(userID string) error {
	p.linkWriteLock.Lock()
	defer p.linkWriteLock.Unlock()
	defer p.nobodys.forget()

	own, err := p.linkedKey(userID)
	if err != nil {
		return err
	}
	key := normalizeKey(own)
	before := oldSpelling(key)
	if key == before {
		return nil
	}

	owner, err := p.linkedUser(before)
	if err != nil || owner != userID {
		return err
	}
	owner, err = p.linkedUser(key)
	if err != nil || (owner != "" && owner != userID) {
		return err
	}

	if appErr := p.API.KVSet(kvLinkByKeyPrefix+key, []byte(userID)); appErr != nil {
		return appErr
	}
	if err := errors.Join(p.carryOldHours(before, key), p.carryOldClips(userID, before, key)); err != nil {
		return err
	}
	if appErr := p.API.KVDelete(kvLinkByKeyPrefix + before); appErr != nil {
		return appErr
	}

	return nil
}

// carryOldHours moves a stream's row in every airtime table and in the backup.
func (p *Plugin) carryOldHours(before, key string) error {
	if halted, why := p.statsHalt(); halted {
		return errors.New(why)
	}

	p.statsWriteLock.Lock()
	defer p.statsWriteLock.Unlock()
	defer p.forgetMonthPodiums()

	for _, name := range append(p.kvKeysWithPrefix(kvStatsMonthPrefix), kvStatsTotals) {
		table, err := p.loadStats(name)
		if err != nil {
			return err
		}
		if !moveRow(table, before, key) {
			continue
		}
		if err := p.saveStats(name, table); err != nil {
			return err
		}
	}
	if backup := p.loadBackup(); backup != nil && moveRow(backup.Entries, before, key) {
		return p.saveBackup(backup)
	}

	return nil
}

// moveRow gives a row another key, with whatever that key has added to it, and
// reports whether there was one.
func moveRow(table statTable, before, key string) bool {
	row, kept := table[before]
	if !kept {
		return false
	}
	credit(table, key, row.Title, row.Seconds)
	delete(table, before)

	return true
}

// carryOldClips gives the clips of somebody's stream its tag as it is now, and
// carries their two switches over. A switch somebody else set was for another
// stream as well, and stays on for both.
func (p *Plugin) carryOldClips(userID, before, key string) error {
	from, to := p.streamTag(before), p.streamTag(key)
	if from == "" || to == "" {
		return errors.New("there is no secret to name a stream with")
	}

	_, err := p.clipsCAS(p.clips().now(), func(doc *clipsDoc, _ *clipsWrite) (bool, error) {
		changed := false
		for i := range doc.Clips {
			if doc.Clips[i].StreamTag == from {
				doc.Clips[i].StreamTag = to
				changed = true
			}
		}
		for _, switches := range []map[string]clipMark{doc.OptOut, doc.NoDownloads} {
			mark, set := switches[from]
			if !set {
				continue
			}
			switches[to] = mark
			if mark.By == userID {
				delete(switches, from)
			}
			changed = true
		}

		return changed, nil
	})

	return err
}

// carryOldChannels moves the pictures of every 24/7 channel, and the hours it
// was watched. Where the setting has a channel of the old spelling too, what is
// kept is that one's.
func (p *Plugin) carryOldChannels() error {
	alwaysOn := p.getConfiguration().alwaysOnSet()
	keys := map[string]string{}
	for key := range alwaysOn {
		if before := oldSpelling(key); before != key && !alwaysOn[before] {
			keys[before] = key
		}
	}
	if len(keys) == 0 {
		return nil
	}

	for before, key := range keys {
		for _, kind := range []string{channelPictureKind, channelThumbKind} {
			if err := p.moveEntry(channelImageKey(kind, before), channelImageKey(kind, key)); err != nil {
				return err
			}
		}
	}

	p.statsWriteLock.Lock()
	defer p.statsWriteLock.Unlock()

	table, err := p.loadLedger(kvChanwatchTotals)
	if err != nil {
		return err
	}
	moved := false
	for row := range table {
		if before, viewer, ok := splitChanwatchKey(row); ok && keys[before] != "" {
			moved = moveRow(table, row, chanwatchKey(keys[before], viewer)) || moved
		}
	}
	if !moved {
		return nil
	}

	return p.saveStats(kvChanwatchTotals, table)
}

// moveEntry gives an entry of the store another key, unless that has one.
func (p *Plugin) moveEntry(before, key string) error {
	kept, appErr := p.API.KVGet(before)
	if appErr != nil {
		return appErr
	}
	if len(kept) == 0 {
		return nil
	}

	taken, appErr := p.API.KVGet(key)
	if appErr != nil {
		return appErr
	}
	if len(taken) > 0 {
		return nil
	}

	if appErr := p.API.KVSet(key, kept); appErr != nil {
		return appErr
	}
	if appErr := p.API.KVDelete(before); appErr != nil {
		return appErr
	}

	return nil
}
