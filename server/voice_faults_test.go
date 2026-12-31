package main

import (
	"bytes"
	"runtime/debug"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"layeh.com/gumble/gumble"
	"layeh.com/gumble/gumble/MumbleProto"
	"layeh.com/gumble/gumble/varint"
)

// What the voice server may send, however wrong, and what it costs: that
// message, or at worst that connection, and never the plugin. These run the
// plugin's own connection code against the fake Mumble server, and the ones
// that hold gumble itself are in third_party/gumble.

// faultScene is the roster's connection, up, to a fake Mumble server with
// Dave in Lounge.
func faultScene(t *testing.T, setup func(f *fakeMumble)) (*soundScene, *fakeMumble) {
	t.Helper()

	server := newFakeMumble(t, &MumbleProto.UserState{Session: u32(2), Name: str("dave"), ChannelId: u32(7)})
	if setup != nil {
		server.set(setup)
	}

	s := newSoundScene(t)
	s.p.setVoiceClient(nil)
	s.api.On("PublishWebSocketEvent", wsEventSound, mock.Anything, mock.Anything).Return()

	cfg := s.p.getConfiguration().Clone()
	cfg.MumbleServer = server.listener.Addr().String()
	s.p.setConfiguration(cfg)

	s.p.restartVoice()
	t.Cleanup(s.p.stopVoice)

	return s, server
}

// connectedClient waits for the roster's connection and gives its client.
func connectedClient(t *testing.T, p *Plugin) *gumble.Client {
	t.Helper()

	var client *gumble.Client
	require.Eventually(t, func() bool {
		client, _ = p.currentVoiceClient()
		return client != nil && p.getVoice().connected
	}, 10*time.Second, 10*time.Millisecond, "connected")

	return client
}

// requireNotLocked is whether the client's state can still be read: nobody
// waits in Do for ever.
func requireNotLocked(t *testing.T, client *gumble.Client) {
	t.Helper()

	done := make(chan struct{})
	go func() {
		defer close(done)
		client.Do(func() {})
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the client's state is locked and nobody lets go of it")
	}
}

// Messages out of turn, about nobody or half filled in. The connection takes
// each, and hears what comes after it.
func TestAMessageOutOfTurnFromTheVoiceServerCostsThatMessageAlone(t *testing.T) {
	add := MumbleProto.ContextActionModify_Add

	for name, messages := range map[string][]protoMessage{
		"let in a second time": {&MumbleProto.ServerSync{Session: u32(1)}},
		"let in, then refused": {&MumbleProto.Reject{Reason: str("no")}},
		"a menu entry":         {&MumbleProto.ContextActionModify{Action: str("x"), Text: str("Do x"), Context: u32(1), Operation: &add}},
		"half of the statistics": {
			&MumbleProto.UserStats{Session: u32(2), FromServer: &MumbleProto.UserStats_Stats{Good: u32(1)}},
			&MumbleProto.UserStats{Session: u32(2), FromClient: &MumbleProto.UserStats_Stats{Good: u32(1), Late: u32(1), Lost: u32(1), Resync: u32(1)}, FromServer: &MumbleProto.UserStats_Stats{}},
		},
		"somebody in no known channel": {&MumbleProto.UserState{Session: u32(2), ChannelId: u32(99)}},
		"somebody new in no known channel": {
			&MumbleProto.ChannelRemove{ChannelId: u32(0)},
			&MumbleProto.UserState{Session: u32(40), Name: str("nobody")},
			&MumbleProto.UserState{Session: u32(40), ChannelId: u32(7)},
			&MumbleProto.ChannelState{ChannelId: u32(0), Name: str("Root")},
			&MumbleProto.ChannelState{ChannelId: u32(7), Parent: u32(0)},
		},
		"done by nobody":                    {&MumbleProto.UserState{Session: u32(2), Actor: u32(99)}, &MumbleProto.UserRemove{Session: u32(2), Actor: u32(99)}},
		"nobody and no channel gone":        {&MumbleProto.UserRemove{Session: u32(99)}, &MumbleProto.ChannelRemove{ChannelId: u32(99)}},
		"a channel under itself and linked": {&MumbleProto.ChannelState{ChannelId: u32(7), Parent: u32(7), Links: []uint32{7, 8}, LinksAdd: []uint32{7}, LinksRemove: []uint32{7}}, &MumbleProto.ChannelState{ChannelId: u32(7), Parent: u32(0)}},
		"lists nobody asked for":            {&MumbleProto.BanList{Bans: []*MumbleProto.BanList_BanEntry{{Address: []byte{1}, Mask: u32(500)}}}, &MumbleProto.UserList{Users: []*MumbleProto.UserList_User{{UserId: u32(1), LastSeen: str("2020-01-02T03:04:05+01:00")}}}, &MumbleProto.ACL{ChannelId: u32(0)}, &MumbleProto.QueryUsers{Ids: []uint32{1}}},
		"permissions forgotten":             {&MumbleProto.PermissionQuery{ChannelId: u32(8), Permissions: u32(1)}, &MumbleProto.ChannelRemove{ChannelId: u32(8)}, &MumbleProto.PermissionQuery{Flush: yes(true)}},
	} {
		t.Run(name, func(t *testing.T) {
			s, server := faultScene(t, nil)
			client := connectedClient(t, s.p)

			for _, message := range messages {
				server.send(message)
			}
			server.send(&MumbleProto.UserState{Session: u32(50), Name: str("latecomer"), ChannelId: u32(7)})

			require.Eventually(t, func() bool {
				for _, person := range s.p.getVoice().people {
					if person.Name == "latecomer" {
						return true
					}
				}

				return false
			}, 5*time.Second, 10*time.Millisecond, "what comes after is heard")
			requireNotLocked(t, client)

			now, _ := s.p.currentVoiceClient()
			require.Same(t, client, now, "on the same connection")
		})
	}
}

