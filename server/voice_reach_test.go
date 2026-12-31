package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Voice that holds up on poor networks: a phone whose connection never comes
// up, a voice server slow to let a join in or to answer its move, a phone
// that says bye as it leaves, and voice over TCP.

// unconnectedPeer is a fake phone whose connection has not come up.
func unconnectedPeer() *fakeVoicePeer {
	peer := newFakeVoicePeer(4)
	peer.unconnected = true

	return peer
}

// joinWith is a join answered with the given peer.
func (s *talkScene) joinWith(userID string, channel uint32, peer *fakeVoicePeer) voiceJoined {
	s.t.Helper()

	answer, err := s.r.join(context.Background(), s.ask(userID, channel, false, false), s.dial, func(*voiceSession) (voicePeer, error) {
		return peer, nil
	})
	require.NoError(s.t, err)

	return answer
}

// A phone whose connection never comes up is gone 10 seconds after its join
// was answered: its session is deafened and waits for it.
func TestVoiceTalkAPhoneThatNeverConnectsIsGone(t *testing.T) {
	s := newTalkScene(t)

	peer := unconnectedPeer()
	answer := s.joinWith(talkAlice, 1, peer)

	s.clock.advance(voicePhoneConnectWait - time.Second)
	assert.False(t, peer.isClosed(), "still in time")
	user, _ := s.server.user(answer.Session)
	assert.False(t, user.selfDeaf)

	s.clock.advance(time.Second)
	require.Eventually(t, peer.isClosed, 5*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { user, _ := s.server.user(answer.Session); return user.selfDeaf }, 5*time.Second, 5*time.Millisecond, "deafened while it waits")
	assert.Equal(t, 1, s.r.count())

	// One that connects in time stays.
	bob := unconnectedPeer()
	s.joinWith(talkBob, 1, bob)
	s.clock.advance(5 * time.Second)
	bob.connect(s.r.of(talkBob))
	s.clock.advance(time.Minute)
	assert.False(t, bob.isClosed())
	assert.NotNil(t, s.r.of(talkBob))
}

// The wait for a phone that went runs on through joins that take the session
// over while none of their phones connects: a phone that cannot reach the
// voice port leaves the voice server 45 seconds after its first went.
func TestVoiceTalkAWaitRunsOnThroughJoinsThatNeverConnect(t *testing.T) {
	s := newTalkScene(t)

	first := s.join(talkAlice, 1)
	session := s.r.of(talkAlice)
	session.peerGone(first.peer)
	require.Eventually(t, func() bool { user, _ := s.server.user(first.answer.Session); return user.selfDeaf }, 5*time.Second, 5*time.Millisecond)

	// Joins again at 20 s and at 40 s, and neither phone connects.
	s.clock.advance(20 * time.Second)
	again := unconnectedPeer()
	assert.Equal(t, first.answer.Session, s.joinWith(talkAlice, 1, again).Session, "taken over")
	s.clock.advance(12 * time.Second)
	require.Eventually(t, again.isClosed, 5*time.Second, 5*time.Millisecond, "never connected")
	s.clock.advance(8 * time.Second)
	third := unconnectedPeer()
	s.joinWith(talkAlice, 1, third)

	// 45 s after the first phone went, the session ends, the phone it has
	// included, quietly.
	s.clock.advance(4*time.Second + 900*time.Millisecond)
	assert.False(t, third.isClosed())
	assert.Equal(t, 1, s.r.count())
	s.clock.advance(100 * time.Millisecond)
	assert.Zero(t, s.r.count())
	require.Eventually(t, third.isClosed, 5*time.Second, 5*time.Millisecond)
	_, told := third.ended()
	assert.False(t, told)
	require.Eventually(t, func() bool { _, there := s.server.user(first.answer.Session); return !there }, 5*time.Second, 5*time.Millisecond)
}

// A phone that connects after taking the session over ends the wait, as one
// that was connected when it joined does.
func TestVoiceTalkAPhoneThatConnectsEndsTheWait(t *testing.T) {
	s := newTalkScene(t)

	first := s.join(talkAlice, 1)
	session := s.r.of(talkAlice)
	session.peerGone(first.peer)

	s.clock.advance(30 * time.Second)
	again := unconnectedPeer()
	s.joinWith(talkAlice, 1, again)
	s.clock.advance(3 * time.Second)
	again.connect(session)

	s.clock.advance(time.Minute)
	assert.Equal(t, 1, s.r.count())
	assert.False(t, again.isClosed())
	require.Eventually(t, func() bool { user, _ := s.server.user(first.answer.Session); return !user.selfDeaf }, 5*time.Second, 5*time.Millisecond)

	// Gone again later: a wait of its own, the whole 45 seconds.
	session.peerGone(again)
	s.clock.advance(44 * time.Second)
	assert.Equal(t, 1, s.r.count())
	s.clock.advance(time.Second)
	assert.Zero(t, s.r.count())
}

