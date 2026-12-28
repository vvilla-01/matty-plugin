package pushsend

import "net/netip"

// Two of this package's rules, for the other place that asks an address a
// signed-in person supplied (picfetch), so that there is one table of
// addresses and one reading of a host's name.

// PublicAddress is whether addr is a globally reachable unicast address: what
// a push server that is not listed must be at.
func PublicAddress(addr netip.Addr) bool {
	return addressAllowed(addr, false, false)
}

// CanonicalHost is a host as this package compares it: see canonicalHost.
func CanonicalHost(host string) (string, error) {
	return canonicalHost(host)
}