// A number in a voice packet has one sign, on the roster's connection and on a
// phone's alike (both read them with varint.Decode); anything else is dropped,
// however long the packet.
func TestALongNumberInAVoicePacketIsDropped(t *testing.T) {
	before := debug.SetMaxStack(16 << 20)
	t.Cleanup(func() { debug.SetMaxStack(before) })

	long := bytes.Repeat([]byte{0xF8}, 10*1024*1024-1)
	_, n := varint.Decode(long)
	require.Zero(t, n)

	s, server := faultScene(t, nil)
	client := connectedClient(t, s.p)

	server.lock.Lock()
	conn := server.conn
	server.lock.Unlock()
	require.NoError(t, conn.WritePacket(1, append([]byte{4 << 5}, long...)))
	server.send(&MumbleProto.UserState{Session: u32(50), Name: str("latecomer"), ChannelId: u32(7)})

	require.Eventually(t, func() bool { return len(s.p.getVoice().people) == 2 }, 10*time.Second, 10*time.Millisecond, "what comes after is heard")
	requireNotLocked(t, client)
}

// panickingCodec is a codec whose encoder cannot be made: gumble makes one
// with its state locked, so this is a panic at the worst moment, whatever
// message a real one would come with.
type panickingCodec struct{}

func (panickingCodec) ID() int                         { return 4 }
func (panickingCodec) NewEncoder() gumble.AudioEncoder { panic("a fault nobody has found") }
func (panickingCodec) NewDecoder() gumble.AudioDecoder { panic("a fault nobody has found") }

func withPanickingCodec(t *testing.T) {
	t.Helper()

	gumble.RegisterAudioCodec(4, panickingCodec{})
	t.Cleanup(func() { gumble.RegisterAudioCodec(4, nil) })
}

// A panic over a message ends that connection and nothing else: whoever waits
// for its state gets it, the admins are told, and the voice server is dialled
// again after the ordinary wait, once each time.
func TestAPanicOverAMessageEndsTheConnectionAndItIsDialledAgain(t *testing.T) {
	withPanickingCodec(t)

	s, server := faultScene(t, nil)
	client := connectedClient(t, s.p)

	waiting := make(chan struct{})
	stop := make(chan struct{})
	go func() {
		defer close(waiting)
		for {
			select {
			case <-stop:
				return
			default:
				client.Do(func() {})
			}
		}
	}()

	server.send(&MumbleProto.CodecVersion{Alpha: new(int32), Beta: new(int32), PreferAlpha: yes(false), Opus: yes(true)})

	require.Eventually(t, func() bool { return s.p.getVoice().problem == voicePanicProblem }, 5*time.Second, 10*time.Millisecond, "the connection ended, and says why")
	ended := time.Now()
	require.False(t, s.p.getVoice().connected)
	require.Equal(t, gumble.StateDisconnected, client.State())
	requireNotLocked(t, client)

	close(stop)
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("somebody is left waiting for the state")
	}

	again := connectedClientAfter(t, s.p, client)
	require.NotSame(t, client, again)
	require.GreaterOrEqual(t, time.Since(ended), voiceMinBackoff-time.Second, "not before the ordinary wait")

	server.lock.Lock()
	defer server.lock.Unlock()
	require.Len(t, server.dials, 2, "one dial for each time it ended")
}

