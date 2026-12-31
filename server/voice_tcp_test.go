package main

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/stun/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The TCP voice port: it goes on taking connections after one it could not
// take, hands on only those that name a session, and holds only so many.

// errNotNow is why a failingListener takes no connection.
var errNotNow = errors.New("not just now")

// failingListener is a listener whose first tries to take a connection fail,
// as many as it is told.
type failingListener struct {
	net.Listener
	failures atomic.Int32
	failed   atomic.Int32
}

func (l *failingListener) Accept() (net.Conn, error) {
	if l.failures.Add(-1) >= 0 {
		l.failed.Add(1)

		return nil, &net.OpError{Op: "accept", Net: "tcp", Err: errNotNow}
	}

	return l.Listener.Accept()
}

// voiceTCPDialFrom is a connection to a TCP port of this machine from one of
// its loopback addresses, closed with the test.
func voiceTCPDialFrom(t *testing.T, port int, from byte) net.Conn {
	t.Helper()

	dialer := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, from)}}
	conn, err := dialer.Dial("tcp4", net.JoinHostPort("127.0.0.1", itoa(port)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	return conn
}

// closedWithin is whether the server closes a connection within the wait.
func closedWithin(t *testing.T, conn net.Conn, wait time.Duration) bool {
	t.Helper()

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(wait)))
	_, err := conn.Read(make([]byte, 1))
	require.Error(t, err, "nothing is ever sent to a connection no phone has claimed")

	return !errors.Is(err, os.ErrDeadlineExceeded)
}

// voiceTCPFramed is a packet as ICE-TCP sends it, its length in front.
func voiceTCPFramed(packet []byte) []byte {
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(packet))), packet...)
}

// voiceTCPCheck is a connection check, framed, to the session named, from a
// phone that names itself "phone".
func voiceTCPCheck(t *testing.T, session string, more ...stun.Setter) []byte {
	t.Helper()

	check, err := stun.Build(append([]stun.Setter{stun.TransactionID, stun.BindingRequest, stun.NewUsername(session + ":phone")}, more...)...)
	require.NoError(t, err)

	return voiceTCPFramed(check.Raw)
}

// After a connection it could not take, the port tries again: the next one is
// taken and served.
func TestVoiceTCPPortGoesOnAfterAConnectionItCouldNotTake(t *testing.T) {
	inner, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	failing := &failingListener{Listener: inner}
	failing.failures.Store(3)

	mux := newVoiceTCPMux(failing, func(error) {})
	t.Cleanup(func() { _ = mux.Close() })

	conn := voiceTCPDialFrom(t, inner.Addr().(*net.TCPAddr).Port, 1)
	_, err = conn.Write([]byte{0, 1, 0})
	require.NoError(t, err)
	assert.True(t, closedWithin(t, conn, 4*time.Second), "taken, and closed for sending no connection check")
	assert.EqualValues(t, 3, failing.failed.Load())
}

// Closing the port while it waits to try again ends it there and then,
// whatever error the listener gives.
func TestVoiceTCPPortClosesWhileItWaitsToTryAgain(t *testing.T) {
	inner, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	failing := &failingListener{Listener: inner}
	failing.failures.Store(1 << 30)

	mux := newVoiceTCPMux(failing, func(error) {})
	require.Eventually(t, func() bool { return failing.failed.Load() >= 3 }, 5*time.Second, time.Millisecond)
	mux.port.lock.Lock()
	assert.ErrorIs(t, mux.port.failure, errNotNow, "and has noted why")
	assert.Less(t, mux.port.failing, mux.port.failed, "since the first of them")
	mux.port.lock.Unlock()

	closed := make(chan error, 1)
	go func() { closed <- mux.Close() }()
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the port did not close")
	}
}

