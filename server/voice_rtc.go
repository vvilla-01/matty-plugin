package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/logging"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/stun/v4"
	"github.com/pion/transport/v5/packetio"
	"github.com/pion/webrtc/v4"
)

// Phones' voice, over WebRTC, on one UDP port, and with Also take voice over
// TCP, on the TCP port of the same number too.
//
// A phone that joins voice opens one WebRTC connection to this server, audio
// only: one section it sends its microphone on, a few it receives on (one
// for each person it hears at once), and a data channel "voice" on which the
// server says who is talking and how the session stands. Every phone comes
// in on the same UDP port, which the admin opens in the firewall; the
// candidates this server gives a phone are the addresses the admin set (or
// the Site URL's host) on that port, and nothing else. With TCP on, it also
// gives them as passive TCP candidates on the TCP port, for a phone on a
// network that lets no UDP through (ICE-TCP, RFC 6544).
//
// Nothing is decoded here: the phone's Opus goes to its Mumble session
// (voice_talk.go) as it came, and the voice server's comes back as RTP.

const (
	// The port phones reach this server on, unless an admin says another.
	voiceTalkDefaultPort = 8445
	voiceTalkMinPort     = 1024
	voiceTalkMaxPort     = 65535

	// How often the addresses given to phones are looked up again.
	voiceTalkResolveEvery = 10 * time.Minute

	// How soon a listener that is down is first tried again.
	voiceTalkRetryFirst = 30 * time.Second

	// How long one look-up of an address may take.
	voiceTalkResolveWait = 5 * time.Second

	// How long this server's candidates may take to gather. With the one
	// port and no STUN server they are there at once.
	voiceTalkGatherWait = 5 * time.Second

	// A phone whose connection has been disconnected this long is gone.
	voicePhoneDisconnectedWait = 5 * time.Second

	// How long the data channel has to send its last message before the
	// connection closes.
	voicePhoneDrainWait = time.Second

	// How much of what the data channel was given to send the phone may not
	// have taken yet, over a thousand messages; a phone with more is gone.
	voicePhoneUnsentMost = 64 << 10

	// How long stopping talk waits for the phones' connections to close
	// before it closes the port under them.
	voiceTalkCloseWait = 2 * time.Second

	// On the TCP port: how many packets a phone's connection holds unread,
	// how much it holds unsent (some seconds of voice; past it packets are
	// dropped rather than held), how long a connection has to send its first
	// connection check, how long that check may be (as pion has it), and how
	// long pion keeps a connection whose session ended just as its check came
	// in.
	voiceTCPReadPackets  = 64
	voiceTCPWriteBuffer  = 64 << 10
	voiceTCPFirstCheck   = 5 * time.Second
	voiceTCPFirstPacket  = 512
	voiceTCPUnknownAlive = 10 * time.Second

	// Also on the TCP port: how many connections may be open that no phone
	// has claimed yet; how many one phone's session may have (a phone opens
	// one from each network it is on to each address it is given, and more
	// as it moves between networks); how long the port waits before it tries
	// again to take a connection it could not take, at first and at most; how
	// long that has to go on before the card says so; and how long after the
	// last try that failed the port works again (one that waits for a
	// connection has none that fails).
	voiceTCPUnclaimedMost  = 256
	voiceTCPSessionMost    = 16
	voiceTCPAcceptWaitLow  = 5 * time.Millisecond
	voiceTCPAcceptWaitHigh = time.Second
	voiceTCPTroubleAfter   = 10 * time.Second
	voiceTCPTroubleOver    = 5 * time.Second

	// The data channel the phone opens, and the one message type it sends
	// on it.
	voiceDataChannelLabel = "voice"
	voicePhoneBye         = "bye"

	// How many receive-only sections an offer may have.
	voiceMostReceiveSections = 8

	// How many candidates any one section of an offer may carry, of UDP and
	// of TCP each: a phone has a few addresses, and this server checks every
	// one it is given. A phone may repeat its candidates in every section, so
	// the limit is a section's, and the limit on sections bounds the whole.
	voiceMostCandidates = 16

	// How many of a phone's addresses this server takes for one connection:
	// every candidate its offer may carry, repeats counted, and as it moves
	// between networks, some more.
	voiceMostRemotes = 512

	// How many streams of sound and of reports one phone's connection may
	// have in all, one for each stream number (SSRC) either names: about six
	// for a phone, its microphone's and those of the tracks it hears people
	// on. And how many bytes each holds unread, some seconds of voice; past
	// that packets are dropped.
	voiceMostStreams  = 32
	voiceStreamUnread = 100_000

	// How long a data channel the phone should not have opened holds up
	// pion's next one while its connection closes.
	voicePhoneRefuseWait = 3 * time.Second

	// Opus as the phone and the voice server speak it.
	voiceOpusPayloadType = 111
)

// What a person or an admin reads.
const (
	voiceTalkNoAddressText = "Set the address phones reach this server at."
	voiceTalkPortRangeText = "The voice port must be between 1024 and 65535."
	voiceTalkClusterText   = "Talking from Matty works on a single Mattermost server only."
	voiceTalkBrokenText    = "Talking from Matty is not working on this server just now."
	voiceTalkStartingText  = "Talking from Matty is starting on this server. Try again in a moment."
	voiceBadOfferText      = "That voice connection is not one this server can answer."
	voicePeerFailedText    = "This server could not set up the voice connection. Try again in a moment."
)

// voiceTalkPortAllowed is whether a voice port is one talk opens: 1024 to
// 65535. A port below 1024 needs privileges a Mattermost server does not run
// with, so one set there is not replaced but leaves talk off, saying why.
func voiceTalkPortAllowed(port int) bool {
	return port >= voiceTalkMinPort && port <= voiceTalkMaxPort
}

// voiceTalkPortText is the voice port not opened, with the system's reason.
func voiceTalkPortText(port int, err error) string {
	why := "it is in use or not allowed"
	var opError *net.OpError
	if errors.As(err, &opError) && opError.Err != nil {
		why = opError.Err.Error()
	}

	return fmt.Sprintf("The voice port %d (UDP) could not be opened: %s.", port, why)
}

// voiceTalkTCPPortText is the voice port's TCP side not opened, with the
// system's reason.
func voiceTalkTCPPortText(port int, err error) string {
	why := "it is in use or not allowed"
	var opError *net.OpError
	if errors.As(err, &opError) && opError.Err != nil {
		why = opError.Err.Error()
	}

	return fmt.Sprintf("The voice port %d (TCP) could not be opened: %s.", port, why)
}

// voiceTalkTCPTroubleText is the voice port's TCP side open, but unable to
// take connections for a while now, with the system's reason.
func voiceTalkTCPTroubleText(port int, err error) string {
	var opError *net.OpError
	if errors.As(err, &opError) && opError.Err != nil {
		err = opError.Err
	}

	return fmt.Sprintf("The voice port %d (TCP) cannot take connections just now: %s.", port, err)
}

