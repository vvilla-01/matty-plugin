package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	"github.com/stretchr/testify/require"
)

// viewerOffer is a viewer's offer as both clients make one (the web panel's
// whep.ts and Matty's WhepPlayer): audio, then video, each to receive only.
// Cut down to the lines the relay reads; Broadcast Box is a fake in every
// test that sends it.
const viewerOffer = "v=0\r\n" +
	"o=- 4611731400430051336 2 IN IP4 127.0.0.1\r\n" +
	"s=-\r\n" +
	"t=0 0\r\n" +
	"a=group:BUNDLE 0 1\r\n" +
	"m=audio 9 UDP/TLS/RTP/SAVPF 111\r\n" +
	"c=IN IP4 0.0.0.0\r\n" +
	"a=mid:0\r\n" +
	"a=recvonly\r\n" +
	"a=rtpmap:111 opus/48000/2\r\n" +
	"m=video 9 UDP/TLS/RTP/SAVPF 96\r\n" +
	"c=IN IP4 0.0.0.0\r\n" +
	"a=mid:1\r\n" +
	"a=recvonly\r\n" +
	"a=rtpmap:96 H264/90000\r\n"

// The offers the clients really send, as their WebRTC stacks write them
// (written out by hand from what each one makes, the ICE and DTLS values
// made up): Matty's, made by libwebrtc for WhepPlayer.kt, and the web panel's
// (whep.ts) as Chrome and as Firefox word it. Each asks for audio, then
// video, each to receive only, and the panel's carries the stereo=1 it adds.
const (
	mattyOffer = "v=0\r\n" +
		"o=- 8429112634092752811 2 IN IP4 127.0.0.1\r\n" +
		"s=-\r\n" +
		"t=0 0\r\n" +
		"a=group:BUNDLE 0 1\r\n" +
		"a=extmap-allow-mixed\r\n" +
		"a=msid-semantic: WMS\r\n" +
		"m=audio 9 UDP/TLS/RTP/SAVPF 111 63 9 102 0 8 13 110 126\r\n" +
		"c=IN IP4 0.0.0.0\r\n" +
		"a=rtcp:9 IN IP4 0.0.0.0\r\n" +
		"a=ice-ufrag:Qx3b\r\n" +
		"a=ice-pwd:0cX1vB7m2xYqL4sR9tE6uP8w\r\n" +
		"a=ice-options:trickle renomination\r\n" +
		"a=fingerprint:sha-256 4A:1F:8C:22:9B:E0:7D:51:3C:AA:16:F4:08:6E:B2:95:D3:47:0A:C9:5E:21:7F:88:B6:03:E4:9D:52:1A:C7:60\r\n" +
		"a=setup:actpass\r\n" +
		"a=mid:0\r\n" +
		"a=extmap:1 urn:ietf:params:rtp-hdrext:ssrc-audio-level\r\n" +
		"a=extmap:2 http://www.webrtc.org/experiments/rtp-hdrext/abs-send-time\r\n" +
		"a=extmap:3 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01\r\n" +
		"a=extmap:4 urn:ietf:params:rtp-hdrext:sdes:mid\r\n" +
		"a=recvonly\r\n" +
		"a=rtcp-mux\r\n" +
		"a=rtpmap:111 opus/48000/2\r\n" +
		"a=rtcp-fb:111 transport-cc\r\n" +
		"a=fmtp:111 minptime=10;useinbandfec=1;stereo=1\r\n" +
		"a=rtpmap:63 red/48000/2\r\n" +
		"a=fmtp:63 111/111\r\n" +
		"a=rtpmap:9 G722/8000\r\n" +
		"a=rtpmap:102 ILBC/8000\r\n" +
		"a=rtpmap:0 PCMU/8000\r\n" +
		"a=rtpmap:8 PCMA/8000\r\n" +
		"a=rtpmap:13 CN/8000\r\n" +
		"a=rtpmap:110 telephone-event/48000\r\n" +
		"a=rtpmap:126 telephone-event/8000\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 96 97 98 99 35 36 100 101 127\r\n" +
		"c=IN IP4 0.0.0.0\r\n" +
		"a=rtcp:9 IN IP4 0.0.0.0\r\n" +
		"a=ice-ufrag:Qx3b\r\n" +
		"a=ice-pwd:0cX1vB7m2xYqL4sR9tE6uP8w\r\n" +
		"a=ice-options:trickle renomination\r\n" +
		"a=fingerprint:sha-256 4A:1F:8C:22:9B:E0:7D:51:3C:AA:16:F4:08:6E:B2:95:D3:47:0A:C9:5E:21:7F:88:B6:03:E4:9D:52:1A:C7:60\r\n" +
		"a=setup:actpass\r\n" +
		"a=mid:1\r\n" +
		"a=extmap:14 urn:ietf:params:rtp-hdrext:toffset\r\n" +
		"a=extmap:2 http://www.webrtc.org/experiments/rtp-hdrext/abs-send-time\r\n" +
		"a=extmap:13 urn:3gpp:video-orientation\r\n" +
		"a=extmap:3 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01\r\n" +
		"a=extmap:4 urn:ietf:params:rtp-hdrext:sdes:mid\r\n" +
		"a=recvonly\r\n" +
		"a=rtcp-mux\r\n" +
		"a=rtcp-rsize\r\n" +
		"a=rtpmap:96 VP8/90000\r\n" +
		"a=rtcp-fb:96 goog-remb\r\n" +
		"a=rtcp-fb:96 transport-cc\r\n" +
		"a=rtcp-fb:96 ccm fir\r\n" +
		"a=rtcp-fb:96 nack\r\n" +
		"a=rtcp-fb:96 nack pli\r\n" +
		"a=rtpmap:97 rtx/90000\r\n" +
		"a=fmtp:97 apt=96\r\n" +
		"a=rtpmap:98 VP9/90000\r\n" +
		"a=fmtp:98 profile-id=0\r\n" +
		"a=rtpmap:99 rtx/90000\r\n" +
		"a=fmtp:99 apt=98\r\n" +
		"a=rtpmap:35 AV1/90000\r\n" +
		"a=rtpmap:36 rtx/90000\r\n" +
		"a=fmtp:36 apt=35\r\n" +
		"a=rtpmap:100 H264/90000\r\n" +
		"a=fmtp:100 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f\r\n" +
		"a=rtpmap:101 rtx/90000\r\n" +
		"a=fmtp:101 apt=100\r\n" +
		"a=rtpmap:127 ulpfec/90000\r\n"

	chromeOffer = "v=0\r\n" +
		"o=- 2928406181207394812 2 IN IP4 127.0.0.1\r\n" +
		"s=-\r\n" +
		"t=0 0\r\n" +
		"a=group:BUNDLE 0 1\r\n" +
		"a=extmap-allow-mixed\r\n" +
		"a=msid-semantic: WMS\r\n" +
		"m=audio 9 UDP/TLS/RTP/SAVPF 111 63 9 0 8 13 110 126\r\n" +
		"c=IN IP4 0.0.0.0\r\n" +
		"a=rtcp:9 IN IP4 0.0.0.0\r\n" +
		"a=ice-ufrag:pT9e\r\n" +
		"a=ice-pwd:Hn2kW5vQz8rY1mC4xJ7aL0sD\r\n" +
		"a=ice-options:trickle\r\n" +
		"a=fingerprint:sha-256 0B:93:C4:7E:1A:58:F2:6D:A0:3B:E9:44:7C:12:85:DF:6A:B1:0E:39:C7:52:8F:24:E6:9A:31:7D:B8:05:4C:F0\r\n" +
		"a=setup:actpass\r\n" +
		"a=mid:0\r\n" +
		"a=extmap:1 urn:ietf:params:rtp-hdrext:ssrc-audio-level\r\n" +
		"a=extmap:2 http://www.webrtc.org/experiments/rtp-hdrext/abs-send-time\r\n" +
		"a=extmap:3 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01\r\n" +
		"a=extmap:4 urn:ietf:params:rtp-hdrext:sdes:mid\r\n" +
		"a=recvonly\r\n" +
		"a=rtcp-mux\r\n" +
		"a=rtcp-rsize\r\n" +
		"a=rtpmap:111 opus/48000/2\r\n" +
		"a=rtcp-fb:111 transport-cc\r\n" +
		"a=fmtp:111 minptime=10;useinbandfec=1;stereo=1\r\n" +
		"a=rtpmap:63 red/48000/2\r\n" +
		"a=fmtp:63 111/111\r\n" +
		"a=rtpmap:9 G722/8000\r\n" +
		"a=rtpmap:0 PCMU/8000\r\n" +
		"a=rtpmap:8 PCMA/8000\r\n" +
		"a=rtpmap:13 CN/8000\r\n" +
		"a=rtpmap:110 telephone-event/48000\r\n" +
		"a=rtpmap:126 telephone-event/8000\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 96 97 103 104 107 108 109 114 115 116 117 118 39 40 45 46 98 99 100 101 119 120 49 50 123 124 125\r\n" +
		"c=IN IP4 0.0.0.0\r\n" +
		"a=rtcp:9 IN IP4 0.0.0.0\r\n" +
		"a=ice-ufrag:pT9e\r\n" +
		"a=ice-pwd:Hn2kW5vQz8rY1mC4xJ7aL0sD\r\n" +
		"a=ice-options:trickle\r\n" +
		"a=fingerprint:sha-256 0B:93:C4:7E:1A:58:F2:6D:A0:3B:E9:44:7C:12:85:DF:6A:B1:0E:39:C7:52:8F:24:E6:9A:31:7D:B8:05:4C:F0\r\n" +
		"a=setup:actpass\r\n" +
		"a=mid:1\r\n" +
		"a=extmap:14 urn:ietf:params:rtp-hdrext:toffset\r\n" +
		"a=extmap:2 http://www.webrtc.org/experiments/rtp-hdrext/abs-send-time\r\n" +
		"a=extmap:13 urn:3gpp:video-orientation\r\n" +
		"a=extmap:3 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01\r\n" +
		"a=extmap:5 http://www.webrtc.org/experiments/rtp-hdrext/playout-delay\r\n" +
		"a=extmap:6 http://www.webrtc.org/experiments/rtp-hdrext/video-content-type\r\n" +
		"a=extmap:7 http://www.webrtc.org/experiments/rtp-hdrext/video-timing\r\n" +
		"a=extmap:8 http://www.webrtc.org/experiments/rtp-hdrext/color-space\r\n" +
		"a=extmap:4 urn:ietf:params:rtp-hdrext:sdes:mid\r\n" +
		"a=extmap:10 urn:ietf:params:rtp-hdrext:sdes:rtp-stream-id\r\n" +
		"a=extmap:11 urn:ietf:params:rtp-hdrext:sdes:repaired-rtp-stream-id\r\n" +
		"a=recvonly\r\n" +
		"a=rtcp-mux\r\n" +
		"a=rtcp-rsize\r\n" +
		"a=rtpmap:96 VP8/90000\r\n" +
		"a=rtcp-fb:96 goog-remb\r\n" +
		"a=rtcp-fb:96 transport-cc\r\n" +
		"a=rtcp-fb:96 ccm fir\r\n" +
		"a=rtcp-fb:96 nack\r\n" +
		"a=rtcp-fb:96 nack pli\r\n" +
		"a=rtpmap:97 rtx/90000\r\n" +
		"a=fmtp:97 apt=96\r\n" +
		"a=rtpmap:103 H264/90000\r\n" +
		"a=rtcp-fb:103 goog-remb\r\n" +
		"a=rtcp-fb:103 transport-cc\r\n" +
		"a=rtcp-fb:103 ccm fir\r\n" +
		"a=rtcp-fb:103 nack\r\n" +
		"a=rtcp-fb:103 nack pli\r\n" +
		"a=fmtp:103 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f\r\n" +
		"a=rtpmap:104 rtx/90000\r\n" +
		"a=fmtp:104 apt=103\r\n" +
		"a=rtpmap:107 H264/90000\r\n" +
		"a=fmtp:107 level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=42001f\r\n" +
		"a=rtpmap:108 rtx/90000\r\n" +
		"a=fmtp:108 apt=107\r\n" +
		"a=rtpmap:109 H264/90000\r\n" +
		"a=fmtp:109 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f\r\n" +
		"a=rtpmap:114 rtx/90000\r\n" +
		"a=fmtp:114 apt=109\r\n" +
		"a=rtpmap:115 H264/90000\r\n" +
		"a=fmtp:115 level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=42e01f\r\n" +
		"a=rtpmap:116 rtx/90000\r\n" +
		"a=fmtp:116 apt=115\r\n" +
		"a=rtpmap:117 H264/90000\r\n" +
		"a=fmtp:117 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=4d001f\r\n" +
		"a=rtpmap:118 rtx/90000\r\n" +
		"a=fmtp:118 apt=117\r\n" +
		"a=rtpmap:39 H264/90000\r\n" +
		"a=fmtp:39 level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=4d001f\r\n" +
		"a=rtpmap:40 rtx/90000\r\n" +
		"a=fmtp:40 apt=39\r\n" +
		"a=rtpmap:45 AV1/90000\r\n" +
		"a=fmtp:45 level-idx=5;profile=0;tier=0\r\n" +
		"a=rtpmap:46 rtx/90000\r\n" +
		"a=fmtp:46 apt=45\r\n" +
		"a=rtpmap:98 VP9/90000\r\n" +
		"a=fmtp:98 profile-id=0\r\n" +
		"a=rtpmap:99 rtx/90000\r\n" +
		"a=fmtp:99 apt=98\r\n" +
		"a=rtpmap:100 VP9/90000\r\n" +
		"a=fmtp:100 profile-id=2\r\n" +
		"a=rtpmap:101 rtx/90000\r\n" +
		"a=fmtp:101 apt=100\r\n" +
		"a=rtpmap:119 H264/90000\r\n" +
		"a=fmtp:119 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64001f\r\n" +
		"a=rtpmap:120 rtx/90000\r\n" +
		"a=fmtp:120 apt=119\r\n" +
		"a=rtpmap:49 H265/90000\r\n" +
		"a=fmtp:49 level-id=93;profile-id=1;tier-flag=0;tx-mode=SRST\r\n" +
		"a=rtpmap:50 rtx/90000\r\n" +
		"a=fmtp:50 apt=49\r\n" +
		"a=rtpmap:123 red/90000\r\n" +
		"a=rtpmap:124 rtx/90000\r\n" +
		"a=fmtp:124 apt=123\r\n" +
		"a=rtpmap:125 ulpfec/90000\r\n"

	firefoxOffer = "v=0\r\n" +
		"o=mozilla...THIS_IS_SDPARTA-133.0 5318405837761948224 0 IN IP4 0.0.0.0\r\n" +
		"s=-\r\n" +
		"t=0 0\r\n" +
		"a=fingerprint:sha-256 C2:7A:19:E5:03:B8:4F:6D:92:0C:AE:31:57:F8:2B:D4:66:19:8E:A3:05:CB:72:4D:E0:9F:38:B1:16:5A:C3:2E\r\n" +
		"a=group:BUNDLE 0 1\r\n" +
		"a=ice-options:trickle\r\n" +
		"a=msid-semantic:WMS *\r\n" +
		"m=audio 9 UDP/TLS/RTP/SAVPF 109 9 0 8 101\r\n" +
		"c=IN IP4 0.0.0.0\r\n" +
		"a=recvonly\r\n" +
		"a=extmap:1 urn:ietf:params:rtp-hdrext:ssrc-audio-level\r\n" +
		"a=extmap:2/recvonly urn:ietf:params:rtp-hdrext:csrc-audio-level\r\n" +
		"a=extmap:3 urn:ietf:params:rtp-hdrext:sdes:mid\r\n" +
		"a=fmtp:109 maxplaybackrate=48000;stereo=1;useinbandfec=1\r\n" +
		"a=fmtp:101 0-15\r\n" +
		"a=ice-pwd:6f0c2b9e41d87a35c0e9f1b24d6a7c88\r\n" +
		"a=ice-ufrag:3b9d1f2e\r\n" +
		"a=mid:0\r\n" +
		"a=rtcp-mux\r\n" +
		"a=rtpmap:109 opus/48000/2\r\n" +
		"a=rtpmap:9 G722/8000/1\r\n" +
		"a=rtpmap:0 PCMU/8000\r\n" +
		"a=rtpmap:8 PCMA/8000\r\n" +
		"a=rtpmap:101 telephone-event/8000/1\r\n" +
		"a=setup:actpass\r\n" +
		"a=ssrc:2143360547 cname:{6e1b0f3a-2c7d-4b8e-9a51-0d3f7c2e8b14}\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 120 124 121 125 126 127 97 98 105 106 123 122 119\r\n" +
		"c=IN IP4 0.0.0.0\r\n" +
		"a=recvonly\r\n" +
		"a=extmap:3 urn:ietf:params:rtp-hdrext:sdes:mid\r\n" +
		"a=extmap:4 http://www.webrtc.org/experiments/rtp-hdrext/abs-send-time\r\n" +
		"a=extmap:5 urn:ietf:params:rtp-hdrext:toffset\r\n" +
		"a=extmap:6/recvonly http://www.webrtc.org/experiments/rtp-hdrext/playout-delay\r\n" +
		"a=extmap:7 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01\r\n" +
		"a=fmtp:126 profile-level-id=42e01f;level-asymmetry-allowed=1;packetization-mode=1\r\n" +
		"a=fmtp:97 profile-level-id=42e01f;level-asymmetry-allowed=1\r\n" +
		"a=fmtp:120 max-fs=12288;max-fr=60\r\n" +
		"a=fmtp:124 apt=120\r\n" +
		"a=fmtp:121 max-fs=12288;max-fr=60\r\n" +
		"a=fmtp:125 apt=121\r\n" +
		"a=fmtp:127 apt=126\r\n" +
		"a=fmtp:98 apt=97\r\n" +
		"a=fmtp:105 profile-level-id=42001f;level-asymmetry-allowed=1;packetization-mode=1\r\n" +
		"a=fmtp:106 apt=105\r\n" +
		"a=fmtp:119 apt=122\r\n" +
		"a=ice-pwd:6f0c2b9e41d87a35c0e9f1b24d6a7c88\r\n" +
		"a=ice-ufrag:3b9d1f2e\r\n" +
		"a=mid:1\r\n" +
		"a=rtcp-fb:120 nack\r\n" +
		"a=rtcp-fb:120 nack pli\r\n" +
		"a=rtcp-fb:120 ccm fir\r\n" +
		"a=rtcp-fb:120 goog-remb\r\n" +
		"a=rtcp-fb:120 transport-cc\r\n" +
		"a=rtcp-fb:121 nack\r\n" +
		"a=rtcp-fb:121 nack pli\r\n" +
		"a=rtcp-fb:121 ccm fir\r\n" +
		"a=rtcp-fb:121 goog-remb\r\n" +
		"a=rtcp-fb:121 transport-cc\r\n" +
		"a=rtcp-fb:126 nack\r\n" +
		"a=rtcp-fb:126 nack pli\r\n" +
		"a=rtcp-fb:126 ccm fir\r\n" +
		"a=rtcp-fb:126 goog-remb\r\n" +
		"a=rtcp-fb:126 transport-cc\r\n" +
		"a=rtcp-fb:97 nack\r\n" +
		"a=rtcp-fb:97 nack pli\r\n" +
		"a=rtcp-fb:97 ccm fir\r\n" +
		"a=rtcp-fb:97 goog-remb\r\n" +
		"a=rtcp-fb:97 transport-cc\r\n" +
		"a=rtcp-fb:105 nack\r\n" +
		"a=rtcp-fb:105 nack pli\r\n" +
		"a=rtcp-fb:105 ccm fir\r\n" +
		"a=rtcp-fb:105 goog-remb\r\n" +
		"a=rtcp-fb:105 transport-cc\r\n" +
		"a=rtcp-fb:123 nack\r\n" +
		"a=rtcp-fb:123 nack pli\r\n" +
		"a=rtcp-fb:123 ccm fir\r\n" +
		"a=rtcp-fb:123 goog-remb\r\n" +
		"a=rtcp-fb:123 transport-cc\r\n" +
		"a=rtcp-fb:122 nack\r\n" +
		"a=rtcp-fb:122 nack pli\r\n" +
		"a=rtcp-fb:122 ccm fir\r\n" +
		"a=rtcp-fb:122 goog-remb\r\n" +
		"a=rtcp-fb:122 transport-cc\r\n" +
		"a=rtcp-mux\r\n" +
		"a=rtcp-rsize\r\n" +
		"a=rtpmap:120 VP8/90000\r\n" +
		"a=rtpmap:124 rtx/90000\r\n" +
		"a=rtpmap:121 VP9/90000\r\n" +
		"a=rtpmap:125 rtx/90000\r\n" +
		"a=rtpmap:126 H264/90000\r\n" +
		"a=rtpmap:127 rtx/90000\r\n" +
		"a=rtpmap:97 H264/90000\r\n" +
		"a=rtpmap:98 rtx/90000\r\n" +
		"a=rtpmap:105 H264/90000\r\n" +
		"a=rtpmap:106 rtx/90000\r\n" +
		"a=rtpmap:123 ulpfec/90000\r\n" +
		"a=rtpmap:122 red/90000\r\n" +
		"a=rtpmap:119 rtx/90000\r\n" +
		"a=setup:actpass\r\n" +
		"a=ssrc:2981374805 cname:{6e1b0f3a-2c7d-4b8e-9a51-0d3f7c2e8b14}\r\n"
)