// A session deafened for having no phone stays deafened on the voice server
// when a join takes it over, until that join's phone connects: then it takes
// the mute and deafen the join asked. A phone that cannot reach the voice
// port, joining again and again, does not turn it on and off.
func TestVoiceTalkATakeoverKeepsTheDeafenUntilItsPhoneConnects(t *testing.T) {
	s := newTalkScene(t)

	first := unconnectedPeer()
	answer := s.joinWith(talkAlice, 1, first)
	session := s.r.of(talkAlice)
	s.clock.advance(voicePhoneConnectWait)
	require.Eventually(t, func() bool { user, _ := s.server.user(answer.Session); return user.selfDeaf }, 5*time.Second, 5*time.Millisecond, "deafened for having no phone")

	again := unconnectedPeer()
	_, err := s.r.join(context.Background(), s.ask(talkAlice, 1, true, false), s.dial, func(*voiceSession) (voicePeer, error) {
		return again, nil
	})
	require.NoError(t, err)
	assert.Never(t, func() bool { user, _ := s.server.user(answer.Session); return !user.selfDeaf }, voiceStateGap+voiceStateResend, 20*time.Millisecond, "still deafened")

	again.connect(session)
	require.Eventually(t, func() bool {
		user, _ := s.server.user(answer.Session)
		return !user.selfDeaf && user.selfMute
	}, 5*time.Second, 5*time.Millisecond, "muted as asked, not deafened")
}