// connectedClientAfter waits for a connection other than the one before.
func connectedClientAfter(t *testing.T, p *Plugin, before *gumble.Client) *gumble.Client {
	t.Helper()

	var client *gumble.Client
	require.Eventually(t, func() bool {
		client, _ = p.currentVoiceClient()
		return client != nil && client != before && p.getVoice().connected
	}, 3*voiceMinBackoff, 20*time.Millisecond, "connected again")

	return client
}

// The same before the voice server has let the plugin in: the dial fails at
// once, with the reason, and is not left to run into its time limit.
func TestAPanicBeforeTheVoiceServerLetsInFailsTheDial(t *testing.T) {
	withPanickingCodec(t)

	started := time.Now()
	s, _ := faultScene(t, func(f *fakeMumble) {
		f.beforeSync = []protoMessage{&MumbleProto.CodecVersion{Alpha: new(int32), Beta: new(int32), PreferAlpha: yes(false), Opus: yes(true)}}
	})

	require.Eventually(t, func() bool { return s.p.getVoice().problem == voicePanicProblem }, 5*time.Second, 10*time.Millisecond)
	require.Less(t, time.Since(started), voiceDialTimeout/2)

	client, _ := s.p.currentVoiceClient()
	require.Nil(t, client)
}

// A voice server that ends its connection so each time is dialled less and
// less often, up to the longest wait, as one that cannot be reached is.
func TestAConnectionThatAMessageEndedDoesNotStartTheWaitAgain(t *testing.T) {
	withPanickingCodec(t)

	s, server := faultScene(t, nil)
	connectedClient(t, s.p)
	s.p.stopVoice()

	type held struct {
		problem string
		reached bool
	}
	hold := func(end func()) held {
		ended := make(chan held, 1)
		before, _ := s.p.currentVoiceClient()
		go func() {
			problem, reached := s.p.holdVoiceConnection(t.Context(), s.p.getConfiguration())
			ended <- held{problem, reached}
		}()
		connectedClientAfter(t, s.p, before)
		end()

		return <-ended
	}

	require.Equal(t, held{voicePanicProblem, false}, hold(func() {
		server.send(&MumbleProto.CodecVersion{Alpha: new(int32), Beta: new(int32), PreferAlpha: yes(false), Opus: yes(true)})
	}))

	dropped := hold(func() {
		server.lock.Lock()
		defer server.lock.Unlock()
		_ = server.conn.Close()
	})
	require.True(t, dropped.reached, "one that only dropped does")
}

// What the voice server says of people and channels is kept only up to a
// bound, whatever they are called and however many come: past it that
// connection ends, and the admins are told why.
func TestMorePeopleThanAVoiceServerHoldsEndTheConnection(t *testing.T) {
	s, server := faultScene(t, nil)
	client := connectedClient(t, s.p)

	// The roster is not rebuilt for each, which is not what is tested here.
	s.p.beginVoiceEpoch()

	name := strings.Repeat("x", 1<<20)
	for session := uint32(100); session < 200 && client.State() == gumble.StateSynced; session++ {
		server.send(&MumbleProto.UserState{Session: u32(session), Name: &name})
	}

	require.Eventually(t, func() bool { return s.p.getVoice().problem == voiceTooLargeProblem }, 10*time.Second, 10*time.Millisecond)
	requireNotLocked(t, client)
}

// A channel's path is as long as the channel is deep, so channels under each
// other without end are cut off, and the rest of the tree is still shown.
func TestChannelsUnderEachOtherWithoutEndAreCutOff(t *testing.T) {
	channels := gumble.Channels{0: {ID: 0, Name: "Root"}}
	for id := uint32(1); id <= 3*voiceMaxDepth; id++ {
		channels[id] = &gumble.Channel{ID: id, Name: "down", Parent: channels[id-1]}
	}
	channels[5000] = &gumble.Channel{ID: 5000, Name: "Lounge", Parent: channels[0]}

	tree := voiceChannelsOf(&gumble.Client{Channels: channels})
	require.Len(t, tree, voiceMaxDepth+2)
	require.Equal(t, voiceMaxDepth, tree[voiceMaxDepth].Depth)
	require.Equal(t, "Lounge", tree[voiceMaxDepth+1].Name)
}