// The port says that it takes no connections, and why, once every try has
// failed for 10 seconds, and tells it once; not any more once it takes one,
// or waits for one without an error.
func TestVoiceTCPPortSaysWhenItTakesNoConnections(t *testing.T) {
	inner, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	var told []error
	port := newVoiceTCPListener(inner, func(err error) { told = append(told, err) })
	t.Cleanup(func() { _ = port.Close() })
	first, last := errors.New("first"), errors.New("last")

	// Every try fails from then on, once a second, this long.
	at := time.Date(2026, 10, 5, 20, 0, 0, 0, time.UTC)
	fails := func(seconds int, err error) {
		for range seconds {
			port.fail(err, at)
			at = at.Add(time.Second)
		}
	}

	fails(10, first)
	assert.NoError(t, port.trouble(at), "not for long enough")
	assert.Empty(t, told)
	fails(1, last)
	assert.Equal(t, last, port.trouble(at))
	fails(60, last)
	assert.Equal(t, last, port.trouble(at))
	assert.Equal(t, []error{last}, told, "once")

	// It takes one.
	voiceTCPDialFrom(t, inner.Addr().(*net.TCPAddr).Port, 1)
	taken, err := port.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })
	assert.NoError(t, port.trouble(at))
	fails(10, first)
	assert.NoError(t, port.trouble(at), "counted from the start again")

	// It waits for one, and no try fails.
	fails(1, last)
	assert.Equal(t, last, port.trouble(at))
	at = at.Add(time.Minute)
	assert.NoError(t, port.trouble(at))
	fails(10, first)
	assert.NoError(t, port.trouble(at), "counted from the start again")
	assert.Equal(t, []error{last, last}, told)
}

// While the TCP port takes no connections, the card says so and why, /access
// does not say that voice goes over TCP, and the log has it once. Voice over
// UDP is as it was, and all of it is as before once a connection is taken.
func TestVoiceTalkCardSaysWhenTheTCPPortTakesNoConnections(t *testing.T) {
	s := newVoiceScene(t)
	s.configure(func(cfg *configuration) { cfg.VoiceTalkTCP = true })
	assert.Equal(t, voiceWord{Talk: voiceTalkOn, TCP: true}, s.word())

	listener := s.p.voiceListener()
	listener.lock.Lock()
	port := listener.tcpMux.(voiceTCPMux).port
	listener.lock.Unlock()

	// An hour ahead, so that the last of them is not too long ago however
	// long this test takes.
	at := time.Now().Add(time.Hour)
	for range 30 {
		port.fail(&net.OpError{Op: "accept", Net: "tcp", Err: errNotNow}, at)
		at = at.Add(time.Second)
	}

	problem := "The voice port " + itoa(s.port()) + " (TCP) cannot take connections just now: not just now."
	card := s.p.voiceAdminNow()
	assert.True(t, card.Open)
	assert.True(t, card.TCP)
	assert.False(t, card.TCPOpen)
	assert.Equal(t, problem, card.TCPProblem)
	assert.Equal(t, voiceWord{Talk: voiceTalkOn}, s.word())
	_, talkProblem := s.p.bringVoiceTalkUp(t.Context(), s.p.getConfiguration(), true)
	assert.Empty(t, talkProblem)
	lines := logged(s.api, "LogWarn", "Voice over TCP is down")
	require.Len(t, lines, 1)
	assert.Equal(t, []any{"reason", problem}, []any(lines[0][1:]))
	s.join(newTestVoicePhone(t, 4), sceneLinked, 1, false)

	voiceTCPDialFrom(t, s.port(), 1)
	require.Eventually(t, func() bool { return s.p.voiceAdminNow().TCPOpen }, 10*time.Second, 5*time.Millisecond)
	assert.Empty(t, s.p.voiceAdminNow().TCPProblem)
	assert.Equal(t, voiceWord{Talk: voiceTalkOn, TCP: true}, s.word())
	tcpPhoneAnswer(t, s, sceneLetIn)
}

