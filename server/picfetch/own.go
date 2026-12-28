package picfetch

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"
)

// Where this server and what stands beside it are reached. Being globally
// reachable is not enough for an address to be somebody else's: asked from
// here, this server's own public address leads back in through the router or
// the reverse proxy, which may answer a request from inside what it refuses
// from outside, and at home every machine has a public IPv6 address of its
// own.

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
	lookup func(ctx context.Context, network, host string) ([]netip.Addr, error)
	ifaces func() ([]net.Addr, error)
	now    func() time.Time

	lock   sync.Mutex
	at     time.Time
	places []netip.Prefix
}

// list is the places as they are now, or were a moment ago. It is an error when
// a name could not be looked up: nothing is fetched on a guess. A name that
// does not exist is no place, and no error.
func (o *ownPlaces) list(ctx context.Context) ([]netip.Prefix, error) {
	o.lock.Lock()
	defer o.lock.Unlock()

	now := o.now()
	if age := now.Sub(o.at); o.places != nil && age >= 0 && age < ownFor {
		return o.places, nil
	}

	places := []netip.Prefix{}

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
		places = append(places, placeOf(ip.Unmap(), ones))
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
			places = append(places, placeOf(ip.Unmap(), 32))
		}
	}

	o.places, o.at = places, now

	return places, nil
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