// voiceTalkUnresolvedText is a host name for phones that leads nowhere.
func voiceTalkUnresolvedText(name string) string {
	return `The address for phones "` + name + `" leads to no IPv4 address.`
}

// voiceTalkIPv6Text is an IPv6 address for phones, which are reached on IPv4.
func voiceTalkIPv6Text(address string) string {
	return `The address for phones "` + address + `" is an IPv6 address, and phones reach this server on IPv4 only.`
}

// voiceOpusCapability is the one codec voice registers, as the phone offers
// it.
var voiceOpusCapability = webrtc.RTPCodecCapability{
	MimeType:    webrtc.MimeTypeOpus,
	ClockRate:   48000,
	Channels:    2,
	SDPFmtpLine: "minptime=10;useinbandfec=1",
}

// voiceSilentLogs keeps pion's own logging out of the server log.
var voiceSilentLogs = &logging.DefaultLoggerFactory{Writer: io.Discard, DefaultLogLevel: logging.LogLevelDisabled}

// ---------------------------------------------------------------- the offer

// voiceOfferShape checks an offer as the contract has it: exactly one audio
// section the phone sends on, with Opus; one to eight audio sections it only
// receives on; one data channel section; nothing else; and at most
// voiceMostCandidates candidates in any one section, TCP ones counted apart
// from the rest. It is how many receive-only sections there are, or false.
func voiceOfferShape(offer string) (int, bool) {
	var description sdp.SessionDescription
	if description.UnmarshalString(offer) != nil {
		return 0, false
	}

	if !voiceCandidatesAllowed(description.Attributes) {
		return 0, false
	}
	send, receive, application := 0, 0, 0
	for _, media := range description.MediaDescriptions {
		if media.MediaName.Port.Value == 0 {
			return 0, false
		}
		if !voiceCandidatesAllowed(media.Attributes) {
			return 0, false
		}

		switch media.MediaName.Media {
		case "audio":
			switch voiceSectionDirection(media) {
			case "sendonly":
				if !voiceSectionHasOpus(media) {
					return 0, false
				}
				send++
			case "recvonly":
				receive++
			default:
				return 0, false
			}
		case "application":
			application++
		default:
			return 0, false
		}
	}

	if send != 1 || receive < 1 || receive > voiceMostReceiveSections || application != 1 {
		return 0, false
	}

	return receive, true
}

// voiceCandidateCount is how many candidates a list of attributes carries.
func voiceCandidateCount(attributes []sdp.Attribute) int {
	udp, tcp := voiceCandidateCounts(attributes)

	return udp + tcp
}

// voiceCandidateCounts is how many candidates a list of attributes carries:
// TCP ones, and the rest.
func voiceCandidateCounts(attributes []sdp.Attribute) (other, tcp int) {
	for _, attribute := range attributes {
		if attribute.Key != "candidate" {
			continue
		}
		if fields := strings.Fields(attribute.Value); len(fields) > 2 && strings.EqualFold(fields[2], "tcp") {
			tcp++
		} else {
			other++
		}
	}

	return other, tcp
}

// voiceCandidatesAllowed is whether a list of attributes carries no more than
// voiceMostCandidates candidates of TCP, and of the rest.
func voiceCandidatesAllowed(attributes []sdp.Attribute) bool {
	other, tcp := voiceCandidateCounts(attributes)

	return other <= voiceMostCandidates && tcp <= voiceMostCandidates
}

// voiceWithoutPassiveTCP is an offer without its passive TCP candidates: a
// phone's passive candidate asks this server to connect out to it, and this
// server never opens a TCP connection; it only takes the phone's. Each line
// is read without the carriage returns at its start, which pion's parser
// skips, and without the carriage returns and newline at its end.
func voiceWithoutPassiveTCP(offer string) string {
	lines := strings.SplitAfter(offer, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if !voicePassiveTCPCandidate(strings.TrimLeft(strings.TrimRight(line, "\r\n"), "\r")) {
			kept = append(kept, line)
		}
	}

	return strings.Join(kept, "")
}

// voiceOfferHasPassiveTCP is whether pion's parser still finds a passive TCP
// candidate in an offer, in the session or in any media section. An offer
// the parser cannot read has none here; pion refuses it itself.
func voiceOfferHasPassiveTCP(offer string) bool {
	var description sdp.SessionDescription
	if description.UnmarshalString(offer) != nil {
		return false
	}
	sections := [][]sdp.Attribute{description.Attributes}
	for _, media := range description.MediaDescriptions {
		sections = append(sections, media.Attributes)
	}
	for _, attributes := range sections {
		for _, attribute := range attributes {
			if attribute.IsICECandidate() && voicePassiveTCPValue(attribute.Value) {
				return true
			}
		}
	}

	return false
}

// voicePassiveTCPCandidate is whether an offer's line is a TCP candidate of
// the passive type, as pion reads it. A line pion cannot read is not one.
func voicePassiveTCPCandidate(line string) bool {
	value, found := strings.CutPrefix(line, "a=candidate:")

	return found && voicePassiveTCPValue(value)
}

// voicePassiveTCPValue is whether a candidate attribute's value is a TCP
// candidate of the passive type, as pion reads it.
func voicePassiveTCPValue(value string) bool {
	candidate, err := ice.UnmarshalCandidate(value)
	if err != nil {
		return false
	}

	return candidate.NetworkType().IsTCP() && candidate.TCPType() == ice.TCPTypePassive
}

// voiceRemoteAllowed is whether this server sends its connection checks to
// an address a phone gave: never to an unspecified, multicast or broadcast
// one. Loopback stays allowed: a phone in an emulator on this machine comes
// from 127.0.0.1.
func voiceRemoteAllowed(ip net.IP) bool {
	return !ip.IsUnspecified() && !ip.IsMulticast() && !ip.Equal(net.IPv4bcast)
}

// voiceSectionDirection is a media section's direction, sendrecv when it
// says none.
func voiceSectionDirection(media *sdp.MediaDescription) string {
	for _, attribute := range media.Attributes {
		switch attribute.Key {
		case "sendonly", "recvonly", "sendrecv", "inactive":
			return attribute.Key
		}
	}

	return "sendrecv"
}

// voiceSectionHasOpus is whether a section offers Opus at 48 kHz.
func voiceSectionHasOpus(media *sdp.MediaDescription) bool {
	for _, attribute := range media.Attributes {
		if attribute.Key != "rtpmap" {
			continue
		}
		fields := strings.Fields(attribute.Value)
		if len(fields) == 2 && strings.HasPrefix(strings.ToLower(fields[1]), "opus/48000") {
			return true
		}
	}

	return false
}

// ---------------------------------------------------------------- addresses

// voiceLookup is how a host name is looked up: the system's resolver, or a
// test's.
type voiceLookup func(ctx context.Context, host string) ([]net.IPAddr, error)