// Only so many connections that no phone has claimed are held. One more is
// always taken, and closes the oldest of the address that holds the most, so
// an address that holds fewer keeps its own. A claimed one is not among them.
func TestVoiceTCPPortHoldsOnlySoManyUnclaimedConnections(t *testing.T) {
	inner, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	listener := newVoiceTCPListener(inner, func(error) {})
	t.Cleanup(func() { _ = listener.Close() })
	port := inner.Addr().(*net.TCPAddr).Port

	// A connection from an address, and this server's end of it.
	open := func(from byte) (net.Conn, net.Conn) {
		conn := voiceTCPDialFrom(t, port, from)
		taken, err := listener.Accept()
		require.NoError(t, err)
		t.Cleanup(func() { _ = taken.Close() })

		return conn, taken
	}
	held := func(from byte) int { return listener.held[net.IPv4(127, 0, 0, from).String()] }

	phone, claimed := open(1)
	_, err = claimed.Write([]byte("answer"))
	require.NoError(t, err)
	_, err = io.ReadFull(phone, make([]byte, len("answer")))
	require.NoError(t, err)
	assert.Empty(t, listener.unclaimed, "claimed")

	// The oldest of all, from an address that holds just the one, and then
	// as many from another as there are places left.
	other, _ := open(2)
	var conns []net.Conn
	for range 255 {
		conn, _ := open(1)
		conns = append(conns, conn)
	}
	assert.Len(t, listener.unclaimed, 256)
	assert.Equal(t, 255, held(1), "all of them held, from one address or not")

	for i := range 3 {
		conn, _ := open(1)
		conns = append(conns, conn)
		assert.True(t, closedWithin(t, conns[i], 5*time.Second), "one more from there closes its oldest: %d", i)
	}
	late, _ := open(3)
	assert.True(t, closedWithin(t, conns[3], 5*time.Second), "one more from anywhere closes it too")
	assert.Equal(t, map[string]int{"127.0.0.1": 254, "127.0.0.2": 1, "127.0.0.3": 1}, listener.held)

	// Nobody else loses a place, however many come in from more addresses,
	// as long as each of those holds more.
	for i := range 300 {
		open(byte(4 + i%6))
	}
	assert.Len(t, listener.unclaimed, 256)
	assert.Equal(t, 1, held(2))
	assert.Equal(t, 1, held(3))
	assert.False(t, closedWithin(t, other, 20*time.Millisecond), "the oldest of all stays")
	assert.False(t, closedWithin(t, late, 20*time.Millisecond))
	assert.False(t, closedWithin(t, phone, 20*time.Millisecond), "and so does the phone's, which is not counted")

	// One that closes by itself leaves its place.
	_, taken := open(10)
	require.NoError(t, taken.Close())
	assert.Len(t, listener.unclaimed, 255)
	assert.Zero(t, held(10))
}

// The port hands a connection on from its first packet, whole, once that is a
// connection check that names a session there is; of any other nothing is
// handed on, and pion closes it at the error.
func TestVoiceTCPPortHandsOnOnlyAConnectionThatNamesASession(t *testing.T) {
	inner, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	listener := newVoiceTCPListener(inner, func(error) {})
	t.Cleanup(func() { _ = listener.Close() })
	listener.begin("here")
	listener.begin("over")
	listener.end("over")

	// What the port hands on of a connection that sends this and closes.
	sends := func(sent []byte) ([]byte, error) {
		conn := voiceTCPDialFrom(t, inner.Addr().(*net.TCPAddr).Port, 1)
		taken, err := listener.Accept()
		require.NoError(t, err)
		defer func() { _ = taken.Close() }()
		_, err = conn.Write(sent)
		require.NoError(t, err)
		require.NoError(t, conn.(*net.TCPConn).CloseWrite())
		require.NoError(t, taken.SetReadDeadline(time.Now().Add(10*time.Second)))

		return io.ReadAll(taken)
	}

	check := voiceTCPCheck(t, "here")
	more := append(slices.Clone(check), voiceTCPFramed([]byte("voice"))...)
	for what, sent := range map[string][]byte{"a check": check, "what comes after it too": more} {
		handed, err := sends(sent)
		require.NoError(t, err, what)
		assert.Equal(t, sent, handed, what)
	}

	unnamed, err := stun.Build(stun.TransactionID, stun.BindingRequest)
	require.NoError(t, err)
	for what, sent := range map[string][]byte{
		"a name never given":             voiceTCPCheck(t, "nobody"),
		"the name of a session now over": voiceTCPCheck(t, "over"),
		"a session's name after a colon": voiceTCPCheck(t, "nobody:here"),
		"no name":                        voiceTCPFramed(unnamed.Raw),
		"not a check":                    voiceTCPFramed([]byte("GET / HTTP/1.1\r\nHost: here:phone\r\n\r\n")),
		"a check cut short":              check[:len(check)-1],
		"a check that is too long":       voiceTCPCheck(t, "here", stun.RawAttribute{Type: stun.AttrSoftware, Value: make([]byte, 512)}),
	} {
		handed, err := sends(sent)
		assert.Error(t, err, what)
		assert.Empty(t, handed, what)
	}
}

