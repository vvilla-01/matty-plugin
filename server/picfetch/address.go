package picfetch

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/publicsuffix"

	"github.com/vvilla-01/matty-plugin/server/pushsend"
)

// maxAddress is the longest address taken, in bytes.
const maxAddress = 4096

// Address is a picture's address that has passed ParseAddress: https on its own
// port, a host given by a name that can be public, no user name, no fragment.
type Address struct {
	host string
	text string
}

// ParseAddress reads a picture's address as somebody posted it, and answers
// ErrAddress for one that is never asked. What it answers is spelled one way,
// so that two spellings of a host or of a default port are one address. An http
// address is asked for over https, as a browser asks for the pictures of an
// https page: see Client.control for why.
//
// An address by IP is refused even when the IP is public: hardly any picture
// is at one, and every way of dressing up an address of this network is
// (127.1, 0x7f.0.0.1, an IPv4 address inside an IPv6 one). The names that
// resolve to such an address are refused as the connection is made.
func ParseAddress(raw string) (Address, error) {
	if raw == "" || len(raw) > maxAddress || !utf8.ValidString(raw) {
		return Address{}, ErrAddress
	}
	for i := range len(raw) {
		// Nor a backslash, which a browser reads as a slash and Go does not.
		if raw[i] <= ' ' || raw[i] == 0x7f || raw[i] == '\\' {
			return Address{}, ErrAddress
		}
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return Address{}, ErrAddress
	}

	return addressOf(parsed)
}

func addressOf(parsed *url.URL) (Address, error) {
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" || parsed.Opaque != "" || parsed.User != nil {
		return Address{}, ErrAddress
	}

	// Only the port the web is served on, so that this server can't be made to
	// knock on any other.
	switch port := parsed.Port(); {
	case port == "" && !strings.HasSuffix(parsed.Host, ":"):
	case port == "80" && scheme == "http", port == "443" && scheme == "https":
	default:
		return Address{}, ErrAddress
	}

	host, err := pushsend.CanonicalHost(parsed.Hostname())
	if err != nil || !strings.Contains(host, ".") || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return Address{}, ErrAddress
	}
	if _, err := netip.ParseAddr(host); err == nil || !canBePublic(host) {
		return Address{}, ErrAddress
	}

	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	if path[0] != '/' {
		return Address{}, ErrAddress
	}

	text := "https://" + host + path
	if parsed.RawQuery != "" {
		text += "?" + parsed.RawQuery
	}
	if len(text) > maxAddress {
		return Address{}, ErrAddress
	}

	return Address{host: host, text: text}, nil
}

// canBePublic is whether a name ends in something that names on the internet
// end in. One that doesn't (.lan, .local, .internal) is a house's own, and is
// not looked up: how fast the answer comes would say whether there is one.
func canBePublic(host string) bool {
	suffix, official := publicsuffix.PublicSuffix(host)
	if suffix == "arpa" || strings.HasSuffix(suffix, ".arpa") {
		return false
	}

	return official || strings.Contains(suffix, ".")
}

// Host is the site's name, which is all of an address that is ever logged.
func (a Address) Host() string { return a.host }

// Owner is whose the site is, as far as its name says: the part of it that
// somebody registered. What is under that is theirs to make up, as many names
// as they like.
func (a Address) Owner() string {
	if owner, err := publicsuffix.EffectiveTLDPlusOne(a.host); err == nil {
		return owner
	}

	return a.host
}

// Key names the address without saying it: an address can carry a token that
// opens it, so nothing that is kept spells one out.
func (a Address) Key() string {
	sum := sha256.Sum256([]byte("matty-outside-picture\x00" + a.text))

	return hex.EncodeToString(sum[:])
}

// Hosts is a list of sites, each with everything under it: "example.com" is
// also "media.example.com", and never "notexample.com".
type Hosts []string

// ParseHosts reads a list an admin typed, one site to a line or parted by
// commas or spaces. A whole address stands for its host, and "*." and "." in
// front change nothing. What is no name of a site is left out, and is in bad as
// it was typed.
func ParseHosts(typed string) (hosts Hosts, bad []string) {
	hosts = Hosts{}
	seen := map[string]bool{}

	for _, field := range listed(typed) {
		host, err := pushsend.CanonicalHost(strings.TrimPrefix(strings.TrimPrefix(hostIn(field), "*"), "."))
		if err != nil || !isName(host) {
			bad = append(bad, field)
			continue
		}
		if !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
	}

	return hosts, bad
}