// A join that takes over a session whose phone is connected has the voice
// server asked at once for the mute and deafen it asked, before its own phone
// connects.
func TestVoiceTalkATakeoverOfAConnectedSessionIsAskedAtOnce(t *testing.T) {
	s := newTalkScene(t)
	first := s.join(talkAlice, 1)

	again := unconnectedPeer()
	_, err := s.r.join(context.Background(), s.ask(talkAlice, 1, true, false), s.dial, func(*voiceSession) (voicePeer, error) {
		return again, nil
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool { user, _ := s.server.user(first.answer.Session); return user.selfMute }, 5*time.Second, 5*time.Millisecond, "muted at once")
}

// A join that takes over a session whose last phone took it over and has not
// connected yet keeps the deafen too, until its own phone connects.
func TestVoiceTalkASecondTakeoverBeforeAnyPhoneConnectsKeepsTheDeafen(t *testing.T) {
	s := newTalkScene(t)
	first := s.join(talkAlice, 1)
	session := s.r.of(talkAlice)
	session.peerGone(first.peer)
	require.Eventually(t, func() bool { user, _ := s.server.user(first.answer.Session); return user.selfDeaf }, 5*time.Second, 5*time.Millisecond, "deafened for having no phone")

	s.clock.advance(5 * time.Second)
	second := unconnectedPeer()
	s.joinWith(talkAlice, 1, second)
	s.clock.advance(3 * time.Second)
	third := unconnectedPeer()
	s.joinWith(talkAlice, 1, third)
	assert.Never(t, func() bool { user, _ := s.server.user(first.answer.Session); return !user.selfDeaf }, voiceStateGap+voiceStateResend, 20*time.Millisecond, "still deafened")

	third.connect(session)
	require.Eventually(t, func() bool { user, _ := s.server.user(first.answer.Session); return !user.selfDeaf }, 5*time.Second, 5*time.Millisecond, "not deafened")
}

// One join's work on the voice server takes 15 seconds at most: a voice
// server that takes longer to let it in is the voice server not answering.
func TestVoiceTalkAJoinWaitsForTheVoiceServerSoLongAtMost(t *testing.T) {
	s := newTalkScene(t)
	s.r.mumbleWait = 600 * time.Millisecond
	s.server.set(func(f *relayMumble) { f.syncDelay = 3 * time.Second })

	started := time.Now()
	_, _, err := s.tryJoin(talkAlice, 1, false, false)
	assert.Less(t, time.Since(started), 2*time.Second)
	refused := refusal(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, refused.Status)
	assert.Equal(t, codeUnavailable, refused.Code)
	assert.Equal(t, "The voice server did not answer.", refused.Sentence)
	assert.Zero(t, s.r.count())
}

// A voice server whose machine takes the connection while the server itself
// stalls has the whole of the join's wait for the TLS handshake, not the
// dial's own timeout: the join connects once.
func TestVoiceTalkAStalledHandshakeHasTheJoinsWholeWait(t *testing.T) {
	dialTimeout := voiceMumbleDialTimeout
	voiceMumbleDialTimeout = 300 * time.Millisecond
	t.Cleanup(func() { voiceMumbleDialTimeout = dialTimeout })

	s := newTalkScene(t)
	s.r.mumbleWait = 3 * time.Second
	s.server.set(func(f *relayMumble) { f.handshakeDelay = 800 * time.Millisecond })

	alice := s.join(talkAlice, 1)
	assert.Equal(t, "alice (Matty)", alice.answer.Name)
	assert.Equal(t, 1, s.server.dialCount(), "one connection")
	assert.Equal(t, 1, s.r.count())
}

// The other name is not tried with less than 5 seconds of the join's wait
// left: the voice server did not answer in time, which the app tries again
// after. It is not a refusal of the first name, and not the last refusal on
// the admins' card.
func TestVoiceTalkTheOtherNameNeedsTimeLeft(t *testing.T) {
	s := newTalkScene(t)
	s.r.mumbleWait = time.Second
	s.r.fallbackLeft = 500 * time.Millisecond
	s.server.set(func(f *relayMumble) {
		f.badName = func(name string) bool { return strings.ContainsAny(name, " ()") }
		f.rejectDelay = 700 * time.Millisecond
	})

	_, _, err := s.tryJoin(talkAlice, 1, false, false)
	refused := refusal(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, refused.Status)
	assert.Equal(t, codeUnavailable, refused.Code)
	assert.Equal(t, "The voice server did not answer.", refused.Sentence)
	assert.Zero(t, refused.RetryAfter, "no retryAfterMs")
	assert.Equal(t, 1, s.server.dialCount(), "the other name was not tried")
	sentence, _ := s.r.lastRefusal()
	assert.Empty(t, sentence)

	// The last name, refused in time, is still a refusal.
	s.server.set(func(f *relayMumble) {
		f.badName = func(string) bool { return true }
		f.rejectDelay = 0
	})
	_, _, err = s.tryJoin(talkCarol, 1, false, false)
	refused = refusal(t, err)
	assert.Equal(t, http.StatusConflict, refused.Status)
	assert.Equal(t, codeVoiceRefused, refused.Code)
	assert.Equal(t, `The voice server did not accept the name "carol.matty".`, refused.Sentence)
	sentence, _ = s.r.lastRefusal()
	assert.Equal(t, refused.Sentence, sentence)

	// With the time, it is.
	s.server.set(func(f *relayMumble) { f.badName = func(name string) bool { return strings.ContainsAny(name, " ()") } })
	bob := s.join(talkBob, 1)
	assert.Equal(t, "bob.matty", bob.answer.Name)
}

// A join whose move the voice server does not answer is the voice server not
// answering, which the app tries again after: not a refusal, and not the last
// refusal on the admins' card. The new session is kept, deafened and waiting
// as for a phone that went, so that the joins that try again take it over
// without a new connection to the voice server, and are never refused for
// joining too often.
func TestVoiceTalkAJoinWhoseMoveIsUnansweredIsTriedAgain(t *testing.T) {
	s := newTalkScene(t)
	s.server.set(func(f *relayMumble) { f.silentMoves = true })

	for try := range 3 {
		if try > 0 {
			s.clock.advance(2 * time.Second)
		}
		_, _, err := s.tryJoin(talkAlice, 2, false, false)
		refused := refusal(t, err)
		assert.Equal(t, http.StatusServiceUnavailable, refused.Status, "try %d", try+1)
		assert.Equal(t, codeUnavailable, refused.Code, "try %d", try+1)
		assert.Equal(t, "The voice server did not answer.", refused.Sentence, "try %d", try+1)
		assert.Equal(t, 2*time.Second, refused.RetryAfter, "try %d", try+1)
		assert.Equal(t, 1, s.r.count(), "try %d: kept", try+1)
		assert.Equal(t, 1, s.server.dialCount(), "try %d: no new connection", try+1)

		if try == 0 {
			recorder := httptest.NewRecorder()
			refused.write(recorder)
			assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			assert.JSONEq(t, `{"error":"The voice server did not answer.","code":"unavailable","retryAfterMs":2000}`, recorder.Body.String())
		}
	}

	alice := s.server.named("alice (Matty)")
	require.NotZero(t, alice)
	require.Eventually(t, func() bool { user, _ := s.server.user(alice); return user.selfDeaf }, 5*time.Second, 5*time.Millisecond, "deafened while it waits")
	sentence, _ := s.r.lastRefusal()
	assert.Empty(t, sentence)

	// Once the voice server answers, the next join takes the session over,
	// moves it and stays.
	s.server.set(func(f *relayMumble) { f.silentMoves = false })
	s.clock.advance(2 * time.Second)
	answered := s.join(talkAlice, 2)
	assert.Equal(t, alice, answered.answer.Session)
	assert.Equal(t, uint32(2), answered.answer.Channel)
	assert.Equal(t, 1, s.server.dialCount())
	require.Eventually(t, func() bool { user, _ := s.server.user(alice); return user.channel == 2 && !user.selfDeaf }, 5*time.Second, 5*time.Millisecond)
	s.clock.advance(time.Minute)
	assert.NotNil(t, s.r.of(talkAlice), "its phone connected: the wait is over")

	// One nobody takes over ends once the wait is over.
	s.server.set(func(f *relayMumble) { f.silentMoves = true })
	_, _, err := s.tryJoin(talkCarol, 2, false, false)
	assert.Equal(t, http.StatusServiceUnavailable, refusal(t, err).Status)
	carol := s.server.named("carol (Matty)")
	require.NotZero(t, carol)
	s.clock.advance(s.r.wait - time.Second)
	assert.NotNil(t, s.r.of(talkCarol))
	s.clock.advance(time.Second)
	assert.Nil(t, s.r.of(talkCarol))
	require.Eventually(t, func() bool { _, there := s.server.user(carol); return !there }, 5*time.Second, 5*time.Millisecond)

	// A refusal of its own is still one.
	s.server.set(func(f *relayMumble) {
		f.silentMoves = false
		f.deny[2] = ""
	})
	_, _, err = s.tryJoin(talkBob, 2, false, false)
	refused := refusal(t, err)
	assert.Equal(t, http.StatusForbidden, refused.Status)
	assert.Equal(t, codeVoiceDenied, refused.Code)
	assert.Nil(t, s.r.of(talkBob), "a refused join keeps nothing")
	sentence, _ = s.r.lastRefusal()
	assert.Equal(t, "The voice server did not let you into that channel.", sentence)
}

// A join that takes over a connected session and whose move the voice server
// does not answer leaves that session as it was: its phone stays its peer, it
// is not deafened and no wait starts. Once that phone goes, the session waits
// for it and ends when the wait is over.
func TestVoiceTalkATakeoverWhoseMoveIsUnansweredKeepsALiveSession(t *testing.T) {
	s := newTalkScene(t)
	alice := s.join(talkAlice, 1)
	require.Eventually(t, func() bool { u, _ := s.server.user(alice.answer.Session); return u.channel == 1 && !u.selfDeaf }, 5*time.Second, 5*time.Millisecond)

	s.server.set(func(f *relayMumble) { f.silentMoves = true })
	_, _, err := s.tryJoin(talkAlice, 2, false, false)
	assert.Equal(t, http.StatusServiceUnavailable, refusal(t, err).Status)

	session := s.r.of(talkAlice)
	require.NotNil(t, session)
	session.lock.Lock()
	wait, peer := session.wait, session.peer
	session.lock.Unlock()
	assert.Nil(t, wait, "no wait for a live session")
	assert.Equal(t, voicePeer(alice.peer), peer, "the old phone is still its peer")
	// A state message goes at least voiceStateGap after the move before it.
	assert.Never(t, func() bool { u, _ := s.server.user(alice.answer.Session); return u.selfDeaf }, voiceStateGap+500*time.Millisecond, 20*time.Millisecond, "the live session is not deafened")

	s.server.set(func(f *relayMumble) { f.silentMoves = false })
	s.clock.advance(time.Minute)
	require.NotNil(t, s.r.of(talkAlice), "connected: stays")
	s.r.peerGone(session, alice.peer)
	s.clock.advance(s.r.wait + time.Second)
	assert.Nil(t, s.r.of(talkAlice), "ended once the wait for its phone was over")
}

// A phone's bye ends its session at once, as leaving does; a bye from a phone
// whose session another has taken over ends nothing.
func TestVoiceTalkAByeEndsTheSession(t *testing.T) {
	t.Run("the session's phone", func(t *testing.T) {
		s := newTalkScene(t)
		alice := s.join(talkAlice, 1)

		s.r.of(talkAlice).bye(alice.peer)
		require.Eventually(t, func() bool { return s.r.count() == 0 }, 5*time.Second, 5*time.Millisecond)
		require.Eventually(t, alice.peer.isClosed, 5*time.Second, 5*time.Millisecond)
		_, told := alice.peer.ended()
		assert.False(t, told, "the phone asked: nothing to tell it")
		require.Eventually(t, func() bool { _, there := s.server.user(alice.answer.Session); return !there }, 5*time.Second, 5*time.Millisecond)
	})

	t.Run("a phone replaced", func(t *testing.T) {
		s := newTalkScene(t)
		first := s.join(talkAlice, 1)
		second := s.join(talkAlice, 1)
		session := s.r.of(talkAlice)

		session.bye(first.peer)
		time.Sleep(50 * time.Millisecond)
		assert.Equal(t, 1, s.r.count())
		assert.False(t, second.peer.isClosed())
	})

	t.Run("its connection closing at the same time", func(t *testing.T) {
		s := newTalkScene(t)
		bob := s.join(talkBob, 1)
		session := s.r.of(talkBob)

		// The bye's own ending waits for Bob's turn, held here, so the
		// connection's going comes first: it ends the session itself, with
		// no wait and no deafen.
		unlock := s.r.lockUser(talkBob)
		session.bye(bob.peer)
		s.r.peerGoneLocked(session, bob.peer)
		assert.Zero(t, s.r.count(), "no wait of 45 seconds")
		unlock()
		require.Eventually(t, bob.peer.isClosed, 5*time.Second, 5*time.Millisecond)
		user, _ := s.server.user(bob.answer.Session)
		assert.False(t, user.selfDeaf)
	})

	t.Run("the phone the session waits on", func(t *testing.T) {
		s := newTalkScene(t)
		carol := s.join(talkCarol, 1)
		session := s.r.of(talkCarol)

		session.peerGone(carol.peer)
		require.Eventually(t, carol.peer.isClosed, 5*time.Second, 5*time.Millisecond)
		assert.Equal(t, 1, s.r.count())

		session.bye(carol.peer)
		require.Eventually(t, func() bool { return s.r.count() == 0 }, 5*time.Second, 5*time.Millisecond)
	})
}

// What the phone may say on its data channel: {"type":"bye"}, and nothing
// else means anything.
func TestVoicePhoneSaidBye(t *testing.T) {
	for text, bye := range map[string]bool{
		`{"type":"bye"}`:                    true,
		`{"type": "bye", "why": "leaving"}`: true,
		`{"type":"hello"}`:                  false,
		`{"type":"BYE"}`:                    false,
		`bye`:                               false,
		`{"type":"bye"` + strings.Repeat(" ", 300) + `}`: false,
	} {
		assert.Equal(t, bye, voicePhoneSaidBye(webrtc.DataChannelMessage{IsString: true, Data: []byte(text)}), text)
	}
	assert.False(t, voicePhoneSaidBye(webrtc.DataChannelMessage{Data: []byte(`{"type":"bye"}`)}), "binary")
}

// End to end: a real phone that says bye on its data channel is out of the
// voice server at once, without waiting; one that never sets the answer is
// gone once its time to connect is over.
func TestVoiceTalkAPhonesByeAndAPhoneThatNeverConnects(t *testing.T) {
	s := newVoiceScene(t)
	s.p.voiceTalk().connectWait = 500 * time.Millisecond

	dave := newTestVoicePhone(t, 4)
	answer := s.join(dave, sceneLinked, 1, false)

	// Connected: its time to connect does not take it.
	time.Sleep(time.Second)
	user, there := s.relay.user(answer.Session)
	require.True(t, there)
	assert.False(t, user.selfDeaf, "a phone that connected is not gone")

	// Something else on the channel does nothing.
	require.NoError(t, dave.channel.SendText(`{"type":"hello"}`))
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, 1, s.p.voiceTalk().count())

	require.NoError(t, dave.channel.SendText(`{"type":"bye"}`))
	require.Eventually(t, func() bool { _, there := s.relay.user(answer.Session); return !there }, 5*time.Second, 5*time.Millisecond)
	assert.Zero(t, s.p.voiceTalk().count())
	_, told := dave.ended()
	assert.False(t, told)

	// A phone that never takes the answer.
	erin := newTestVoicePhone(t, 4)
	recorder := s.call("/api/v1/voice/join", sceneLetIn, map[string]any{"channel": 1, "sdp": erin.offer()})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var joined voiceJoinResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &joined))
	require.Eventually(t, func() bool { user, _ := s.relay.user(joined.Session); return user.selfDeaf }, 5*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool { return s.p.voiceListener().peerCount() == 0 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, 1, s.p.voiceTalk().count(), "waiting for it")
}