// resolveVoiceAddresses works out the IPv4 addresses phones are given: each
// line of the setting, an address or a host name, or with none the host of
// the Site URL. A line that leads nowhere, or is IPv6, is a problem and
// leaves the listener down; so is a Site URL whose host is this machine
// itself, since a phone cannot reach that.
func resolveVoiceAddresses(ctx context.Context, lines []string, siteURL string, lookup voiceLookup) ([]string, string) {
	if len(lines) == 0 {
		host := ""
		if parsed, err := url.Parse(strings.TrimSpace(siteURL)); err == nil {
			host = parsed.Hostname()
		}
		if host == "" {
			return nil, voiceTalkNoAddressText
		}

		addresses, problem := resolveVoiceAddress(ctx, host, lookup)
		if problem != "" {
			return nil, voiceTalkNoAddressText
		}
		addresses = slices.DeleteFunc(addresses, func(address string) bool { return net.ParseIP(address).IsLoopback() })
		if len(addresses) == 0 {
			return nil, voiceTalkNoAddressText
		}

		return addresses, ""
	}

	var all []string
	for _, line := range lines {
		addresses, problem := resolveVoiceAddress(ctx, line, lookup)
		if problem != "" {
			return nil, problem
		}
		for _, address := range addresses {
			if !slices.Contains(all, address) {
				all = append(all, address)
			}
		}
	}

	return all, ""
}

// resolveVoiceAddress is one line's IPv4 addresses, or why it has none.
func resolveVoiceAddress(ctx context.Context, line string, lookup voiceLookup) ([]string, string) {
	host := strings.Trim(strings.TrimSpace(line), "[]")

	if ip := net.ParseIP(host); ip != nil {
		if ip.To4() == nil {
			return nil, voiceTalkIPv6Text(line)
		}

		return []string{ip.To4().String()}, ""
	}

	ctx, cancel := context.WithTimeout(ctx, voiceTalkResolveWait)
	defer cancel()

	found, err := lookup(ctx, host)
	if err != nil {
		return nil, voiceTalkUnresolvedText(line)
	}

	var addresses []string
	for _, address := range found {
		if v4 := address.IP.To4(); v4 != nil && !slices.Contains(addresses, v4.String()) {
			addresses = append(addresses, v4.String())
		}
	}
	if len(addresses) == 0 {
		return nil, voiceTalkUnresolvedText(line)
	}

	return addresses, ""
}

// ---------------------------------------------------------------- the listener

// voiceListener is the one UDP port, and the TCP port of the same number
// while voice over TCP is on, and what answers phones on them.
type voiceListener struct {
	safely func(where string, f func()) bool

	// Told once why the open TCP port has not been able to take connections
	// for a while.
	troubled func(problem string)

	lock sync.Mutex

	// The port asked for and the socket on it, with pion's mux over it.
	port int
	conn *net.UDPConn
	mux  ice.UDPMux

	// Voice over TCP: whether it is wanted, the port and pion's mux on it
	// while it is open, why it is not, and the mux new phones are given.
	tcpWanted  bool
	tcpPort    int
	tcpMux     ice.TCPMux
	tcpProblem string
	servedTCP  ice.TCPMux

	// This start's DTLS certificate, made once and kept while the plugin
	// runs, and whether new phones are answered, with the addresses below.
	cert      *webrtc.Certificate
	serving   bool
	addresses []string

	// Why it is down, for the admins' card and alert: the port, the
	// addresses, or a cluster.
	problem string
	cluster bool

	// The phones' connections made on it, until each closes.
	peers map[*voicePhonePeer]struct{}
}

func newVoiceListener(safely func(string, func()) bool, troubled func(string)) *voiceListener {
	return &voiceListener{safely: safely, troubled: troubled, peers: map[*voicePhonePeer]struct{}{}}
}

// voiceListenerState is the listener as the card and the voice word see it:
// with voice over TCP wanted, whether new phones are given the TCP port and it
// takes their connections, or why not.
type voiceListenerState struct {
	up        bool
	port      int
	addresses []string
	problem   string
	cluster   bool

	tcpWanted  bool
	tcpUp      bool
	tcpProblem string
}

func (l *voiceListener) state() voiceListenerState {
	l.lock.Lock()
	defer l.lock.Unlock()

	state := voiceListenerState{
		up:         l.serving,
		port:       l.port,
		addresses:  slices.Clone(l.addresses),
		problem:    l.problem,
		cluster:    l.cluster,
		tcpWanted:  l.tcpWanted,
		tcpUp:      l.serving && l.tcpMux != nil && l.servedTCP == l.tcpMux,
		tcpProblem: l.tcpProblem,
	}
	if l.conn != nil {
		if address, ok := l.conn.LocalAddr().(*net.UDPAddr); ok {
			state.port = address.Port
		}
	}
	if mux, ok := l.tcpMux.(voiceTCPMux); ok {
		if err := mux.port.trouble(time.Now()); err != nil {
			state.tcpUp, state.tcpProblem = false, voiceTalkTCPTroubleText(l.tcpPort, err)
		}
	}

	return state
}

// open makes sure the socket is on the port: kept when it already is, else
// opened on every interface, loopback included, IPv4 only. A new port
// closes the old one first, which sends every phone on it into its wait.
func (l *voiceListener) open(port int) error {
	l.lock.Lock()
	if l.conn != nil && l.port == port {
		l.lock.Unlock()
		return nil
	}
	l.lock.Unlock()

	l.closeSocket(true)

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		return err
	}

	l.lock.Lock()
	defer l.lock.Unlock()

	if l.cert == nil {
		key, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if keyErr != nil {
			_ = conn.Close()
			return keyErr
		}
		cert, certErr := webrtc.GenerateCertificate(key)
		if certErr != nil {
			_ = conn.Close()
			return certErr
		}
		l.cert = cert
	}

	l.port = port
	l.conn = conn
	l.mux = webrtc.NewICEUDPMux(voiceSilentLogs.NewLogger("voice-udp"), conn)
	l.serving, l.servedTCP = false, nil
	l.addresses = nil

	return nil
}

// openTCP makes sure the TCP port of this number is open, for voice over
// TCP: kept when it already is, else opened on every interface, IPv4 only,
// with pion's ICE-TCP mux over it. One that cannot be opened is kept as a
// problem for the card, and returned; UDP goes on without it.
func (l *voiceListener) openTCP(port int) string {
	l.lock.Lock()
	l.tcpWanted = true
	if l.tcpMux != nil && l.tcpPort == port {
		l.lock.Unlock()
		return ""
	}
	l.lock.Unlock()

	l.closeTCP(true)

	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{Port: port})

	l.lock.Lock()
	defer l.lock.Unlock()

	if err != nil {
		l.tcpProblem = voiceTalkTCPPortText(port, err)
		return l.tcpProblem
	}

	l.tcpPort, l.tcpProblem = port, ""
	l.tcpMux = newVoiceTCPMux(listener, func(err error) {
		l.safely("telling that voice over TCP is down", func() { l.troubled(voiceTalkTCPTroubleText(port, err)) })
	})

	return ""
}