// plasmaOffer is Matty Plasma's, as GStreamer's webrtcbin writes one from the
// formats live_worker.py asks for: names of its own for the sections, every
// attribute before the formats, the formats' names in capitals, and the video
// riding the audio's transport from the start (its bundle policy).
const plasmaOffer = "v=0\r\n" +
	"o=- 6120482337190465123 0 IN IP4 0.0.0.0\r\n" +
	"s=-\r\n" +
	"t=0 0\r\n" +
	"a=ice-options:trickle\r\n" +
	"a=group:BUNDLE audio0 video1\r\n" +
	"m=audio 9 UDP/TLS/RTP/SAVPF 111\r\n" +
	"c=IN IP4 0.0.0.0\r\n" +
	"a=setup:actpass\r\n" +
	"a=ice-ufrag:yT2mWc8QeUo4PzRs6nKdBv1JxLhGf0Ai\r\n" +
	"a=ice-pwd:3bNqXw7ZkVt5RjHc9EoYs2DmPf8LuGa1\r\n" +
	"a=rtcp-mux\r\n" +
	"a=rtcp-rsize\r\n" +
	"a=recvonly\r\n" +
	"a=rtpmap:111 OPUS/48000/2\r\n" +
	"a=rtcp-fb:111 transport-cc\r\n" +
	"a=fmtp:111 stereo=1;sprop-stereo=1;useinbandfec=1\r\n" +
	"a=mid:audio0\r\n" +
	"a=fingerprint:sha-256 7E:0D:52:B9:14:C6:3A:F8:61:9D:25:EB:70:4C:B3:08:DF:56:A1:3E:92:C7:1B:64:F5:80:2A:DD:49:B6:03:E1\r\n" +
	"m=video 0 UDP/TLS/RTP/SAVPF 96 102 104 98 45\r\n" +
	"c=IN IP4 0.0.0.0\r\n" +
	"a=bundle-only\r\n" +
	"a=setup:actpass\r\n" +
	"a=ice-ufrag:yT2mWc8QeUo4PzRs6nKdBv1JxLhGf0Ai\r\n" +
	"a=ice-pwd:3bNqXw7ZkVt5RjHc9EoYs2DmPf8LuGa1\r\n" +
	"a=rtcp-mux\r\n" +
	"a=rtcp-rsize\r\n" +
	"a=recvonly\r\n" +
	"a=rtpmap:96 VP8/90000\r\n" +
	"a=rtcp-fb:96 nack pli\r\n" +
	"a=rtcp-fb:96 transport-cc\r\n" +
	"a=rtpmap:102 H264/90000\r\n" +
	"a=rtcp-fb:102 nack pli\r\n" +
	"a=rtcp-fb:102 transport-cc\r\n" +
	"a=fmtp:102 packetization-mode=1;profile-level-id=42e01f;level-asymmetry-allowed=1\r\n" +
	"a=rtpmap:104 H264/90000\r\n" +
	"a=rtcp-fb:104 nack pli\r\n" +
	"a=rtcp-fb:104 transport-cc\r\n" +
	"a=fmtp:104 packetization-mode=1;profile-level-id=64001f;level-asymmetry-allowed=1\r\n" +
	"a=rtpmap:98 VP9/90000\r\n" +
	"a=rtcp-fb:98 nack pli\r\n" +
	"a=rtcp-fb:98 transport-cc\r\n" +
	"a=rtpmap:45 AV1/90000\r\n" +
	"a=rtcp-fb:45 nack pli\r\n" +
	"a=rtcp-fb:45 transport-cc\r\n" +
	"a=mid:video1\r\n" +
	"a=fingerprint:sha-256 7E:0D:52:B9:14:C6:3A:F8:61:9D:25:EB:70:4C:B3:08:DF:56:A1:3E:92:C7:1B:64:F5:80:2A:DD:49:B6:03:E1\r\n"