// End to end: a real phone that takes a waiting session over and connects
// ends the wait, so that when it goes in turn the session waits for it
// afresh, and ends once that wait is over.
func TestVoiceTalkARealPhoneThatTakesOverAndConnectsEndsTheWait(t *testing.T) {
	s := newVoiceScene(t)
	talk := s.p.voiceTalk()
	talk.wait = 2 * time.Second

	first := newTestVoicePhone(t, 4)
	answer := s.join(first, sceneLinked, 1, false)
	_ = first.pc.Close()
	require.Eventually(t, func() bool { user, _ := s.relay.user(answer.Session); return user.selfDeaf }, 5*time.Second, 10*time.Millisecond, "waiting for it")

	second := newTestVoicePhone(t, 4)
	again := s.join(second, sceneLinked, 1, false)
	require.Equal(t, answer.Session, again.Session, "taken over")
	time.Sleep(talk.wait + time.Second)
	assert.Equal(t, 1, talk.count(), "its phone connected: the wait is over")

	_ = second.pc.Close()
	require.Eventually(t, func() bool { return talk.count() == 0 }, 8*time.Second, 20*time.Millisecond, "a wait of its own ends it")
	require.Eventually(t, func() bool { _, there := s.relay.user(answer.Session); return !there }, 5*time.Second, 10*time.Millisecond)
}