// closeTCP closes the TCP port, if it is open; with wanted false, voice over
// TCP is no longer wanted either. New phones are given UDP alone from the next
// serve on; a phone connected over TCP loses its connection and joins again.
func (l *voiceListener) closeTCP(wanted bool) {
	l.lock.Lock()
	mux := l.tcpMux
	l.tcpMux, l.tcpPort = nil, 0
	if !wanted {
		l.tcpWanted, l.tcpProblem = false, ""
	}
	l.lock.Unlock()

	if mux != nil {
		_ = mux.Close()
	}
}

// serve answers new phones on the open socket, and the TCP port while it is
// open, giving them these addresses. Phones already connected keep theirs.
// Each phone gets an API of its own (answer); the one made here only shows
// that pion takes the addresses.
func (l *voiceListener) serve(addresses []string) error {
	l.lock.Lock()
	defer l.lock.Unlock()

	if l.mux == nil {
		return errors.New("the voice port is not open")
	}
	if l.serving && slices.Equal(l.addresses, addresses) && l.servedTCP == l.tcpMux {
		l.problem = ""
		return nil
	}

	if _, err := newVoiceAPI(l.mux, l.tcpMux, addresses, &voicePhonePeer{}); err != nil {
		return err
	}

	l.serving, l.servedTCP, l.addresses, l.problem = true, l.tcpMux, slices.Clone(addresses), ""

	return nil
}

// down takes the listener down with a reason: the socket closed, every phone
// on it sent into its wait.
func (l *voiceListener) down(problem string, cluster bool) {
	l.closeSocket(true)
	l.closeTCP(false)

	l.lock.Lock()
	l.problem, l.cluster = problem, cluster
	l.lock.Unlock()
}

// shut closes the listener once the phones' connections have had a moment to
// close by themselves (their sessions ended, and told them why).
func (l *voiceListener) shut() {
	deadline := time.Now().Add(voiceTalkCloseWait)
	for l.peerCount() > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	l.closeSocket(true)
	l.closeTCP(false)

	l.lock.Lock()
	l.problem, l.cluster = "", false
	l.lock.Unlock()
}

// closeSocket closes the socket and its mux. With gone, every phone still on
// it is gone first: its session waits for it to join again.
func (l *voiceListener) closeSocket(gone bool) {
	l.lock.Lock()
	conn, mux := l.conn, l.mux
	l.conn, l.mux, l.serving, l.servedTCP, l.addresses = nil, nil, false, nil, nil
	peers := make([]*voicePhonePeer, 0, len(l.peers))
	for peer := range l.peers {
		peers = append(peers, peer)
	}
	l.lock.Unlock()

	if gone {
		for _, peer := range peers {
			peer.goneNow()
		}
	}

	if mux != nil {
		_ = mux.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
}

func (l *voiceListener) track(peer *voicePhonePeer) {
	l.lock.Lock()
	l.peers[peer] = struct{}{}
	l.lock.Unlock()
}

// peerCount is how many phones' connections are open on it.
func (l *voiceListener) peerCount() int {
	l.lock.Lock()
	defer l.lock.Unlock()

	return len(l.peers)
}

func (l *voiceListener) forget(peer *voicePhonePeer) {
	l.lock.Lock()
	delete(l.peers, peer)
	l.lock.Unlock()
}

// newVoiceAPI is pion as voice uses it for one phone: Opus alone, the audio
// level header extension, RTCP reports, on the one port (UDP, and TCP when tcp
// is given, taking connections and never opening one), IPv4 only, no mDNS,
// loopback included, every candidate given as the admin's addresses, only so
// many of the phone's taken, and none that this server should not send to
// (voicePhonePeer.remote), and only so many streams (voicePhonePeer.stream).
func newVoiceAPI(mux ice.UDPMux, tcp ice.TCPMux, addresses []string, phone *voicePhonePeer) (*webrtc.API, error) {
	media := &webrtc.MediaEngine{}
	if err := media.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: voiceOpusCapability, PayloadType: voiceOpusPayloadType}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	if err := media.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: sdp.AudioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}

	registry := &interceptor.Registry{}
	if err := webrtc.ConfigureRTCPReports(registry); err != nil {
		return nil, err
	}

	settings := webrtc.SettingEngine{LoggerFactory: voiceSilentLogs}
	settings.SetICEUDPMux(mux)
	networks := []webrtc.NetworkType{webrtc.NetworkTypeUDP4}
	if tcp != nil {
		settings.SetICETCPMux(tcp)
		settings.DisableActiveTCP(true)
		networks = append(networks, webrtc.NetworkTypeTCP4)
	}
	settings.SetNetworkTypes(networks)
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetRemoteIPFilter(phone.remote)
	settings.BufferFactory = phone.stream
	if err := settings.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
		External:        addresses,
		AsCandidateType: webrtc.ICECandidateTypeHost,
		Mode:            webrtc.ICEAddressRewriteReplace,
	}); err != nil {
		return nil, err
	}

	return webrtc.NewAPI(webrtc.WithMediaEngine(media), webrtc.WithInterceptorRegistry(registry), webrtc.WithSettingEngine(settings)), nil
}

// voiceTCPMux is pion's ICE-TCP mux with every phone's connection kept under
// one local address, whichever of this server's addresses it came in on.
// pion keys a connection by its ufrag and the local address it came in on,
// and gives one candidate for each local address; every local address here
// becomes the same candidates (the admin's addresses), so all but the first
// are dropped as repeats, with their connections, and a phone that comes in
// on another of them (behind a router, on the LAN address) would find none.
// Kept under one, every local address shares one connection, and a phone
// finds it whichever address it came in on.
//
// It also tells the port which sessions there are: a session's connection is
// asked for by its name (ICE's ufrag) before the answer that gives the phone
// that name is sent, and let go of when the session ends.
type voiceTCPMux struct {
	ice.TCPMux
	port *voiceTCPListener
}

func newVoiceTCPMux(listener net.Listener, troubled func(error)) voiceTCPMux {
	port := newVoiceTCPListener(listener, troubled)

	return voiceTCPMux{port: port, TCPMux: ice.NewTCPMuxDefault(ice.TCPMuxParams{
		Listener:                     port,
		Logger:                       voiceSilentLogs.NewLogger("voice-tcp"),
		ReadBufferSize:               voiceTCPReadPackets,
		WriteBufferSize:              voiceTCPWriteBuffer,
		FirstStunBindTimeout:         voiceTCPFirstCheck,
		AliveDurationForConnFromStun: voiceTCPUnknownAlive,
	})}
}