// offerOf is an offer with these sections, each a media kind, a port and the
// lines under it. Its session lines are the ones pion's parser needs before
// any other (v=, o=, s=, t=), then the session's own. What a player always
// writes and these lines leave out is filled in — the group, the transport,
// each section's name and its one format — so that an offer differs from an
// ordinary one only in what a test says.
func offerOf(session string, sections ...[]string) string {
	if !strings.Contains(session, "a=group:") {
		session += "a=group:BUNDLE 0 1 2\r\n"
	}
	names := map[string]string{"audio": "0", "video": "1"}
	formats := map[string]string{"audio": "opus/48000/2", "video": "H264/90000"}

	var offer strings.Builder
	offer.WriteString("v=0\r\no=- 4611731400430051336 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" + session)
	offer.WriteString("a=ice-ufrag:Qx3b\r\na=ice-pwd:0cX1vB7m2xYqL4sR9tE6uP8w\r\na=setup:actpass\r\n" +
		"a=fingerprint:sha-256 4A:1F:8C:22:9B:E0:7D:51:3C:AA:16:F4:08:6E:B2:95:D3:47:0A:C9:5E:21:7F:88:B6:03:E4:9D:52:1A:C7:60\r\n")
	for _, section := range sections {
		lines := strings.Join(section[2:], "\r\n") + "\r\n"
		if name, usual := names[section[0]]; usual && !strings.Contains(lines, "a=mid:") {
			lines += "a=mid:" + name + "\r\n"
		}
		if format, usual := formats[section[0]]; usual && !strings.Contains(lines, "a=rtpmap:") {
			lines += "a=rtpmap:96 " + format + "\r\n"
		}
		offer.WriteString("m=" + section[0] + " " + section[1] + " UDP/TLS/RTP/SAVPF 96\r\n" + strings.TrimPrefix(lines, "\r\n"))
	}

	return offer.String()
}