// At most 16 candidates in a section of UDP, and 16 of TCP, counted apart.
func TestVoiceOfferShapeCountsTCPApart(t *testing.T) {
	offer := withCandidates(newTestVoicePhone(t, 4).offer(), 16)
	tcp := func(offer string, n int) string {
		var lines []string
		for i := range n {
			lines = append(lines, "a=candidate:"+itoa(200+i)+" 1 tcp 1518280447 192.0.2."+itoa(i+1)+" 9 typ host tcptype active")
		}

		return strings.Replace(offer, "a=candidate:1 ", strings.Join(lines, "\r\n")+"\r\na=candidate:1 ", 1)
	}

	_, ok := voiceOfferShape(tcp(offer, 16))
	assert.True(t, ok, "16 of each")
	_, ok = voiceOfferShape(tcp(offer, 17))
	assert.False(t, ok, "17 of TCP")
	_, ok = voiceOfferShape(tcp(withCandidates(offer, 17), 1))
	assert.False(t, ok, "17 of UDP")
}

// answerCandidates is an answer's candidates, each once, sorted: network,
// address, port, and the TCP type of a TCP one.
func answerCandidates(t *testing.T, answer string) []string {
	t.Helper()

	var found []string
	for _, line := range strings.Split(answer, "\r\n") {
		if !strings.HasPrefix(line, "a=candidate:") {
			continue
		}
		fields := strings.Fields(line)
		require.GreaterOrEqual(t, len(fields), 8, line)
		require.Equal(t, "host", fields[7], line)
		candidate := strings.ToLower(fields[2]) + " " + fields[4] + " " + fields[5]
		if i := slices.Index(fields, "tcptype"); i > 0 && i+1 < len(fields) {
			candidate += " " + fields[i+1]
		}
		if !slices.Contains(found, candidate) {
			found = append(found, candidate)
		}
	}
	slices.Sort(found)

	return found
}