// voiceTCPLocal is the one local address voiceTCPMux keys connections under.
var voiceTCPLocal = net.IPv4zero

func (m voiceTCPMux) GetConnByUfrag(ufrag string, isIPv6 bool, _ net.IP) (net.PacketConn, error) {
	conn, err := m.TCPMux.GetConnByUfrag(ufrag, isIPv6, voiceTCPLocal)
	if err != nil {
		return nil, err
	}
	m.port.begin(ufrag)

	return voiceTCPSessionConn{conn}, nil
}

func (m voiceTCPMux) RemoveConnByUfrag(ufrag string) {
	m.port.end(ufrag)
	m.TCPMux.RemoveConnByUfrag(ufrag)
}

// voiceTCPSessionConn is what pion reads a session's packets from, whichever
// of its connections they come in on.
type voiceTCPSessionConn struct {
	net.PacketConn
}

// ReadFrom is the session's next packet. However one of its connections ends,
// that one ends alone, and the session is read on. pion's mux gives an error
// with an address for a connection, and one without for the session.
func (c voiceTCPSessionConn) ReadFrom(into []byte) (int, net.Addr, error) {
	for {
		n, from, err := c.PacketConn.ReadFrom(into)
		if err == nil || from == nil {
			return n, from, err
		}
	}
}

// voiceTCPListener hands pion's ICE-TCP mux each connection as come in on
// voiceTCPLocal, the port kept, and keeps the port working for as long as it
// is open, by these rules.
//
// The only error pion is handed is that the listener was closed; any other is
// waited out, and the port tries again. When no connection can be taken for a
// while, the port says so (trouble), and tells it once.
//
// Only so many connections that no phone has claimed are held. One more is
// taken, and closes the oldest of the address that holds the most of them. A
// phone claims its connection within a moment of opening it, and keeps its
// place until then while its address holds fewer than another does. One
// address has no limit of its own, for many phones may share it, behind the
// same router.
//
// A connection's first packet is a connection check that names a session there
// is now. Any other connection is closed before pion is handed anything of it
// (voiceTCPConn.Read).
//
// A session has only so many connections (join).
type voiceTCPListener struct {
	net.Listener

	closing sync.Once
	closed  chan struct{}

	// The connections no phone has claimed yet, the oldest first, and how
	// many of them each address holds.
	lock      sync.Mutex
	unclaimed []*voiceTCPConn
	held      map[string]int

	// The sessions there are now, by name.
	sessions map[string]*voiceTCPSession

	// The tries to take a connection that have failed in a row: when the
	// first and the last did, that one's error, and whether they have gone on
	// for so long that troubled was told.
	failing  time.Time
	failed   time.Time
	failure  error
	told     bool
	troubled func(error)
}

// voiceTCPSession is one phone's session on the TCP port.
type voiceTCPSession struct {
	// The connections that have named it, the oldest first, under the
	// listener's lock.
	conns []*voiceTCPConn

	// The one its voice goes over: the last that this server sent anything
	// but a connection check or its answer on, which pion does on no other.
	voice atomic.Pointer[voiceTCPConn]
}

func newVoiceTCPListener(listener net.Listener, troubled func(error)) *voiceTCPListener {
	return &voiceTCPListener{
		Listener: listener,
		closed:   make(chan struct{}),
		held:     map[string]int{},
		sessions: map[string]*voiceTCPSession{},
		troubled: troubled,
	}
}

// begin is a session there is from now on, by its name; end is one that is
// over.
func (l *voiceTCPListener) begin(name string) {
	l.lock.Lock()
	defer l.lock.Unlock()

	if l.sessions[name] == nil {
		l.sessions[name] = &voiceTCPSession{}
	}
}

func (l *voiceTCPListener) end(name string) {
	l.lock.Lock()
	defer l.lock.Unlock()

	delete(l.sessions, name)
}

// join puts a connection under the session it names, or is false when there
// is none. If that makes too many for the session, another of its own is
// closed: the oldest that nothing has been sent on yet, or else the oldest,
// but never the one its voice goes over.
func (l *voiceTCPListener) join(conn *voiceTCPConn, name string) bool {
	l.lock.Lock()
	session := l.sessions[name]
	if session == nil || conn.over {
		l.lock.Unlock()
		return false
	}

	var gone *voiceTCPConn
	if len(session.conns) >= voiceTCPSessionMost {
		voice := session.voice.Load()
		for _, other := range session.conns {
			if other != voice && (gone == nil || gone.claimed && !other.claimed) {
				gone = other
			}
		}
		l.leaveLocked(gone)
	}
	conn.session = session
	session.conns = append(session.conns, conn)
	l.lock.Unlock()

	if gone != nil {
		_ = gone.Close()
	}

	return true
}

// claimLocked takes a connection out of the unclaimed ones.
func (l *voiceTCPListener) claimLocked(conn *voiceTCPConn) {
	if conn.claimed {
		return
	}
	conn.claimed = true

	l.unclaimed = slices.DeleteFunc(l.unclaimed, func(other *voiceTCPConn) bool { return other == conn })
	if l.held[conn.from]--; l.held[conn.from] == 0 {
		delete(l.held, conn.from)
	}
}

// leaveLocked takes a connection that is over out of all it is counted in.
func (l *voiceTCPListener) leaveLocked(conn *voiceTCPConn) {
	conn.over = true
	l.claimLocked(conn)
	if conn.session != nil {
		conn.session.conns = slices.DeleteFunc(conn.session.conns, func(other *voiceTCPConn) bool { return other == conn })
	}
}

func (l *voiceTCPListener) Accept() (net.Conn, error) {
	wait := voiceTCPAcceptWaitLow
	for {
		conn, err := l.Listener.Accept()
		if err == nil {
			return l.admit(conn), nil
		}
		if errors.Is(err, net.ErrClosed) {
			return nil, err
		}
		l.fail(err, time.Now())

		select {
		case <-l.closed:
			return nil, net.ErrClosed
		case <-time.After(wait):
		}
		wait = min(2*wait, voiceTCPAcceptWaitHigh)
	}
}

// fail notes a try to take a connection that failed just now.
func (l *voiceTCPListener) fail(err error, now time.Time) {
	l.lock.Lock()
	if now.Sub(l.failed) > voiceTCPTroubleOver {
		l.failing, l.told = now, false
	}
	l.failed, l.failure = now, err
	tell := !l.told && now.Sub(l.failing) >= voiceTCPTroubleAfter
	l.told = l.told || tell
	l.lock.Unlock()

	if tell {
		l.troubled(err)
	}
}

// trouble is why the port takes no connections, once it has not been able to
// for voiceTCPTroubleAfter; nil while it can.
func (l *voiceTCPListener) trouble(now time.Time) error {
	l.lock.Lock()
	defer l.lock.Unlock()

	if !l.told || now.Sub(l.failed) > voiceTCPTroubleOver {
		return nil
	}

	return l.failure
}