// With pion behind the port, a session's name is known from the moment its
// connection is asked for until the session is let go of, and a connection
// that names no session is closed at once.
func TestVoiceTCPPortClosesAConnectionThatNamesNoSession(t *testing.T) {
	inner, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	mux := newVoiceTCPMux(inner, func(error) {})
	t.Cleanup(func() { _ = mux.Close() })
	names := func(session string) net.Conn {
		conn := voiceTCPDialFrom(t, inner.Addr().(*net.TCPAddr).Port, 1)
		_, err := conn.Write(voiceTCPCheck(t, session))
		require.NoError(t, err)

		return conn
	}

	assert.True(t, closedWithin(t, names("here"), voiceTCPUnknownAlive/2), "before the session")

	session, err := mux.GetConnByUfrag("here", false, net.IPv4(127, 0, 0, 1))
	require.NoError(t, err)
	phone := names("here")
	packet := make([]byte, 1500)
	n, from, err := session.ReadFrom(packet)
	require.NoError(t, err)
	assert.True(t, stun.IsMessage(packet[:n]))
	assert.Equal(t, phone.LocalAddr().String(), from.String())
	assert.True(t, closedWithin(t, names("nobody"), voiceTCPUnknownAlive/2), "another name")
	assert.False(t, closedWithin(t, phone, 20*time.Millisecond), "the session's own stays")

	mux.RemoveConnByUfrag("here")
	assert.True(t, closedWithin(t, phone, 5*time.Second), "over")
	assert.True(t, closedWithin(t, names("here"), voiceTCPUnknownAlive/2), "after the session")
	assert.Empty(t, mux.port.sessions)
}