// tcpPhoneAnswer is a phone that reaches the voice port over TCP alone,
// joined and connected.
func tcpPhoneAnswer(t *testing.T, s *voiceScene, userID string) (*testVoicePhone, voiceJoinResponse) {
	t.Helper()

	phone := newTestVoicePhoneOver(t, 4, webrtc.NetworkTypeTCP4)
	answer := s.join(phone, userID, 1, false)

	return phone, answer
}

// Also take voice over TCP: the TCP port of the voice port's number, passive
// TCP candidates on it, a phone on a network that lets no UDP through talks
// over it, /access says so, and so does the card.
func TestVoiceTalkOverTCP(t *testing.T) {
	s := newVoiceScene(t)

	// Off: UDP alone, and a phone with TCP alone cannot connect.
	assert.Equal(t, voiceWord{Talk: voiceTalkOn}, s.word())
	offTCP := newTestVoicePhoneOver(t, 4, webrtc.NetworkTypeTCP4)
	off := s.call("/api/v1/voice/join", sceneLetIn, map[string]any{"channel": 1, "sdp": offTCP.offer()})
	require.Equal(t, http.StatusOK, off.Code, off.Body.String())
	assert.NotContains(t, off.Body.String(), "tcptype", "no TCP candidates while it is off")
	s.call("/api/v1/voice/leave", sceneLetIn, nil)

	s.configure(func(cfg *configuration) { cfg.VoiceTalkTCP = true })
	assert.Equal(t, voiceWord{Talk: voiceTalkOn, TCP: true}, s.word())
	access := s.serve(http.MethodGet, "/api/v1/access", sceneLetIn, "", nil)
	contractFixture(t, "access-voice-tcp.json", access.Body.Bytes())

	card := s.p.voiceAdminNow()
	assert.True(t, card.TCP)
	assert.True(t, card.TCPOpen)
	assert.Empty(t, card.TCPProblem)

	dave, answer := tcpPhoneAnswer(t, s, sceneLinked)
	assert.Equal(t, []string{"tcp 127.0.0.1 " + itoa(s.port()) + " passive", "udp 127.0.0.1 " + itoa(s.port())}, answerCandidates(t, answer.SDP), "the same port number")

	dave.speak(5, 30)
	require.Eventually(t, func() bool { return len(s.relay.heardFrom(answer.Session)) >= 4 }, 5*time.Second, 5*time.Millisecond, "heard over TCP")
	carol := s.relay.add("carol", 1)
	s.relay.speak(carol, 0, spoken(1), false)
	require.Eventually(t, func() bool { return len(dave.tracksHeard()) == 1 }, 5*time.Second, 5*time.Millisecond, "hears over TCP")

	// Off again: UDP alone, and the TCP port free.
	s.configure(func(cfg *configuration) { cfg.VoiceTalkTCP = false })
	assert.Equal(t, voiceWord{Talk: voiceTalkOn}, s.word())
	assert.False(t, s.p.voiceAdminNow().TCP)
	free, err := net.ListenTCP("tcp4", &net.TCPAddr{Port: s.port()})
	require.NoError(t, err, "the TCP port is free again")
	_ = free.Close()
}