// What Broadcast Box can be handed: one audio and one video section, each
// saying it receives, in a format it has, and in the offer's group under a name
// of its own. Anything else is refused. The rules are whepOfferServable's.
func TestOnlyAnOfferBroadcastBoxCanServeIsPassedOn(t *testing.T) {
	audio := []string{"audio", "9", "a=mid:0", "a=recvonly"}
	video := []string{"video", "9", "a=mid:1", "a=recvonly"}
	audioWith := func(lines ...string) []string { return append([]string{"audio", "9", "a=mid:0"}, lines...) }
	videoWith := func(lines ...string) []string { return append([]string{"video", "9", "a=mid:1"}, lines...) }

	servable := map[string]string{
		"the offer the relay's tests send":   viewerOffer,
		"Matty's":                            mattyOffer,
		"the panel's, from Chrome":           chromeOffer,
		"the panel's, from Firefox":          firefoxOffer,
		"Matty Plasma's":                     plasmaOffer,
		"Matty's, with bare newlines":        strings.ReplaceAll(mattyOffer, "\r\n", "\n"),
		"Chrome's, with bare newlines":       strings.ReplaceAll(chromeOffer, "\r\n", "\n"),
		"video first":                        offerOf("", video, audio),
		"sendrecv":                           offerOf("", []string{"audio", "9", "a=sendrecv"}, []string{"video", "9", "a=sendrecv"}),
		"a section over the session's":       offerOf("a=inactive\r\n", audio, video),
		"video riding the audio's transport": offerOf("a=group:BUNDLE 0 1\r\n", audio, []string{"video", "0", "a=mid:1", "a=bundle-only", "a=recvonly"}),

		// One format in common is enough, however it is written and whatever
		// is offered beside it: Broadcast Box plays any of these.
		"AV1 alone":                            offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 AV1/90000")),
		"H.265 alone":                          offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 H265/90000")),
		"VP9 alone, in a profile it has not":   offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 VP9/90000", "a=fmtp:96 profile-id=3")),
		"H.264 alone, in a profile it has not": offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 H264/90000", "a=fmtp:96 packetization-mode=0;profile-level-id=f4001f")),
		"H.264 with nothing but its name":      offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 h264")),
		"Opus with nothing but its name":       offerOf("", []string{"audio", "9", "a=recvonly", "a=rtpmap:96 OPUS"}, video),
		"a browser with no H.264":              strings.ReplaceAll(firefoxOffer, "H264/90000", "VP8/90000"),
	}
	for name, offer := range servable {
		require.True(t, whepOfferServable(offer), name)

		// And it does play: Broadcast Box starts both.
		if name == "the offer the relay's tests send" {
			continue // no transport to answer
		}
		sound, picture, err := answeredAsBroadcastBox(t, offer)
		require.NoError(t, err, name)
		require.True(t, sound && picture, name)
	}

	refused := map[string]string{
		"nothing":                                 "",
		"a data channel beside them":              offerOf("", audio, video, []string{"application", "9", "a=mid:2"}),
		"no sections":                             "v=0\r\ns=-\r\n",
		"not SDP pion reads (no o= line)":         "v=0\r\ns=-\r\nt=0 0\r\nm=audio 9 UDP/TLS/RTP/SAVPF 96\r\na=recvonly\r\nm=video 9 UDP/TLS/RTP/SAVPF 96\r\na=recvonly\r\n",
		"audio only":                              offerOf("", audio),
		"video only":                              offerOf("", video),
		"video marked inactive":                   offerOf("", audio, videoWith("a=inactive")),
		"video to send only":                      offerOf("", audio, videoWith("a=sendonly")),
		"audio marked inactive":                   offerOf("", []string{"audio", "9", "a=inactive"}, video),
		"video turned down in the offer":          offerOf("", audio, []string{"video", "0", "a=recvonly"}),
		"no direction at all":                     offerOf("", []string{"audio", "9"}, []string{"video", "9"}),
		"only the session's direction":            offerOf("a=recvonly\r\n", []string{"audio", "9"}, []string{"video", "9"}),
		"inactive by the session, unsaid":         offerOf("a=inactive\r\n", []string{"audio", "9"}, []string{"video", "9"}),
		"video with no direction of its own":      offerOf("a=recvonly\r\n", audio, videoWith()),
		"inactive, then recvonly":                 offerOf("", audio, videoWith("a=inactive", "a=recvonly")),
		"sendonly, then recvonly":                 offerOf("", audio, videoWith("a=sendonly", "a=recvonly")),
		"inactive with a value":                   offerOf("", audio, videoWith("a=inactive:x", "a=recvonly")),
		"a direction in capitals":                 offerOf("", audio, videoWith("a=Inactive")),
		"recvonly with a space after it":          offerOf("", audio, videoWith("a=recvonly ")),
		"a lone carriage return before inactive":  offerOf("", audio, videoWith("a=recvonly\ra=inactive")),
		"a lone carriage return at the start":     "\r" + viewerOffer,
		"a turned-down video before the real one": offerOf("", audio, []string{"video", "0", "a=mid:2", "a=recvonly"}, video),
		"a turned-down video after the real one":  offerOf("", audio, video, []string{"video", "0", "a=mid:2", "a=recvonly"}),
		"two receiving videos":                    offerOf("", audio, video, []string{"video", "9", "a=mid:2", "a=recvonly"}),
		"two audios":                              offerOf("", audio, audio, video),
		"a data channel alone":                    offerOf("", []string{"application", "9"}),
		"an m= line that says nothing":            "v=0\r\nm=\r\n",
		"a direction before a second video":       offerOf("", audio, video, videoWith("a=inactive")),
		"one that does not end its last line":     strings.TrimSuffix(viewerOffer, "\r\n"),

		// The formats: at least one that Broadcast Box has, in each section.
		"video in a format nobody has": offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 FOO/90000")),
		"video in VP8 alone":           offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 VP8/90000")),
		"video that only repairs":      offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 rtx/90000", "a=fmtp:96 apt=97")),
		"H.264 that only repairs":      offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 H264/90000", "a=fmtp:96 packetization-mode=1; APT=97")),
		"H.264 at another clock rate":  offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 H264/8000")),
		"H.264 named but not offered":  offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 FOO/90000", "a=rtpmap:98 H264/90000")),
		"a sound format in the video":  offerOf("", audio, videoWith("a=recvonly", "a=rtpmap:96 opus/48000/2")),
		"sound in a format it has not": offerOf("", audioWith("a=recvonly", "a=rtpmap:96 PCMA/8000"), video),
		"Opus with one channel":        offerOf("", audioWith("a=recvonly", "a=rtpmap:96 opus/48000/1"), video),

		// The names: both sections in the first group, each under its own.
		"no group":                      strings.Replace(offerOf("", audio, video), "a=group:BUNDLE 0 1 2\r\n", "", 1),
		"a group without the video":     offerOf("a=group:BUNDLE 0\r\n", audio, video),
		"a group without the audio":     offerOf("a=group:BUNDLE 1\r\n", audio, video),
		"both in the second group only": offerOf("a=group:LS 2 3\r\na=group:BUNDLE 0 1\r\n", audio, video),
		"one name for both":             offerOf("", []string{"video", "9", "a=mid:0", "a=recvonly"}, audio),
		"video with no name":            strings.Replace(offerOf("", audio, video), "a=mid:1\r\n", "", 1),
	}
	for name, offer := range refused {
		require.False(t, whepOfferServable(offer), name)
	}
}