// A session has only so many connections. One more is always taken, and
// closes another of the same session: the oldest that nothing has been sent on
// yet, or else the oldest, but never the one its voice goes over.
func TestVoiceTCPPortHoldsOnlySoManyConnectionsOfASession(t *testing.T) {
	inner, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	mux := newVoiceTCPMux(inner, func(error) {})
	t.Cleanup(func() { _ = mux.Close() })
	session, err := mux.GetConnByUfrag("here", false, nil)
	require.NoError(t, err)
	another, err := mux.GetConnByUfrag("there", false, nil)
	require.NoError(t, err)

	// A connection that names a session, once the session has its check.
	open := func(session net.PacketConn, name string) net.Conn {
		conn := voiceTCPDialFrom(t, inner.Addr().(*net.TCPAddr).Port, 1)
		_, err := conn.Write(voiceTCPCheck(t, name))
		require.NoError(t, err)
		_, from, err := session.ReadFrom(make([]byte, 1500))
		require.NoError(t, err)
		require.Equal(t, conn.LocalAddr().String(), from.String())

		return conn
	}
	// The session sending something on one of its connections, arrived.
	send := func(conn net.Conn, packet []byte) {
		_, err := session.WriteTo(packet, conn.LocalAddr())
		require.NoError(t, err)
		arrived := make([]byte, voiceTCPHeader+len(packet))
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
		_, err = io.ReadFull(conn, arrived)
		require.NoError(t, err)
		require.Equal(t, voiceTCPFramed(packet), arrived)
	}
	answer, voice := voiceTCPCheck(t, "phone")[voiceTCPHeader:], []byte{0x80, 111, 0, 1}

	other := open(another, "there")
	var conns []net.Conn
	for range 16 {
		conns = append(conns, open(session, "here"))
	}
	for i, conn := range conns {
		if i != 2 {
			send(conn, answer)
		}
	}
	send(conns[0], voice)
	mux.port.lock.Lock()
	assert.Len(t, mux.port.unclaimed, 2, "the other session's, and the one not answered")
	mux.port.lock.Unlock()

	more := open(session, "here")
	assert.True(t, closedWithin(t, conns[2], 5*time.Second), "the one that was not answered")
	send(more, answer)
	more = open(session, "here")
	assert.True(t, closedWithin(t, conns[1], 5*time.Second), "the oldest but the one voice goes over")
	send(more, answer)
	send(conns[5], voice)
	send(conns[6], answer)
	more = open(session, "here")
	assert.True(t, closedWithin(t, conns[0], 5*time.Second), "the oldest, now that voice goes over another")
	send(more, answer)
	for range 40 {
		send(open(session, "here"), answer)
	}

	assert.True(t, closedWithin(t, more, 5*time.Second))
	send(conns[5], voice)
	assert.False(t, closedWithin(t, other, 20*time.Millisecond), "another session loses nothing by it")

	mux.port.lock.Lock()
	defer mux.port.lock.Unlock()
	assert.Len(t, mux.port.sessions["here"].conns, 16)
	assert.Len(t, mux.port.sessions["there"].conns, 1)
}

// However one of a session's connections ends, that one ends alone: the
// session goes on with what comes in on its others, and on the next to come.
// Its reading ends with the session.
func TestVoiceTCPConnectionOfASessionEndsAlone(t *testing.T) {
	inner, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	mux := newVoiceTCPMux(inner, func(error) {})
	t.Cleanup(func() { _ = mux.Close() })
	session, err := mux.GetConnByUfrag("here", false, nil)
	require.NoError(t, err)

	// A packet on a connection, a new one unless given: the session's next.
	sends := func(conns ...net.Conn) net.Conn {
		if len(conns) == 0 {
			conns = append(conns, voiceTCPDialFrom(t, inner.Addr().(*net.TCPAddr).Port, 1))
		}
		_, err := conns[0].Write(voiceTCPCheck(t, "here"))
		require.NoError(t, err)
		_, from, err := session.ReadFrom(make([]byte, 1500))
		require.NoError(t, err)
		require.Equal(t, conns[0].LocalAddr().String(), from.String())

		return conns[0]
	}
	left := func(open int) {
		require.Eventually(t, func() bool {
			mux.port.lock.Lock()
			defer mux.port.lock.Unlock()

			return len(mux.port.sessions["here"].conns) == open
		}, 10*time.Second, 5*time.Millisecond)
	}

	for what, end := range map[string]func(conn net.Conn) error{
		"closed": net.Conn.Close,
		"reset": func(conn net.Conn) error {
			return errors.Join(conn.(*net.TCPConn).SetLinger(0), conn.Close())
		},
		"a packet too long to read": func(conn net.Conn) error {
			_, err := conn.Write([]byte{0xff, 0xff})

			return err
		},
	} {
		stays, ends := sends(), sends()
		require.NoError(t, end(ends), what)
		left(1)
		sends(stays)

		require.NoError(t, end(stays), what)
		left(0)
		require.NoError(t, sends().Close())
		left(0)
	}

	require.NoError(t, session.Close())
	_, _, err = session.ReadFrom(make([]byte, 1500))
	assert.Error(t, err)
}

// sdpValue is the first value an SDP has for a key.
func sdpValue(t *testing.T, sdp, key string) string {
	t.Helper()

	_, rest, found := strings.Cut(sdp, "a="+key+":")
	require.True(t, found, key)
	rest, _, _ = strings.Cut(rest, "\r\n")

	return rest
}