// A phone that comes in on another of this server's addresses than the
// first one pion finds still finds its connection: 127.0.0.2 is this machine
// too, though no interface lists it.
func TestVoiceTalkOverTCPOnAnotherAddress(t *testing.T) {
	s := newVoiceScene(t)
	s.configure(func(cfg *configuration) {
		cfg.VoiceTalkTCP = true
		cfg.VoiceTalkAddress = "127.0.0.2"
	})

	dave, answer := tcpPhoneAnswer(t, s, sceneLinked)
	assert.Contains(t, answerCandidates(t, answer.SDP), "tcp 127.0.0.2 "+itoa(s.port())+" passive")
	dave.speak(5, 30)
	require.Eventually(t, func() bool { return len(s.relay.heardFrom(answer.Session)) >= 4 }, 5*time.Second, 5*time.Millisecond)
}

// tcpListenerCounted is a TCP listener on 127.0.0.1 standing for another
// service on this machine, and how many connections it has taken.
func tcpListenerCounted(t *testing.T) (int, *atomic.Int32) {
	t.Helper()

	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	taken := &atomic.Int32{}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			taken.Add(1)
			_ = conn.Close()
		}
	}()

	return listener.Addr().(*net.TCPAddr).Port, taken
}

// withPassiveTCP is an offer with a passive TCP candidate on 127.0.0.1 and
// the port given, before its first candidate.
func withPassiveTCP(t *testing.T, offer string, port int) string {
	t.Helper()

	i := strings.Index(offer, "a=candidate:")
	require.Greater(t, i, 0)

	return offer[:i] + "a=candidate:99 1 tcp 1518280447 127.0.0.1 " + itoa(port) + " typ host tcptype passive\r\n" + offer[i:]
}

// With voice over TCP on, the server never connects out to a TCP address a
// phone names: a phone's passive TCP candidates are left out of its offer,
// pion opens no TCP connection even when given one, and the answer holds
// only the server's own candidates on the admin's address.
func TestVoiceTalkOverTCPNeverDialsAPhonesCandidate(t *testing.T) {
	s := newVoiceScene(t)
	s.configure(func(cfg *configuration) { cfg.VoiceTalkTCP = true })
	port, taken := tcpListenerCounted(t)

	phone := newTestVoicePhoneOver(t, 4, webrtc.NetworkTypeUDP4)
	offer := withPassiveTCP(t, phone.offer(), port)
	recorder := s.call("/api/v1/voice/join", sceneLinked, map[string]any{"channel": 1, "sdp": offer})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var answer voiceJoinResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer))
	assert.Equal(t, []string{"tcp 127.0.0.1 " + itoa(s.port()) + " passive", "udp 127.0.0.1 " + itoa(s.port())}, answerCandidates(t, answer.SDP))

	session := s.p.voiceTalk().of(sceneLinked)
	require.NotNil(t, session)
	session.lock.Lock()
	peer, _ := session.peer.(*voicePhonePeer)
	session.lock.Unlock()
	require.NotNil(t, peer)
	assert.False(t, strings.Contains(peer.pc.RemoteDescription().SDP, "tcptype passive"), "the phone's passive candidate is left out")

	// pion as voice sets it up, given the passive candidate itself.
	listener := s.p.voiceListener()
	listener.lock.Lock()
	api, err := newVoiceAPI(listener.mux, listener.servedTCP, listener.addresses, &voicePhonePeer{})
	listener.lock.Unlock()
	require.NoError(t, err)
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pc.Close() })
	require.NoError(t, pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: withPassiveTCP(t, newTestVoicePhoneOver(t, 4, webrtc.NetworkTypeUDP4).offer(), port)}))
	direct, err := pc.CreateAnswer(nil)
	require.NoError(t, err)
	gathered := webrtc.GatheringCompletePromise(pc)
	require.NoError(t, pc.SetLocalDescription(direct))
	select {
	case <-gathered:
	case <-time.After(10 * time.Second):
		t.Fatal("gathering did not end")
	}
	assert.False(t, strings.Contains(pc.LocalDescription().SDP, "tcptype active"), "no TCP connection of its own")

	assert.Never(t, func() bool { return taken.Load() > 0 }, 2*time.Second, 50*time.Millisecond, "no connection to the port the phone named")
}