// Close closes the port, and ends an Accept that is waiting to try again.
func (l *voiceTCPListener) Close() error {
	l.closing.Do(func() { close(l.closed) })

	return l.Listener.Close()
}

// admit counts a new connection as unclaimed, and if that makes too many,
// closes the oldest unclaimed one of the address that holds the most. The
// port works, then, whatever failed before.
func (l *voiceTCPListener) admit(conn net.Conn) *voiceTCPConn {
	from := conn.RemoteAddr().String()
	if host, _, err := net.SplitHostPort(from); err == nil {
		from = host
	}
	admitted := &voiceTCPConn{Conn: conn, listener: l, from: from}

	l.lock.Lock()
	l.failed, l.told = time.Time{}, false
	l.unclaimed = append(l.unclaimed, admitted)
	l.held[from]++

	var gone *voiceTCPConn
	if len(l.unclaimed) > voiceTCPUnclaimedMost {
		for _, other := range l.unclaimed {
			if gone == nil || l.held[other.from] > l.held[gone.from] {
				gone = other
			}
		}
		l.leaveLocked(gone)
	}
	l.lock.Unlock()

	if gone != nil {
		_ = gone.Close()
	}

	return admitted
}

// voiceTCPConn is one connection on the TCP port. It is claimed at the first
// thing this server writes on it, for only a phone's own connection writes,
// and only in answer to a connection check that carries the password this
// server gave that phone.
type voiceTCPConn struct {
	net.Conn

	listener *voiceTCPListener
	from     string
	claim    sync.Once

	// Whether it is claimed, or over, and so not among the unclaimed; whether
	// it is over; and the session it named, set once, before anything is sent
	// on it. All under the listener's lock.
	claimed bool
	over    bool
	session *voiceTCPSession

	// Whether the first packet has been read and names a session, and what
	// of it pion has not read yet. Only pion's one reader touches them.
	named bool
	first []byte
}

// errVoiceTCPNoSession is a connection whose first packet is not a check that
// names a session there is.
var errVoiceTCPNoSession = errors.New("no voice session has that name")

// Read hands on what comes in, from the first packet on, once that names a
// session there is. Until then it gives an error, at which pion closes the
// connection. pion sets how long the first packet may take.
func (c *voiceTCPConn) Read(into []byte) (int, error) {
	if !c.named {
		first, name, err := voiceTCPFirstName(c.Conn)
		if err != nil {
			return 0, err
		}
		if !c.listener.join(c, name) {
			return 0, errVoiceTCPNoSession
		}
		c.named, c.first = true, first
	}

	if len(c.first) > 0 {
		n := copy(into, c.first)
		c.first = c.first[n:]

		return n, nil
	}

	return c.Conn.Read(into)
}

// voiceTCPHeader is how many bytes come in front of each packet on a
// connection: its length (RFC 4571).
const voiceTCPHeader = 2

// voiceTCPFirstName reads a connection's first packet, with its length in
// front, and the session its check names: the part of the username before the
// colon, as the one who answers a check comes first there (RFC 8445, 7.2.2).
func voiceTCPFirstName(conn io.Reader) ([]byte, string, error) {
	packet := make([]byte, voiceTCPHeader+voiceTCPFirstPacket)
	if _, err := io.ReadFull(conn, packet[:voiceTCPHeader]); err != nil {
		return nil, "", err
	}
	length := int(binary.BigEndian.Uint16(packet))
	if length > voiceTCPFirstPacket {
		return nil, "", io.ErrShortBuffer
	}
	packet = packet[:voiceTCPHeader+length]
	if _, err := io.ReadFull(conn, packet[voiceTCPHeader:]); err != nil {
		return nil, "", err
	}

	check := &stun.Message{Raw: packet[voiceTCPHeader:]}
	if err := check.Decode(); err != nil {
		return nil, "", err
	}
	username, err := check.Get(stun.AttrUsername)
	if err != nil {
		return nil, "", err
	}
	name, _, _ := strings.Cut(string(username), ":")

	return packet, name, nil
}

func (c *voiceTCPConn) Write(packet []byte) (int, error) {
	c.claim.Do(func() {
		c.listener.lock.Lock()
		defer c.listener.lock.Unlock()

		c.listener.claimLocked(c)
	})
	if c.session != nil && len(packet) > voiceTCPHeader && !stun.IsMessage(packet[voiceTCPHeader:]) {
		c.session.voice.Store(c)
	}

	return c.Conn.Write(packet)
}

func (c *voiceTCPConn) Close() error {
	c.listener.lock.Lock()
	c.listener.leaveLocked(c)
	c.listener.lock.Unlock()

	return c.Conn.Close()
}

func (c *voiceTCPConn) LocalAddr() net.Addr {
	address, ok := c.Conn.LocalAddr().(*net.TCPAddr)
	if !ok {
		return c.Conn.LocalAddr()
	}

	return &net.TCPAddr{IP: voiceTCPLocal, Port: address.Port}
}

// answer makes a phone's connection for a session from its offer, already
// checked by voiceOfferShape, and returns it with the answer, which carries
// every candidate. receive is how many receive-only sections the offer has.
func (l *voiceListener) answer(ctx context.Context, offer string, receive int, session *voiceSession) (*voicePhonePeer, string, error) {
	l.lock.Lock()
	serving, cert := l.serving, l.cert
	mux, tcp, addresses := l.mux, l.servedTCP, l.addresses
	l.lock.Unlock()

	if !serving || cert == nil {
		return nil, "", voiceUnavailableRefusal(voiceTalkBrokenText, 0)
	}

	peer := &voicePhonePeer{listener: l, safely: l.safely, session: session, drainWait: voicePhoneDrainWait, closed: make(chan struct{})}
	api, err := newVoiceAPI(mux, tcp, addresses, peer)
	if err != nil {
		return nil, "", voiceUnavailableRefusal(voicePeerFailedText, 0)
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{Certificates: []webrtc.Certificate{*cert}})
	if err != nil {
		return nil, "", voiceUnavailableRefusal(voicePeerFailedText, 0)
	}

	peer.pc = pc
	l.track(peer)
	peer.wire()

	fail := func(refusal *voiceRefusal) (*voicePhonePeer, string, error) {
		peer.closeNow()
		return nil, "", refusal
	}

	// A passive TCP candidate still there after its lines are left out, where
	// pion's parser reads a line differently, refuses the offer.
	offer = voiceWithoutPassiveTCP(offer)
	if voiceOfferHasPassiveTCP(offer) {
		return fail(&voiceRefusal{Status: http.StatusBadRequest, Code: codeBadRequest, Sentence: voiceBadOfferText})
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return fail(&voiceRefusal{Status: http.StatusBadRequest, Code: codeBadRequest, Sentence: voiceBadOfferText})
	}

	// Each attaches to the next receive-only section, in the offer's order.
	for i := range min(voiceSlots, receive) {
		track, err := webrtc.NewTrackLocalStaticRTP(voiceOpusCapability, fmt.Sprintf("voice-%d", i), "voice")
		if err != nil {
			return fail(voiceUnavailableRefusal(voicePeerFailedText, 0))
		}
		sender, err := pc.AddTrack(track)
		if err != nil {
			return fail(voiceUnavailableRefusal(voicePeerFailedText, 0))
		}
		peer.tracks = append(peer.tracks, track)
		peer.senders = append(peer.senders, sender)
	}

	// The receive-only sections past the fourth are answered inactive.
	for _, transceiver := range pc.GetTransceivers() {
		if transceiver.Sender() == nil && transceiver.Direction() == webrtc.RTPTransceiverDirectionSendonly {
			if err := transceiver.Stop(); err != nil {
				return fail(voiceUnavailableRefusal(voicePeerFailedText, 0))
			}
		}
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(&voiceRefusal{Status: http.StatusBadRequest, Code: codeBadRequest, Sentence: voiceBadOfferText})
	}

	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return fail(voiceUnavailableRefusal(voicePeerFailedText, 0))
	}

	wait := time.NewTimer(voiceTalkGatherWait)
	defer wait.Stop()

	select {
	case <-gathered:
	case <-wait.C:
		return fail(voiceUnavailableRefusal(voicePeerFailedText, 0))
	case <-ctx.Done():
		return fail(voiceUnavailableRefusal(voicePeerFailedText, 0))
	}

	local := pc.LocalDescription()
	if local == nil {
		return fail(voiceUnavailableRefusal(voicePeerFailedText, 0))
	}

	for _, sender := range peer.senders {
		go l.safely("reading a phone's reports", func() { voiceDrainRTCP(sender) })
	}

	return peer, local.SDP, nil
}