// A format is judged once, however often a section lists it.
func TestAnOfferIsJudgedInTimeThatGrowsWithItsLength(t *testing.T) {
	half := maxWHEPOfferBytes / 2
	offer := offerOf("", []string{"audio", "9", "a=recvonly"}, []string{"video", "9", "a=recvonly", "a=rtpmap:111 H264/90000",
		"a=fmtp:111 " + strings.Repeat("x;", half/2-200) + "apt=96"})
	offer = strings.Replace(offer, "m=video 9 UDP/TLS/RTP/SAVPF", "m=video 9 UDP/TLS/RTP/SAVPF"+strings.Repeat(" 111", half/4-200), 1)
	require.Greater(t, len(offer), half)
	require.LessOrEqual(t, len(offer), maxWHEPOfferBytes)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	require.False(t, whepOfferServable(offer))
	runtime.ReadMemStats(&after)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(100*maxWHEPOfferBytes))
}

// An offer that is not one of those is refused with a code and a sentence, and
// Broadcast Box is asked nothing: not for the playback, and no session is noted
// for a face, a board or a clip.
func TestAnOfferBroadcastBoxCannotServeNeverReachesIt(t *testing.T) {
	origin, issued := fakeWHEPOrigin(t)
	defer origin.Close()

	p := stillsPlugin(t)
	p.httpClient = origin.Client()
	cfg := &configuration{BroadcastBoxURL: origin.URL, AlwaysOnStreamKeys: "videokey-watts", LivePreviews: true, ShowWatchers: true}
	cfg.normalize()
	p.setConfiguration(cfg)

	post := func(offer string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/whep", strings.NewReader(offer))
		request.Header.Set("X-Stream-Handle", p.streamHandle("videokey-dave"))
		recorder := httptest.NewRecorder()
		p.handleWHEP(recorder, request, "uid-a")

		return recorder
	}

	// What the clients send, padded past the limit with lines pion reads and
	// ignores: an offer that would pass, refused for its length alone. Its
	// first line past the limit starts exactly one byte over it, so that a
	// handler which only cut the body short there would still hand Broadcast
	// Box a whole offer.
	filler := "a=x-padding:" + strings.Repeat("0", maxWHEPOfferBytes+1-len(viewerOffer)-len("a=x-padding:\r\n")) + "\r\n"
	padded := viewerOffer + filler + "a=x-more:1\r\n"
	require.Len(t, viewerOffer+filler, maxWHEPOfferBytes+1)
	require.True(t, whepOfferServable(viewerOffer+filler))
	require.True(t, whepOfferServable(padded))

	for name, offer := range map[string]string{
		"audio only":              offerOf("", []string{"audio", "9", "a=recvonly"}),
		"video inactive":          offerOf("", []string{"audio", "9", "a=recvonly"}, []string{"video", "9", "a=inactive"}),
		"not an offer":            "v=0\r\n",
		"inactive, then recvonly": offerOf("", []string{"audio", "9", "a=recvonly"}, []string{"video", "9", "a=inactive", "a=recvonly"}),
		"no format in common":     offerOf("", []string{"audio", "9", "a=recvonly"}, []string{"video", "9", "a=recvonly", "a=rtpmap:96 FOO/90000"}),
		"over 64 KiB":             padded,
	} {
		response := post(offer)
		require.Equal(t, http.StatusBadRequest, response.Code, name)

		var refusal errorResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &refusal), name)
		require.Equal(t, whepCodeBadOffer, refusal.Code, name)
		require.Equal(t, whepBadOffer, refusal.Error, name)
	}
	require.Empty(t, issued(), "Broadcast Box was never asked")
	require.Empty(t, rememberedSessions(p.watchers()))

	// What the clients send goes through as before.
	require.Equal(t, http.StatusOK, post(viewerOffer).Code)
	require.Len(t, issued(), 1)
}

