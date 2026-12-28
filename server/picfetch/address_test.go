package picfetch

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnAddressIsSpelledOneWay(t *testing.T) {
	for raw, want := range map[string]string{
		"https://media.example.com/a.gif":            "https://media.example.com/a.gif",
		"HTTPS://Media.Example.COM/A.gif":            "https://media.example.com/A.gif",
		"https://media.example.com:443/a.gif":        "https://media.example.com/a.gif",
		"http://media.example.com:80/a.gif":          "http://media.example.com/a.gif",
		"https://media.example.com":                  "https://media.example.com/",
		"https://media.example.com/a.gif#part":       "https://media.example.com/a.gif",
		"https://media.example.com/a%2Fb.gif?x=%26":  "https://media.example.com/a%2Fb.gif?x=%26",
		"https://media.example.com/ü.gif":            "https://media.example.com/%C3%BC.gif",
		"https://media.example.com/a.gif?u=http://b": "https://media.example.com/a.gif?u=http://b",
	} {
		address, err := ParseAddress(raw)
		require.NoError(t, err, raw)
		require.Equal(t, want, address.text, raw)
	}
}

func TestAnAddressThatIsNeverAsked(t *testing.T) {
	for _, raw := range []string{
		"",
		"a.gif",
		"/a.gif",
		"//media.example.com/a.gif",
		"ftp://media.example.com/a.gif",
		"file:///etc/passwd",
		"data:image/gif;base64,R0lGODlh",
		"javascript:alert(1)",
		"gopher://media.example.com/",
		"https:media.example.com/a.gif",
		"https:///a.gif",
		"https://",

		// Somebody to sign in as, which also hides the host from a reader.
		"https://media.example.com@127.0.0.1/",
		"https://user:password@media.example.com/a.gif",
		"https://@media.example.com/a.gif",

		// Every port but the scheme's own.
		"https://media.example.com:8443/a.gif",
		"http://media.example.com:443/a.gif",
		"https://media.example.com:80/a.gif",
		"http://media.example.com:22/",
		"http://media.example.com:/a.gif",

		// An address in place of a name, however it is dressed.
		"http://127.0.0.1/a.gif",
		"http://93.184.216.34/a.gif",
		"http://[::1]/a.gif",
		"http://[::ffff:127.0.0.1]/a.gif",
		"http://[2606:4700::1111]/a.gif",
		"http://[fe80::1%25eth0]/a.gif",
		"http://127.1/a.gif",
		"http://2130706433/a.gif",
		"http://0x7f000001/a.gif",
		"http://0x7f.0.0.1/a.gif",
		"http://0177.0.0.1/a.gif",
		"http://127.0.0.1./a.gif",
		"http://１２７.0.0.1/a.gif",

		// Names only this network has.
		"http://localhost/a.gif",
		"http://localhost./a.gif",
		"http://a.localhost/a.gif",
		"http://router/a.gif",

		// What two readers might read differently.
		"https://media.example.com\\@evil.example/a.gif",
		"https://media.example.com/a b.gif",
		"https://media.example.com/a.gif\r\nHost: evil.example",
		"https://media.example.com/\x00",
		"https://media.example.com/\xff",
		" https://media.example.com/a.gif",
		"https://media_example%2ecom/a.gif",
		"https://media.example.com/" + strings.Repeat("a", maxAddress),
	} {
		_, err := ParseAddress(raw)
		require.ErrorIs(t, err, ErrAddress, "%q", raw)
	}
}

func TestAnAddressIsKeptOnlyAsAHash(t *testing.T) {
	one, err := ParseAddress("https://media.example.com/a.gif?token=secret")
	require.NoError(t, err)
	same, err := ParseAddress("https://MEDIA.example.com:443/a.gif?token=secret#x")
	require.NoError(t, err)
	other, err := ParseAddress("https://media.example.com/a.gif?token=other")
	require.NoError(t, err)

	require.Equal(t, one.Key(), same.Key())
	require.NotEqual(t, one.Key(), other.Key())
	require.Regexp(t, `^[0-9a-f]{64}$`, one.Key())
	require.Equal(t, "media.example.com", one.Host())
}

func TestWhoseASiteIs(t *testing.T) {
	for raw, want := range map[string]string{
		"https://example.com/a": "example.com", "https://a.b.example.com/a": "example.com", "https://a.example.co.uk/a": "example.co.uk",
		"https://house.duckdns.org/a": "house.duckdns.org", "https://a.house.duckdns.org/a": "house.duckdns.org", "https://duckdns.org/a": "duckdns.org",
	} {
		address, err := ParseAddress(raw)
		require.NoError(t, err)
		require.Equal(t, want, address.Owner())
	}
}

func TestAListOfSitesAsAnAdminTypesIt(t *testing.T) {
	hosts, bad := ParseHosts("giphy.com, *.tenor.com\n https://i.imgur.com/some/page?x \n.example.org\ngiphy.com\nnot a site\nCAPITALS.example:443")
	require.Equal(t, Hosts{"giphy.com", "tenor.com", "i.imgur.com", "example.org", "capitals.example"}, hosts)
	require.Equal(t, 3, bad)
	require.Equal(t, "giphy.com\ntenor.com\ni.imgur.com\nexample.org\ncapitals.example", hosts.String())

	again, bad := ParseHosts(hosts.String())
	require.Equal(t, hosts, again)
	require.Zero(t, bad)

	none, bad := ParseHosts(" \n ")
	require.Empty(t, none)
	require.NotNil(t, none)
	require.Zero(t, bad)
}

func TestAListCanHoldAddressesToo(t *testing.T) {
	except, bad := ParseExcept("giphy.com, 203.0.113.7\n198.51.100.9/24 [2A01:4b00:8d1:7700::1]\n203.0.113.7\nhttps://tenor.com/x\n::ffff:81.2.69.142 router ::ffff:81.2.69.0/120 81.2.69.142/33")
	require.Equal(t, Hosts{"giphy.com", "tenor.com"}, except.Sites)
	require.Equal(t, []netip.Prefix{
		netip.MustParsePrefix("203.0.113.7/32"), netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("2a01:4b00:8d1::/48"), netip.MustParsePrefix("81.2.69.142/32"),
	}, except.Networks)
	require.Equal(t, 3, bad, "a name of this network, a network of the other spelling, and one that is none")
	require.Equal(t, "giphy.com\ntenor.com\n203.0.113.7\n198.51.100.0/24\n2a01:4b00:8d1::/48\n81.2.69.142", except.String())

	again, bad := ParseExcept(except.String())
	require.Equal(t, except, again)
	require.Zero(t, bad)
}

func TestASiteIsEverythingUnderItAndNothingBesideIt(t *testing.T) {
	hosts, _ := ParseHosts("giphy.com")

	require.True(t, hosts.Has("giphy.com"))
	require.True(t, hosts.Has("media0.giphy.com"))
	require.False(t, hosts.Has("notgiphy.com"))
	require.False(t, hosts.Has("giphy.com.example.org"))
	require.False(t, hosts.Has("com"))
}
