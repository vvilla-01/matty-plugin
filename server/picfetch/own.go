package picfetch

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/vvilla-01/matty-plugin/server/pushsend"
)

// Where this server and what stands beside it are reached. Being globally
// reachable is not enough for an address to be somebody else's: asked from
// here, this server's own public address leads back in through the router or
// the reverse proxy, which may answer a request from inside what it refuses
// from outside, and at home every machine has a public IPv6 address of its
// own.
//
// What is known of it is this machine's own networks, where the settings'
// names lead as seen from here, and the addresses an admin lists. Seen from
// here a name can lead to an address of the house, when the house has a name
// server of its own, or to a service in front of it: then the public address
// is not known, and an admin has to list it (docs/security.md).

const (
	// ownFor is how long the names' addresses are believed.
	ownFor = 5 * time.Minute

	// ownTimeout is how long their lookup may take.
	ownTimeout = 5 * time.Second

	// ownBits6 is how much of an IPv6 address is one network's. A provider
	// hands a home or an office a /48 to a /64.
	ownBits6 = 48
)

type ownPlaces struct {
	names  []string
	listed []netip.Prefix
	lookup func(ctx context.Context, network, host string) ([]netip.Addr, error)
	ifaces func() ([]net.Addr, error)
	now    func() time.Time

	// unsure, when set, is told that none of them is a public IPv4 address,
	// so that this server's own can't be told from anybody else's.
	unsure func()

	lock  sync.Mutex
	at    time.Time
	known *ownNow
}

// ownNow is the places as they were found.
type ownNow struct {
	places []netip.Prefix

	// six is whether this machine has a public IPv6 address. Without one, a
	// way out over IPv6 is its host's (a container's, translated), and the
	// host's neighbours can't be told from anybody else: nothing is asked
	// over it.
	six bool
}

func (o *ownNow) has(addr netip.Addr) bool {
	for _, place := range o.places {
		if place.Contains(addr) {
			return true
		}
	}

	return false
}

// list is the places as they are now, or were a moment ago. It is an error when
// a name could not be looked up: nothing is fetched on a guess. A name that
// does not exist is no place, and no error.
func (o *ownPlaces) list(ctx context.Context) (*ownNow, error) {
	o.lock.Lock()
	defer o.lock.Unlock()

	now := o.now()
	if age := now.Sub(o.at); o.known != nil && age >= 0 && age < ownFor {
		return o.known, nil
	}

	found := &ownNow{places: append([]netip.Prefix{}, o.listed...)}

	addrs, err := o.ifaces()
	if err != nil {
		return nil, err
	}
	for _, addr := range addrs {
		network, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(network.IP)
		if !ok {
			continue
		}
		ones, _ := network.Mask.Size()
		ip = ip.Unmap()
		found.places = append(found.places, placeOf(ip, ones))
		found.six = found.six || ip.Is6() && pushsend.PublicAddress(ip)
	}

	ctx, cancel := context.WithTimeout(ctx, ownTimeout)
	defer cancel()

	for _, name := range o.names {
		ips, err := o.lookup(ctx, "ip", name)
		if err != nil {
			var missing *net.DNSError
			if errors.As(err, &missing) && missing.IsNotFound {
				continue
			}

			return nil, err
		}
		for _, ip := range ips {
			found.places = append(found.places, placeOf(ip.Unmap(), 32))
		}
	}

	public := func(place netip.Prefix) bool { return place.Addr().Is4() && pushsend.PublicAddress(place.Addr()) }
	if o.unsure != nil && !slices.ContainsFunc(found.places, public) {
		o.unsure()
	}
	o.known, o.at = found, now

	return found, nil
}

// placeOf is the network an address of this server's stands for: an IPv4
// address with as many bits as it was given with, an IPv6 one with ownBits6.
func placeOf(ip netip.Addr, bits4 int) netip.Prefix {
	ip = ip.WithZone("")
	bits := ownBits6
	if ip.Is4() {
		bits = min(max(bits4, 8), 32)
	}
	place, _ := ip.Prefix(bits)

	return place
}