// A phone that talks over TCP goes on over the same connection however many
// more its session opens, each with a check this server answers, and only so
// many of them stay open.
func TestVoiceTalkOverTCPGoesOnWhileItsSessionOpensMoreConnections(t *testing.T) {
	s := newVoiceScene(t)
	s.configure(func(cfg *configuration) { cfg.VoiceTalkTCP = true })
	dave, answer := tcpPhoneAnswer(t, s, sceneLinked)

	name, password := sdpValue(t, answer.SDP, "ice-ufrag"), sdpValue(t, answer.SDP, "ice-pwd")
	phone := sdpValue(t, dave.pc.LocalDescription().SDP, "ice-ufrag")

	// A check on a connection, and whether this server answers it.
	answered := func(conn net.Conn) bool {
		check, err := stun.Build(stun.TransactionID, stun.BindingRequest, stun.NewUsername(name+":"+phone),
			stun.RawAttribute{Type: stun.AttrICEControlling, Value: []byte{1, 2, 3, 4, 5, 6, 7, 8}},
			stun.RawAttribute{Type: stun.AttrPriority, Value: []byte{0x6e, 0, 0, 0xff}},
			stun.NewShortTermIntegrity(password), stun.Fingerprint)
		require.NoError(t, err)
		if _, err := conn.Write(voiceTCPFramed(check.Raw)); err != nil {
			return false
		}

		require.NoError(t, conn.SetReadDeadline(time.Now().Add(15*time.Second)))
		for {
			header := make([]byte, voiceTCPHeader)
			if _, err := io.ReadFull(conn, header); err != nil {
				require.NotErrorIs(t, err, os.ErrDeadlineExceeded, "answered or closed")

				return false
			}
			packet := &stun.Message{Raw: make([]byte, binary.BigEndian.Uint16(header))}
			if _, err := io.ReadFull(conn, packet.Raw); err != nil {
				return false
			}
			if packet.Decode() == nil && packet.Type == stun.BindingSuccess && packet.TransactionID == check.TransactionID {
				return true
			}
		}
	}

	var conns []net.Conn
	for range 40 {
		conn := voiceTCPDialFrom(t, s.port(), 1)
		require.True(t, answered(conn), "taken")
		conns = append(conns, conn)
	}
	for i, conn := range conns {
		assert.Equal(t, i >= 40-15, answered(conn), "the 15 newest are open beside the phone's own: %d", i)
	}

	dave.speak(5, 30)
	require.Eventually(t, func() bool { return len(s.relay.heardFrom(answer.Session)) >= 4 }, 5*time.Second, 5*time.Millisecond)
}

// A phone that talks over TCP keeps its connection, and another can still
// join, while the port holds as many unclaimed connections as it may.
func TestVoiceTalkOverTCPGoesOnBesideUnclaimedConnections(t *testing.T) {
	s := newVoiceScene(t)
	s.configure(func(cfg *configuration) { cfg.VoiceTalkTCP = true })
	port := s.port()

	fill := func() {
		first := voiceTCPDialFrom(t, port, 1)
		for i := range 300 {
			voiceTCPDialFrom(t, port, byte(1+i%6))
		}
		assert.True(t, closedWithin(t, first, voiceTCPFirstCheck/2), "for one more, before its time was up")
	}

	dave, daves := tcpPhoneAnswer(t, s, sceneLinked)
	fill()
	erin, erins := tcpPhoneAnswer(t, s, sceneLetIn)
	fill()

	dave.speak(5, 30)
	require.Eventually(t, func() bool { return len(s.relay.heardFrom(daves.Session)) >= 4 }, 5*time.Second, 5*time.Millisecond, "the phone that was there")
	erin.speak(5, 30)
	require.Eventually(t, func() bool { return len(s.relay.heardFrom(erins.Session)) >= 4 }, 5*time.Second, 5*time.Millisecond, "the phone that joined meanwhile")
}