// pion's parser drops one character from the end of a line for each
// carriage return in it, so a passive TCP candidate can hide behind a
// carriage return inside its line. Leaving out lines misses it; the offer is
// then refused, whether the line is in a media section or before them, and
// the server connects to nothing.
func TestVoiceTalkOverTCPRefusesAPassiveCandidateItCannotLeaveOut(t *testing.T) {
	s := newVoiceScene(t)
	s.configure(func(cfg *configuration) { cfg.VoiceTalkTCP = true })
	port, taken := tcpListenerCounted(t)
	hidden := "a=candidate:99 1 tcp 1518280447 127.0.0.1 " + itoa(port) + " typ host raddr 0.0.0.0\r rport 0 tcptype passiveX\r\n"

	offer := newTestVoicePhoneOver(t, 4, webrtc.NetworkTypeUDP4).offer()
	media := strings.Index(offer, "a=candidate:")
	session := strings.Index(offer, "m=")
	require.Greater(t, media, session)
	require.Greater(t, session, 0)
	for name, at := range map[string]int{"in a media section": media, "before the media sections": session} {
		withHidden := offer[:at] + hidden + offer[at:]
		require.Equal(t, withHidden, voiceWithoutPassiveTCP(withHidden), "%s: the lines left out miss it", name)
		require.True(t, voiceOfferHasPassiveTCP(withHidden), "%s: pion's parser finds it", name)

		refused := s.call("/api/v1/voice/join", sceneLinked, map[string]any{"channel": 1, "sdp": withHidden})
		require.Equal(t, http.StatusBadRequest, refused.Code, name)
		assert.Equal(t, errorResponse{Error: voiceBadOfferText, Code: codeBadRequest}, codedError(t, refused), name)
		assert.Zero(t, s.p.voiceTalk().count(), "%s: a refused join leaves nothing behind", name)
	}

	assert.Never(t, func() bool { return taken.Load() > 0 }, 2*time.Second, 50*time.Millisecond, "no connection to the port the phone named")
}

// A TCP port that will not open leaves UDP as it is: talk stays on, /access
// says nothing of TCP, and the card says why.
func TestVoiceTalkOverTCPWithThePortTaken(t *testing.T) {
	s := newVoiceScene(t)

	taken, err := net.ListenTCP("tcp4", &net.TCPAddr{Port: s.talkPort})
	if err != nil {
		t.Skip("the TCP port of the voice port's number is in use here")
	}
	defer func() { _ = taken.Close() }()

	s.configure(func(cfg *configuration) { cfg.VoiceTalkTCP = true })
	assert.Equal(t, voiceWord{Talk: voiceTalkOn}, s.word())

	card := s.p.voiceAdminNow()
	assert.True(t, card.Open)
	assert.True(t, card.TCP)
	assert.False(t, card.TCPOpen)
	assert.True(t, strings.HasPrefix(card.TCPProblem, "The voice port "+itoa(s.talkPort)+" (TCP) could not be opened: "), card.TCPProblem)

	phone := newTestVoicePhone(t, 4)
	s.join(phone, sceneLinked, 1, false)
}

// The wait before the next pass: a TCP port wanted and not open is tried
// again as soon as a listener that is down is, after 30 seconds and then
// twice as long each time, while UDP stays up; all up waits for the next
// look-up and starts the retries over.
func TestVoiceTalkWaitTriesATCPPortAgainSooner(t *testing.T) {
	for _, c := range []struct {
		name                 string
		up, tcpWanted, tcpUp bool
		retry, wait, next    time.Duration
	}{
		{"all up", true, false, false, time.Minute, voiceTalkResolveEvery, 0},
		{"all up with TCP", true, true, true, time.Minute, voiceTalkResolveEvery, 0},
		{"TCP not open", true, true, false, 0, 30 * time.Second, 30 * time.Second},
		{"TCP still not open", true, true, false, 30 * time.Second, time.Minute, time.Minute},
		{"down", false, false, false, 0, 30 * time.Second, 30 * time.Second},
		{"down with TCP", false, true, true, 2 * time.Minute, 4 * time.Minute, 4 * time.Minute},
		{"down long", false, true, false, 8 * time.Minute, voiceTalkResolveEvery, voiceTalkResolveEvery},
	} {
		wait, next := voiceTalkPassWait(c.up, c.tcpWanted, c.tcpUp, c.retry)
		assert.Equal(t, c.wait, wait, c.name)
		assert.Equal(t, c.next, next, c.name)
	}
}

// The phone's bye as the contract spells it, and as this server reads it.
func TestVoicePhoneByeContract(t *testing.T) {
	encoded, err := json.Marshal(struct {
		Type string `json:"type"`
	}{Type: voicePhoneBye})
	require.NoError(t, err)
	assert.True(t, voicePhoneSaidBye(webrtc.DataChannelMessage{IsString: true, Data: encoded}))
	contractFixture(t, "voice-phone-bye.json", encoded)
}
