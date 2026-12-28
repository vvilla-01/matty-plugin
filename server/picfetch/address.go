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

// Address is a picture's address that has passed ParseAddress: http or https
// on that scheme's own port, a host given by name, no user name, no fragment.
type Address struct {
	scheme string
	host   string
	text   string
}

// ParseAddress reads a picture's address as somebody posted it, and answers
// ErrAddress for one that is never asked. What it answers is spelled one way,
// so that two spellings of a host or of a default port are one address.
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

	// Only the two ports the web is served on, each with its own scheme, so
	// that this server can't be made to knock on any other.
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
	if _, err := netip.ParseAddr(host); err == nil {
		return Address{}, ErrAddress
	}

	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	if path[0] != '/' {
		return Address{}, ErrAddress
	}

	text := scheme + "://" + host + path
	if parsed.RawQuery != "" {
		text += "?" + parsed.RawQuery
	}
	if len(text) > maxAddress {
		return Address{}, ErrAddress
	}

	return Address{scheme: scheme, host: host, text: text}, nil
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
// front change nothing. What is no name of a site is left out, and counted in
// bad.
func ParseHosts(typed string) (hosts Hosts, bad int) {
	hosts = Hosts{}
	seen := map[string]bool{}

	for _, field := range listed(typed) {
		if _, rest, found := strings.Cut(field, "://"); found {
			field = rest
		}
		if end := strings.IndexAny(field, "/?#"); end >= 0 {
			field = field[:end]
		}
		if name, port, found := strings.Cut(field, ":"); found && !strings.Contains(port, ":") {
			field = name
		}

		host, err := pushsend.CanonicalHost(strings.TrimPrefix(strings.TrimPrefix(field, "*"), "."))
		if _, notIP := netip.ParseAddr(host); err != nil || notIP == nil || !strings.Contains(host, ".") {
			bad++
			continue
		}
		if !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
	}

	return hosts, bad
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
// ParseHosts, IP addresses, and networks as 203.0.113.0/24. One IPv6 address
// stands for the whole network a provider hands out. What is none of these is
// left out, and counted in bad.
func ParseExcept(typed string) (except Except, bad int) {
	names := []string{}
	for _, field := range listed(typed) {
		network, err := netip.ParsePrefix(field)
		if err != nil {
			addr, notOne := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(field, "["), "]"))
			if notOne != nil {
				names = append(names, field)
				continue
			}
			network = placeOf(addr.Unmap(), 32)
		}
		if network = network.Masked(); !network.IsValid() || network.Addr().Is4In6() {
			bad++
			continue
		}
		if !slices.Contains(except.Networks, network) {
			except.Networks = append(except.Networks, network)
		}
	}

	sites, badNames := ParseHosts(strings.Join(names, "\n"))
	except.Sites = sites

	return except, bad + badNames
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