// voiceDrainRTCP reads a sender's RTCP until it closes, so that its
// interceptors run.
func voiceDrainRTCP(sender *webrtc.RTPSender) {
	for {
		if _, _, err := sender.ReadRTCP(); err != nil {
			return
		}
	}
}

// ---------------------------------------------------------------- a phone

// voicePhonePeer is one phone's connection: its voice session's voicePeer.
type voicePhonePeer struct {
	listener *voiceListener
	pc       *webrtc.PeerConnection
	safely   func(where string, f func()) bool

	// Set while answering, before anything reads them.
	session *voiceSession
	tracks  []*webrtc.TrackLocalStaticRTP
	senders []*webrtc.RTPSender

	// How many of the phone's addresses have been taken or turned down for
	// their number (remote), and how many streams pion has made for the
	// connection (stream).
	remotes atomic.Int64
	streams atomic.Int64

	// How long close waits for the data channel: voicePhoneDrainWait, or a
	// test's.
	drainWait time.Duration

	lock         sync.Mutex
	channel      *webrtc.DataChannel
	channels     int
	open         bool
	gone         bool
	misused      bool
	reached      bool
	disconnected *time.Timer

	closeOnce sync.Once

	// Closed once the connection is.
	closed chan struct{}
}

// wire sets the connection's callbacks, each in safely. None of them closes
// the connection: that is always done on a goroutine of its own.
func (p *voicePhonePeer) wire() {
	p.pc.OnTrack(func(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
		p.safely("a phone's microphone", func() { p.readMicrophone(track, receiver) })
	})

	p.pc.OnDataChannel(func(channel *webrtc.DataChannel) {
		p.safely("a phone's data channel", func() {
			p.lock.Lock()
			p.channels++
			taken := p.channel == nil && channel.Label() == voiceDataChannelLabel
			if taken {
				p.channel = channel
			}
			p.lock.Unlock()

			if !taken {
				p.refuseChannel()
				return
			}

			channel.OnOpen(func() {
				p.safely("a phone's data channel opening", func() {
					p.lock.Lock()
					p.open = p.channel == channel
					p.lock.Unlock()

					go p.safely("greeting a phone", func() { p.session.greet(p) })
				})
			})
			// The one message a phone sends: "bye", as it leaves. pion
			// hands a channel's messages over in order, and its closing
			// after them, so a bye is taken before the channel closes.
			channel.OnMessage(func(message webrtc.DataChannelMessage) {
				p.safely("a phone's message", func() {
					p.lock.Lock()
					current := p.channel == channel
					p.lock.Unlock()

					if current && voicePhoneSaidBye(message) {
						p.session.bye(p)
					}
				})
			})
			// A phone closes the channel only by closing the connection,
			// so a channel that closes is the phone gone, at once rather
			// than once its connection times out.
			channel.OnClose(func() {
				p.safely("a phone's data channel closing", func() {
					p.lock.Lock()
					current := p.channel == channel
					if current {
						p.open = false
					}
					p.lock.Unlock()

					if current {
						p.goneNow()
					}
				})
			})
		})
	})

	p.pc.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		p.safely("a phone's connection state", func() {
			switch state {
			case webrtc.ICEConnectionStateDisconnected:
				p.lock.Lock()
				if p.disconnected == nil && !p.gone {
					p.disconnected = time.AfterFunc(voicePhoneDisconnectedWait, func() {
						p.safely("a phone gone quiet", p.goneNow)
					})
				}
				p.lock.Unlock()
			case webrtc.ICEConnectionStateConnected, webrtc.ICEConnectionStateCompleted, webrtc.ICEConnectionStateChecking:
				p.lock.Lock()
				if p.disconnected != nil {
					p.disconnected.Stop()
					p.disconnected = nil
				}
				first := state != webrtc.ICEConnectionStateChecking && !p.reached
				if first {
					p.reached = true
				}
				p.lock.Unlock()

				if first {
					go p.safely("a phone's voice connection up", func() { p.session.peerConnected(p) })
				}
			case webrtc.ICEConnectionStateFailed, webrtc.ICEConnectionStateClosed:
				p.goneNow()
			}
		})
	})

	p.pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		p.safely("a phone's connection state", func() {
			if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
				p.goneNow()
			}
		})
	})
}

// refuseChannel ends a connection whose phone opened a data channel it should
// not have: a second one, or one not named "voice". Each costs pion a reader
// and its buffer, and a phone has no use for more than the one. It returns
// once the connection has closed, or after voicePhoneRefuseWait, and pion
// takes no further channel from the phone until it returns, so that no more
// than two are ever made.
func (p *voicePhonePeer) refuseChannel() {
	p.endMisused()

	wait := time.NewTimer(voicePhoneRefuseWait)
	defer wait.Stop()

	select {
	case <-p.closed:
	case <-wait.C:
	}
}

// endMisused ends the connection of a phone that misused it, at once: its
// session waits for it as for any that goes, and a close that is under way or
// comes first waits for none of its messages either.
func (p *voicePhonePeer) endMisused() {
	p.lock.Lock()
	p.misused = true
	p.lock.Unlock()

	p.goneNow()
	go p.safely("closing a phone's voice connection", p.closeNow)
}

