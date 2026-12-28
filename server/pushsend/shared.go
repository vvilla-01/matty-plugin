package pushsend

import "net/netip"

// Three of this package's rules, for the places outside it that ask an address
// somebody typed (picfetch and ntfy), so that there is one table of addresses
// and one reading of a host's name.

// PublicAddress is whether addr is a globally reachable unicast address: what
// a push server that is not listed must be at.
func PublicAddress(addr netip.Addr) bool {
	return addressAllowed(addr, false, false)
}

// CanonicalHost is a host as this package compares it: see canonicalHost.
func CanonicalHost(host string) (string, error) {
	return canonicalHost(host)
}

// AdminAddress is whether addr is one that a server an admin typed may be
// at: this machine and private networks too, and never what is refused even
// to a listed push server (link-local, multicast, a cloud's own metadata
// service).
func AdminAddress(addr netip.Addr) bool {
	return addressAllowed(addr, true, true)
}