// notedTrack is a track that only notes whether it was started, as every
// track Broadcast Box gives a viewer is once its section is agreed.
type notedTrack struct {
	kind    webrtc.RTPCodecType
	started bool
}

func (n *notedTrack) ID() string                            { return n.kind.String() }
func (n *notedTrack) RID() string                           { return "" }
func (n *notedTrack) StreamID() string                      { return "stream" }
func (n *notedTrack) Kind() webrtc.RTPCodecType             { return n.kind }
func (n *notedTrack) Unbind(webrtc.TrackLocalContext) error { return nil }

func (n *notedTrack) Bind(session webrtc.TrackLocalContext) (webrtc.RTPCodecParameters, error) {
	n.started = true
	if agreed := session.CodecParameters(); len(agreed) > 0 {
		return agreed[0], nil
	}

	return webrtc.RTPCodecParameters{}, nil
}

// answeredAsBroadcastBox takes an offer as Broadcast Box does (its
// internal/webrtc/whep.go, with the formats its codecs.go registers) and says
// whether the sound and the picture were each started: what an offer that is
// passed on must come to. err is an offer Broadcast Box refuses itself.
func answeredAsBroadcastBox(t *testing.T, offer string) (sound, picture bool, err error) {
	t.Helper()

	m := &webrtc.MediaEngine{}
	for _, video := range []struct {
		mime, fmtp string
		pt         webrtc.PayloadType
	}{
		{webrtc.MimeTypeH264, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f", 96},
		{webrtc.MimeTypeH264, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f", 102},
		{webrtc.MimeTypeH264, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=42001f", 104},
		{webrtc.MimeTypeH264, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=42e01f", 108},
		{webrtc.MimeTypeH264, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=4d001f", 39},
		{webrtc.MimeTypeAV1, "", 45},
		{webrtc.MimeTypeVP9, "profile-id=0", 98},
		{webrtc.MimeTypeVP9, "profile-id=2", 100},
		{webrtc.MimeTypeH265, "level-id=93;profile-id=1;tier-flag=0;tx-mode=SRST", 113},
	} {
		require.NoError(t, m.RegisterCodec(webrtc.RTPCodecParameters{PayloadType: video.pt, RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType: video.mime, ClockRate: videoClockRate, SDPFmtpLine: video.fmtp,
		}}, webrtc.RTPCodecTypeVideo))
	}
	require.NoError(t, m.RegisterCodec(webrtc.RTPCodecParameters{PayloadType: 111, RTPCodecCapability: e2eAudioCapability()}, webrtc.RTPCodecTypeAudio))

	settings := webrtc.SettingEngine{}
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetIPFilter(func(net.IP) bool { return false })
	box, err := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
	require.NoError(t, err)
	defer func() { _ = box.Close() }()

	audio, video := &notedTrack{kind: webrtc.RTPCodecTypeAudio}, &notedTrack{kind: webrtc.RTPCodecTypeVideo}
	for _, track := range []*notedTrack{audio, video} {
		_, err := box.AddTrack(track)
		require.NoError(t, err)
	}
	if err := box.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return false, false, err
	}
	answer, err := box.CreateAnswer(nil)
	if err != nil {
		return false, false, err
	}

	err = box.SetLocalDescription(answer)

	return audio.started, video.started, err
}