// isName is whether host is the name of a site: of two parts or more, the last
// of which has two letters or more and begins with one, as in no way of writing
// down an IP address or a range of them ("203.0.113.x").
func isName(host string) bool {
	dot := strings.LastIndexByte(host, '.')

	return dot > 0 && dot+2 < len(host) && host[dot+1] >= 'a' && host[dot+1] <= 'z'
}

// hostIn is the host in what somebody typed for one: a whole address, a host
// with its port, or the host alone.
func hostIn(typed string) string {
	typed, _ = splitHost(typed)
	if inside, bracket := strings.CutPrefix(typed, "["); bracket {
		if host, after, _ := strings.Cut(inside, "]"); after == "" || after[0] == ':' {
			return host
		}
		return typed
	}
	if name, port, found := strings.Cut(typed, ":"); found && !strings.Contains(port, ":") {
		return name
	}

	return typed
}

// splitHost is the host in what somebody typed, with its port and brackets, and
// what stands behind it.
func splitHost(typed string) (host, behind string) {
	if _, rest, found := strings.Cut(typed, "://"); found {
		typed = rest
	}
	if end := strings.IndexAny(typed, "/?#"); end >= 0 {
		return typed[:end], typed[end:]
	}

	return typed, ""
}

// networkIn is the network somebody typed, and whether it was one as it should
// be written: "203.0.113.0/24".
func networkIn(typed string) (network netip.Prefix, meant bool, err error) {
	host, bits, found := strings.Cut(typed, "/")
	if !found || bits == "" || strings.Trim(bits, "0123456789") != "" {
		return netip.Prefix{}, false, nil
	}
	network, err = netip.ParsePrefix(strings.Trim(host, "[]") + "/" + bits)

	return network, true, err
}

// listed is what stands in a list an admin typed.
func listed(typed string) []string {
	return strings.FieldsFunc(typed, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	})
}

// Except is what an admin wants left alone.
type Except struct {
	// Sites are names, each with everything under it.
	Sites Hosts

	// Networks are where nothing is asked, whatever name leads there.
	Networks []netip.Prefix
}

// ParseExcept reads the list an admin typed of what is left alone: names as in
// ParseHosts, IP addresses, and networks as 203.0.113.0/24. An IP address may
// stand as https://203.0.113.7/ too, and an IPv6 one stands for the whole
// network a provider hands out. What is none of these is left out, and is in
// bad as it was typed.
func ParseExcept(typed string) (except Except, bad []string) {
	names := []string{}
	for _, field := range listed(typed) {
		network, meant, err := networkIn(field)
		if !meant {
			addr, notOne := netip.ParseAddr(hostIn(field))
			if notOne != nil {
				names = append(names, field)
				continue
			}
			// Behind an IP address stands how large a network was meant, in
			// some other way of writing it: never taken for the address alone.
			if _, behind := splitHost(field); behind != "" && behind != "/" {
				bad = append(bad, field)
				continue
			}
			network = placeOf(addr.Unmap(), 32)
		}
		if network = network.Masked(); err != nil || !network.IsValid() || network.Addr().Is4In6() {
			bad = append(bad, field)
			continue
		}
		if !slices.Contains(except.Networks, network) {
			except.Networks = append(except.Networks, network)
		}
	}

	sites, badNames := ParseHosts(strings.Join(names, "\n"))
	except.Sites = sites

	return except, append(bad, badNames...)
}

// At is whether addr is in one of the networks.
func (e Except) At(addr netip.Addr) bool {
	return slices.ContainsFunc(e.Networks, func(network netip.Prefix) bool { return network.Contains(addr) })
}

// String is the list as it is saved, one to a line.
func (e Except) String() string {
	lines := append([]string{}, e.Sites...)
	for _, network := range e.Networks {
		if network.IsSingleIP() {
			lines = append(lines, network.Addr().String())
		} else {
			lines = append(lines, network.String())
		}
	}

	return strings.Join(lines, "\n")
}

// Has is whether host is one of the sites, or under one.
func (h Hosts) Has(host string) bool {
	for _, site := range h {
		if host == site || strings.HasSuffix(host, "."+site) {
			return true
		}
	}

	return false
}

// String is the list as it is saved, one site to a line.
func (h Hosts) String() string {
	return strings.Join(h, "\n")
}