// remote is whether an address of the phone's is taken: one this server sends
// to (voiceRemoteAllowed), and no more than voiceMostRemotes for the
// connection. pion asks for each candidate of the offer, and for a connection
// check from an address it does not hold, before it does anything with either.
// The addresses taken go on as they are when one more is not.
func (p *voicePhonePeer) remote(ip net.IP) bool {
	return voiceRemoteAllowed(ip) && p.remotes.Add(1) <= voiceMostRemotes
}

// stream is where pion keeps what has come in on one of the connection's
// streams of sound or of reports until it is read. pion asks for one the first
// time the phone names a stream number, and keeps it for as long as the
// connection lasts. A phone has only so many: one more is closed, so that it
// holds nothing, and ends the connection, on a goroutine of its own, as pion
// asks with the lock on its streams held.
func (p *voicePhonePeer) stream(packetio.BufferPacketType, uint32) io.ReadWriteCloser {
	stream := voiceStream{packetio.NewBuffer()}
	stream.SetLimitSize(voiceStreamUnread)

	made := p.streams.Add(1)
	if made > voiceMostStreams {
		_ = stream.Close()
	}
	if made == voiceMostStreams+1 {
		p.endMisused()
	}

	return stream
}

// voiceStream is pion's packet buffer as its streams use it, each packet with
// what pion has noted about it.
type voiceStream struct {
	*packetio.Buffer
}

func (s voiceStream) Read(into []byte) (int, error) {
	n, _, err := s.Buffer.Read(into, nil)

	return n, err
}

func (s voiceStream) Write(packet []byte) (int, error) {
	return s.Buffer.Write(packet, nil)
}

func (s voiceStream) ReadWithAttributes(into []byte, attributes packetio.Attributes) (int, packetio.Attributes, error) {
	return s.Buffer.Read(into, attributes)
}

func (s voiceStream) WriteWithAttributes(packet []byte, attributes packetio.Attributes) (int, error) {
	return s.Buffer.Write(packet, attributes)
}

// readMicrophone reads the phone's microphone track, with each packet's
// audio level, and hands it to the session.
func (p *voicePhonePeer) readMicrophone(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
	if track.Kind() != webrtc.RTPCodecTypeAudio {
		return
	}

	go p.safely("reading a phone's reports", func() {
		for {
			if _, _, err := receiver.ReadRTCP(); err != nil {
				return
			}
		}
	})

	levelID := uint8(0)
	for _, extension := range receiver.GetParameters().HeaderExtensions {
		if extension.URI == sdp.AudioLevelURI && extension.ID > 0 && extension.ID < 256 {
			levelID = uint8(extension.ID)
		}
	}

	for {
		packet, _, err := track.ReadRTP()
		if err != nil {
			return
		}

		level := uint8(voiceLevelUnknown)
		if levelID != 0 {
			if raw := packet.GetExtension(levelID); raw != nil {
				var audio rtp.AudioLevelExtension
				if audio.Unmarshal(raw) == nil {
					level = audio.Level
				}
			}
		}

		p.session.fromPhone(p, packet.Timestamp, packet.Payload, level)
	}
}

// goneNow is the phone gone: its session starts waiting for it, once.
func (p *voicePhonePeer) goneNow() {
	p.lock.Lock()
	if p.gone {
		p.lock.Unlock()
		return
	}
	p.gone = true
	if p.disconnected != nil {
		p.disconnected.Stop()
		p.disconnected = nil
	}
	p.lock.Unlock()

	go p.safely("a phone's voice connection gone", func() { p.session.peerGone(p) })
}

func (p *voicePhonePeer) slots() int { return len(p.tracks) }

// connected is whether the connection has come up at any time.
func (p *voicePhonePeer) connected() bool {
	p.lock.Lock()
	defer p.lock.Unlock()

	return p.reached
}

// voicePhoneByeMost is the longest message read as a bye; anything longer,
// or anything else, is not one, and nothing else a phone sends does anything.
const voicePhoneByeMost = 256

// voicePhoneSaidBye is whether a data channel message is the phone's
// {"type":"bye"}.
func voicePhoneSaidBye(message webrtc.DataChannelMessage) bool {
	if !message.IsString || len(message.Data) > voicePhoneByeMost {
		return false
	}

	var said struct {
		Type string `json:"type"`
	}

	return json.Unmarshal(message.Data, &said) == nil && said.Type == voicePhoneBye
}

func (p *voicePhonePeer) isGone() bool {
	p.lock.Lock()
	defer p.lock.Unlock()

	return p.gone
}

func (p *voicePhonePeer) isMisused() bool {
	p.lock.Lock()
	defer p.lock.Unlock()

	return p.misused
}

func (p *voicePhonePeer) writeSlot(slot int, packet *rtp.Packet) error {
	if slot < 0 || slot >= len(p.tracks) {
		return errors.New("no such voice track")
	}

	return p.tracks[slot].WriteRTP(packet)
}

// signal sends one message on the data channel, or drops it while the
// channel is not open: the session greets the phone with its state again
// when it opens. A phone that has not taken what it was sent before
// (voicePhoneUnsentMost) is gone, and is sent no more.
func (p *voicePhonePeer) signal(message any) {
	encoded, err := json.Marshal(message)
	if err != nil {
		return
	}

	p.lock.Lock()
	channel, open := p.channel, p.open
	p.lock.Unlock()

	if channel == nil || !open {
		return
	}
	if channel.BufferedAmount() > voicePhoneUnsentMost {
		p.goneNow()
		return
	}
	_ = channel.SendText(string(encoded))
}

// close waits for the data channel to send what it holds, a second at most,
// and not once the phone has misused the connection, then closes the
// connection. It is called on a goroutine of its own.
func (p *voicePhonePeer) close() {
	p.closeOnce.Do(func() {
		p.lock.Lock()
		channel, open := p.channel, p.open
		p.gone = true
		p.lock.Unlock()

		if channel != nil && open {
			deadline := time.Now().Add(p.drainWait)
			for channel.BufferedAmount() > 0 && !p.isMisused() && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
		}

		p.shutdown()
	})
}

// closeNow closes a connection at once, with nothing to send first: one that
// never reached its session, or one its phone misused.
func (p *voicePhonePeer) closeNow() {
	p.closeOnce.Do(func() {
		p.lock.Lock()
		p.gone = true
		p.lock.Unlock()

		p.shutdown()
	})
}

func (p *voicePhonePeer) shutdown() {
	p.lock.Lock()
	if p.disconnected != nil {
		p.disconnected.Stop()
		p.disconnected = nil
	}
	p.lock.Unlock()

	_ = p.pc.Close()
	p.listener.forget(p)
	close(p.closed)
}
