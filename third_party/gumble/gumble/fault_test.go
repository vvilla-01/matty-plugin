package gumble

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"layeh.com/gumble/gumble/MumbleProto"
	"layeh.com/gumble/gumble/varint"
)

// syncedClient is a client let in to a server with a root, a channel under it
// and two users, one of them itself, and no read routine: a test hands it
// each message.
func syncedClient(t testing.TB) (*Client, net.Conn) {
	t.Helper()

	here, there := net.Pipe()
	t.Cleanup(func() { here.Close(); there.Close() })

	c := &Client{
		Conn:           NewConn(here),
		Config:         NewConfig(),
		Users:          make(Users),
		Channels:       make(Channels),
		ContextActions: make(ContextActions),
		permissions:    make(map[uint32]*Permission),
		state:          uint32(StateConnected),
		connect:        make(chan struct{}),
		end:            make(chan struct{}),
	}
	say(t, c, 7, &MumbleProto.ChannelState{ChannelId: proto.Uint32(0), Name: proto.String("Root")})
	say(t, c, 7, &MumbleProto.ChannelState{ChannelId: proto.Uint32(7), Parent: proto.Uint32(0)})
	say(t, c, 9, &MumbleProto.UserState{Session: proto.Uint32(1), Name: proto.String("self")})
	say(t, c, 9, &MumbleProto.UserState{Session: proto.Uint32(2), Name: proto.String("dave"), ChannelId: proto.Uint32(7)})
	say(t, c, 5, &MumbleProto.ServerSync{Session: proto.Uint32(1)})

	return c, there
}

// tell hands the client a message, and is why it ended the connection.
func tell(t testing.TB, c *Client, kind uint16, message proto.Message) error {
	t.Helper()

	data, err := proto.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	return c.handle(kind, data)
}

func say(t testing.TB, c *Client, kind uint16, message proto.Message) {
	t.Helper()

	if err := tell(t, c, kind, message); err != nil {
		t.Fatalf("a message of type %d ended the connection: %v", kind, err)
	}
}

func requireUnlocked(t testing.TB, c *Client) {
	t.Helper()

	if !c.volatile.w.TryLock() {
		t.Fatal("the client's data is left locked")
	}
	c.volatile.w.Unlock()
}

type silentDecoder struct{}

func (silentDecoder) ID() int                             { return audioCodecIDOpus }
func (silentDecoder) Decode([]byte, int) ([]int16, error) { return make([]int16, 10), nil }
func (silentDecoder) Reset()                              {}
func (silentDecoder) NewDecoder() AudioDecoder            { return silentDecoder{} }
func (silentDecoder) NewEncoder() AudioEncoder            { return nil }

type audioStreams func(e *AudioStreamEvent)

func (f audioStreams) OnAudioStream(e *AudioStreamEvent) { f(e) }

// voicePacket is a voice packet from a session, with the length it says it
// has.
func voicePacket(session, length int64, data []byte) []byte {
	packet := []byte{audioCodecIDOpus << 5}
	for _, number := range []int64{session, 1, length} {
		var buffer [varint.MaxVarintLen]byte
		packet = append(packet, buffer[:varint.Encode(buffer[:], number)]...)
	}
	return append(packet, data...)
}

func TestAVoicePacketShorterThanNothingIsIgnored(t *testing.T) {
	c, _ := syncedClient(t)
	c.audioCodec = silentDecoder{}

	for _, length := range []int64{-1, -4, -5, -0x2000, -math.MaxInt64, 3, math.MaxInt64} {
		if err := c.handle(1, voicePacket(2, length, []byte{1, 2})); err != nil {
			t.Fatalf("a length of %d ended the connection: %v", length, err)
		}
	}
}