// The roster goes to every panel and phone, so nobody's name and no channel's is
// passed on longer than it can be shown.
func TestALongNameOnTheVoiceServerIsPassedOnCut(t *testing.T) {
	long := strings.Repeat("ä", 3*voiceMaxNameRunes)
	root := &gumble.Channel{ID: 0, Name: "Root"}
	client := &gumble.Client{
		Channels: gumble.Channels{0: root, 1: {ID: 1, Name: long, Parent: root}, 2: {ID: 2, Name: " Lounge ", Parent: root}},
		Users:    gumble.Users{4: {Session: 4, Name: long, Channel: root}, 5: {Session: 5, Name: "Ada", Channel: root}},
	}

	cut := strings.Repeat("ä", voiceMaxNameRunes) + "…"

	tree := voiceChannelsOf(client)
	require.Len(t, tree, 3)
	require.ElementsMatch(t, []string{"Root", cut, " Lounge "}, []string{tree[0].Name, tree[1].Name, tree[2].Name})

	s := newVoiceScene(t)
	people := s.p.rosterOf(client, s.p.getConfiguration())
	require.Len(t, people, 2)
	require.Equal(t, "Ada", people[0].Name)
	require.Equal(t, cut, people[1].Name)
}

// The same bound on a phone's connection, which keeps what the voice server
// says of everybody only until it is let in.
func TestVoiceTalkAJoinToldOfTooManyPeopleFails(t *testing.T) {
	before := voiceMumbleMaxPeople
	voiceMumbleMaxPeople = 100
	t.Cleanup(func() { voiceMumbleMaxPeople = before })

	server := newFakeMumble(t)
	server.set(func(f *fakeMumble) {
		for session := range uint32(voiceMumbleMaxPeople + 1) {
			f.beforeSync = append(f.beforeSync, &MumbleProto.UserState{Session: u32(session)})
		}
	})

	_, err := dialVoiceMumble(t.Context(), voiceMumbleDial{Address: server.listener.Addr().String(), Name: "dave (Matty)"}, nil, func(_ string, f func()) bool {
		f()
		return false
	})
	require.ErrorIs(t, err, errVoiceMumbleTooMany)
}

// The reason a voice server gives is told, kept and logged only as far as
// anybody reads it.
func TestALongReasonOfTheVoiceServersIsPassedOnCut(t *testing.T) {
	long := strings.Repeat("ä", 5*voiceMaxProblemRunes)
	cut := strings.Repeat("ä", voiceMaxNameRunes) + "…"

	// To a person, and on the card.
	s := newTalkScene(t)
	s.server.set(func(f *relayMumble) { f.deny[3] = long })
	_, _, err := s.tryJoin(talkAlice, 3, false, false)
	require.Equal(t, "The voice server did not let you into that channel: "+cut, refusal(t, err).Sentence)
	sentence, _ := s.r.lastRefusal()
	require.Equal(t, "The voice server did not let you into that channel: "+cut, sentence)
	require.Equal(t, voiceEnding{Code: voiceEndKicked, Reason: "You were removed from the voice server: " + cut}, voiceRemovedEnding(false, long))

	// To the admins, when it does not let the plugin or a phone in.
	refuses := func(f *fakeMumble) { f.beforeSync = []protoMessage{&MumbleProto.Reject{Reason: str(long)}} }
	roster, _ := faultScene(t, refuses)
	require.Eventually(t, func() bool { return roster.p.getVoice().problem != "" }, 5*time.Second, 10*time.Millisecond)
	problem := roster.p.getVoice().problem
	require.True(t, strings.HasPrefix(problem, "could not connect: "), problem)
	require.True(t, strings.HasSuffix(problem, "ä…"), problem)
	require.Equal(t, voiceMaxProblemRunes+1, utf8.RuneCountInString(strings.TrimPrefix(problem, "could not connect: ")))

	server := newFakeMumble(t)
	server.set(refuses)
	_, err = dialVoiceMumble(t.Context(), voiceMumbleDial{Address: server.listener.Addr().String(), Name: "dave (Matty)"}, nil, voiceTestSafely(t))
	var rejected *voiceMumbleRejected
	require.ErrorAs(t, err, &rejected)
	require.Equal(t, cut, rejected.Reason)
}