func TestAListenerThatStopsReadingDoesNotOutliveTheConnection(t *testing.T) {
	c, _ := syncedClient(t)
	c.audioCodec = silentDecoder{}
	streams := make(chan *AudioStreamEvent, 1)
	c.Config.AttachAudio(audioStreams(func(e *AudioStreamEvent) { streams <- e }))

	handled := make(chan error, 1)
	go func() { handled <- c.handle(1, voicePacket(2, 2, []byte{1, 2})) }()
	stream := <-streams
	c.Conn.Close()
	select {
	case err := <-handled:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the packet still waits for somebody to take it")
	}

	say(t, c, 8, &MumbleProto.UserRemove{Session: proto.Uint32(2)})
	select {
	case _, open := <-stream.C:
		if open {
			t.Fatal("a packet was left behind")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream of somebody who left is never closed")
	}
	if left := len(c.Config.AudioListeners.head.streams); left != 0 {
		t.Fatalf("%d streams are kept of people who left", left)
	}
}

func TestAPanicEndsTheConnectionWithItsDataUnlocked(t *testing.T) {
	c, _ := syncedClient(t)

	before := handlers[25]
	handlers[25] = func(c *Client, _ []byte) error {
		return c.change(func() error { panic("a fault nobody has found") })
	}
	defer func() { handlers[25] = before }()

	var panicked *PanicError
	if err := c.handle(25, nil); !errors.As(err, &panicked) {
		t.Fatalf("got %v", err)
	}
	if panicked.Message != 25 || panicked.Value != "a fault nobody has found" || !strings.Contains(string(panicked.Stack), "fault_test.go") {
		t.Fatalf("got %+v", panicked)
	}
	requireUnlocked(t, c)
}

func TestARefusalEndsTheConnectionAtOnce(t *testing.T) {
	c, _ := syncedClient(t)
	c.state = uint32(StateConnected)

	var refused *RejectError
	if err := tell(t, c, 4, &MumbleProto.Reject{Reason: proto.String("full")}); !errors.As(err, &refused) || refused.Reason != "full" {
		t.Fatalf("got %v", err)
	}
}

func TestTheCountOfPingsGoesRound(t *testing.T) {
	c, _ := syncedClient(t)

	c.tcpPacketsReceived = math.MaxUint32 - 1
	for range 3 {
		say(t, c, 3, &MumbleProto.Ping{Timestamp: proto.Uint64(1)})
	}
}

func TestAListNobodyAskedForIsNotRead(t *testing.T) {
	c, there := syncedClient(t)
	go func() {
		var buffer [1024]byte
		for {
			if _, err := there.Read(buffer[:]); err != nil {
				return
			}
		}
	}()

	acl := &MumbleProto.ACL{ChannelId: proto.Uint32(7), Groups: []*MumbleProto.ACL_ChanGroup{{Name: proto.String("in")}, {Name: proto.String("in")}}, Acls: []*MumbleProto.ACL_ChanACL{{Group: proto.String("in")}, {Group: proto.String("out")}}}
	say(t, c, 13, acl)
	if c.tmpACL != nil {
		t.Fatal("it was read")
	}

	c.Channels[7].RequestACL()
	say(t, c, 13, acl)
	if c.tmpACL == nil || c.tmpACL.Rules[0].Group != c.tmpACL.Groups[0] || c.tmpACL.Rules[1].Group.Name != "out" {
		t.Fatalf("got %+v", c.tmpACL)
	}
}

func TestSomebodyWhoLeftCanStillBeAsked(t *testing.T) {
	c, there := syncedClient(t)
	user, channel := c.Users[2], c.Channels[7]
	say(t, c, 20, &MumbleProto.PermissionQuery{ChannelId: proto.Uint32(7), Permissions: proto.Uint32(1)})
	say(t, c, 8, &MumbleProto.UserRemove{Session: proto.Uint32(2)})
	say(t, c, 6, &MumbleProto.ChannelRemove{ChannelId: proto.Uint32(7)})

	there.Close()
	user.RequestStats()
	channel.RequestPermission()
	if channel.Permission() != nil {
		t.Fatal("a channel that has gone gives permissions")
	}
}

// What is kept is measured, not only counted: a server with little to say may
// say it for years, and one that has too much is stopped, also when it hides
// it in channels that have gone.
func TestWhatTheClientKeepsIsBounded(t *testing.T) {
	c, _ := syncedClient(t)

	for i := range 100_000 {
		say(t, c, 9, &MumbleProto.UserState{Session: proto.Uint32(2), Name: proto.String(strings.Repeat("x", i%200))})
	}
	for range 200 {
		say(t, c, 9, &MumbleProto.UserState{Session: proto.Uint32(2), Comment: proto.String(strings.Repeat("x", 1<<20))})
	}

	hidden := 0
	for i := uint32(100); i < 200; i++ {
		err := tell(t, c, 7, &MumbleProto.ChannelState{ChannelId: &i, Parent: proto.Uint32(0), Description: proto.String(strings.Repeat("x", 1<<20))})
		if errors.Is(err, ErrStateTooLarge) {
			if hidden < 5 || hidden > maxState>>20 {
				t.Fatalf("stopped after %d channels", hidden)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		say(t, c, 9, &MumbleProto.UserState{Session: &i, ChannelId: &i})
		say(t, c, 6, &MumbleProto.ChannelRemove{ChannelId: &i})
		hidden++
	}
	t.Fatal("nothing stopped it")
}

func TestAPacketTakesNoMoreRoomThanItHasFilled(t *testing.T) {
	here, there := net.Pipe()
	defer here.Close()
	c := NewConn(here)

	header := binary.BigEndian.AppendUint32([]byte{0, 9}, uint32(c.MaximumPacketBytes))
	go func() {
		there.Write(header)
		there.Write(make([]byte, 1000))
		there.Close()
	}()
	if _, _, err := c.ReadPacket(); err == nil {
		t.Fatal("half a packet was read")
	}
	if len(c.buffer) > readStep {
		t.Fatalf("%d bytes were set aside", len(c.buffer))
	}

	here, there = net.Pipe()
	defer here.Close()
	c = NewConn(here)
	data := bytes.Repeat([]byte("mumble "), 100_000)
	go func() {
		there.Write(binary.BigEndian.AppendUint32([]byte{0, 9}, uint32(len(data))))
		there.Write(data)
		there.Write(binary.BigEndian.AppendUint32([]byte{0, 3}, 2))
		there.Write([]byte("ab"))
		there.Write(binary.BigEndian.AppendUint32([]byte{0, 3}, math.MaxUint32))
	}()
	if kind, got, err := c.ReadPacket(); err != nil || kind != 9 || !bytes.Equal(got, data) {
		t.Fatalf("got type %d, %d bytes, %v", kind, len(got), err)
	}
	if kind, got, err := c.ReadPacket(); err != nil || kind != 3 || string(got) != "ab" {
		t.Fatalf("got type %d, %q, %v", kind, got, err)
	}
	if _, _, err := c.ReadPacket(); err == nil {
		t.Fatal("a packet past the limit was read")
	}
}

func TestAWriteNobodyReadsEndsTheConnection(t *testing.T) {
	here, there := net.Pipe()
	defer there.Close()
	c := NewConn(here)
	c.Timeout = 50 * time.Millisecond

	written := make(chan error, 2)
	for range 2 {
		go func() { written <- c.WriteProto(&MumbleProto.Ping{Timestamp: proto.Uint64(1)}) }()
	}
	for range 2 {
		select {
		case err := <-written:
			if err == nil {
				t.Fatal("it was written")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a writer is left waiting")
		}
	}
	if _, _, err := c.ReadPacket(); err == nil {
		t.Fatal("the connection is still open")
	}
}

// goneConn is a connection the server has closed: nothing can be written to it,
// and what the server said last is still there to be read.
type goneConn struct {
	net.Conn
	said   bytes.Buffer
	closed bool
}

func (c *goneConn) Read(b []byte) (int, error) {
	if c.closed {
		return 0, net.ErrClosed
	}
	return c.said.Read(b)
}
func (c *goneConn) Write([]byte) (int, error)        { return 0, errors.New("broken pipe") }
func (c *goneConn) Close() error                     { c.closed = true; return nil }
func (c *goneConn) SetReadDeadline(time.Time) error  { return nil }
func (c *goneConn) SetWriteDeadline(time.Time) error { return nil }

func TestWhatTheServerSaidLastIsReadAfterAWriteThatFailed(t *testing.T) {
	gone := &goneConn{}
	gone.said.Write([]byte{0, 4, 0, 0, 0, 2, 8, 1})
	c := NewConn(gone)

	if err := c.WriteProto(&MumbleProto.Ping{Timestamp: proto.Uint64(1)}); err == nil {
		t.Fatal("it was written")
	}
	kind, data, err := c.ReadPacket()
	if err != nil || kind != 4 || !bytes.Equal(data, []byte{8, 1}) {
		t.Fatalf("read %d %v, %v", kind, data, err)
	}
}

// FuzzMessages hands a client any messages in any order: none may end the
// connection by a panic, nor leave the client's data locked. The input is a
// run of messages: the type, the length and the message.
func FuzzMessages(f *testing.F) {
	add := func(messages ...any) {
		var run []byte
		for i := 0; i < len(messages); i += 2 {
			var data []byte
			switch message := messages[i+1].(type) {
			case []byte:
				data = message
			case proto.Message:
				data, _ = proto.Marshal(message)
			}
			run = append(run, byte(messages[i].(int)), byte(len(data)))
			run = append(run, data...)
		}
		f.Add(run)
	}

	one, two, seven, eight := proto.Uint32(1), proto.Uint32(2), proto.Uint32(7), proto.Uint32(8)
	text, stats := proto.String("x"), &MumbleProto.UserStats_Stats{Good: one, Late: one, Lost: one, Resync: one}
	add(0, &MumbleProto.Version{VersionV1: one}, 1, voicePacket(2, 2, []byte{1, 2}), 1, voicePacket(2, 0x2002, make([]byte, 14)))
	add(1, []byte{0x80, 0xF8, 0xF8, 1}, 1, voicePacket(2, -1, []byte{1, 2}))
	add(3, &MumbleProto.Ping{Timestamp: proto.Uint64(5)}, 5, &MumbleProto.ServerSync{Session: two}, 4, &MumbleProto.Reject{Reason: text})
	add(7, &MumbleProto.ChannelState{ChannelId: eight, Parent: seven, Name: text, Links: []uint32{7, 0}, LinksAdd: []uint32{7}, LinksRemove: []uint32{0}, MaxUsers: one, Position: proto.Int32(1), Temporary: proto.Bool(true), DescriptionHash: []byte{1}}, 7, &MumbleProto.ChannelState{ChannelId: seven, Parent: eight}, 6, &MumbleProto.ChannelRemove{ChannelId: seven}, 6, &MumbleProto.ChannelRemove{ChannelId: proto.Uint32(0)}, 9, &MumbleProto.UserState{Session: eight}, 9, &MumbleProto.UserState{Session: eight, ChannelId: eight})
	add(9, &MumbleProto.UserState{Session: two, Actor: one, Name: text, UserId: one, ChannelId: seven, Mute: proto.Bool(true), Deaf: proto.Bool(true), Comment: text, Hash: text, Texture: []byte{1}}, 8, &MumbleProto.UserRemove{Session: one, Actor: two, Reason: text, Ban: proto.Bool(true)}, 9, &MumbleProto.UserState{Session: two, ChannelId: proto.Uint32(99)})
	add(10, &MumbleProto.BanList{Bans: []*MumbleProto.BanList_BanEntry{{Address: []byte{1, 2, 3, 4}, Mask: proto.Uint32(200), Name: text, Start: text, Duration: one}}}, 18, &MumbleProto.UserList{Users: []*MumbleProto.UserList_User{{UserId: one, Name: text, LastSeen: proto.String("2020-01-02T03:04:05+01:00"), LastChannel: seven}}})
	add(11, &MumbleProto.TextMessage{Actor: two, Session: []uint32{1, 9}, ChannelId: []uint32{7, 9}, TreeId: []uint32{0, 9}, Message: text}, 12, &MumbleProto.PermissionDenied{Type: MumbleProto.PermissionDenied_Text.Enum(), Reason: text, Session: two, ChannelId: seven, Permission: one})
	add(13, &MumbleProto.ACL{ChannelId: seven, Groups: []*MumbleProto.ACL_ChanGroup{{Name: text, Add: []uint32{1}, Remove: []uint32{2}, InheritedMembers: []uint32{3}}}, Acls: []*MumbleProto.ACL_ChanACL{{Group: text}, {UserId: one}}}, 14, &MumbleProto.QueryUsers{Ids: []uint32{1, 2}, Names: []string{"a"}})
	add(16, &MumbleProto.ContextActionModify{Action: text, Text: text, Context: one, Operation: MumbleProto.ContextActionModify_Add.Enum()}, 16, &MumbleProto.ContextActionModify{Action: text, Operation: MumbleProto.ContextActionModify_Remove.Enum()}, 16, &MumbleProto.ContextActionModify{Action: text, Operation: MumbleProto.ContextActionModify_Remove.Enum()})
	add(20, &MumbleProto.PermissionQuery{ChannelId: seven, Permissions: one}, 6, &MumbleProto.ChannelRemove{ChannelId: seven}, 20, &MumbleProto.PermissionQuery{ChannelId: proto.Uint32(0), Permissions: one, Flush: proto.Bool(true)})
	add(21, &MumbleProto.CodecVersion{Alpha: proto.Int32(1), Beta: proto.Int32(1), PreferAlpha: proto.Bool(true), Opus: proto.Bool(true)}, 24, &MumbleProto.ServerConfig{MaxBandwidth: one, WelcomeText: text, AllowHtml: proto.Bool(true), MessageLength: one, ImageMessageLength: one, MaxUsers: one}, 25, &MumbleProto.SuggestConfig{VersionV1: one, Positional: proto.Bool(true), PushToTalk: proto.Bool(true)})
	add(22, &MumbleProto.UserStats{Session: two, FromServer: stats}, 22, &MumbleProto.UserStats{Session: two, FromClient: stats, FromServer: &MumbleProto.UserStats_Stats{}, Version: &MumbleProto.Version{}, Certificates: [][]byte{{1}, nil}, Address: []byte{1}, Onlinesecs: one, Idlesecs: one})

	RegisterAudioCodec(audioCodecIDOpus, silentDecoder{})

	f.Fuzz(func(t *testing.T, run []byte) {
		c, _ := syncedClient(t)
		c.audioCodec = silentDecoder{}
		for i := range c.asked {
			c.asked[i].Store(true)
		}
		c.Config.AttachAudio(audioStreams(func(e *AudioStreamEvent) {
			go func() {
				for range e.C {
				}
			}()
		}))
		defer c.Conn.Close()

		for len(run) >= 2 {
			kind, length := uint16(run[0]), min(int(run[1]), len(run)-2)
			err := c.handle(kind, run[2:2+length])
			run = run[2+length:]

			var panicked *PanicError
			if errors.As(err, &panicked) {
				t.Fatalf("%v\n%s", err, panicked.Stack)
			}
			requireUnlocked(t, c)
		}
		c.stateSize()
	})
}
