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
// server of its own, or to a service in front of it; and a name can lag behind
// an address that has just changed. Then the public address is not known, and
// what holds is Client.control's port and an admin's firewall
// (docs/security.md).

const (
	// ownFor is how long the names' addresses are believed, ownKept how long
	// one that a name led to counts after it no longer does, and ownStuck how
	// long a name that can't be looked up is not tried again: nothing is
	// fetched meanwhile, and nobody waits to be told so.
	ownFor   = time.Minute
	ownKept  = 24 * time.Hour
	ownStuck = 20 * time.Second

	// ownTimeout is how long their lookup may take.
	ownTimeout = 5 * time.Second

	// ownBits6 is how much of an IPv6 address is one network's. A provider
	// hands a home or an office a /48 to a /64.
	ownBits6 = 48
)

// errOwnStuck is a name that could not be looked up a moment ago.
var errOwnStuck = errors.New("one of this server's names can't be looked up")

type ownPlaces struct {
	names  []string
	listed []netip.Prefix
	lookup func(ctx context.Context, network, host string) ([]netip.Addr, error)
	ifaces func() ([]net.Addr, error)
	now    func() time.Time

	// unsure, when set, is told that none of them is a public IPv4 address,
	// so that this server's own can't be told from anybody else's; stuck, that
	// a name can't be looked up.
	unsure func()
	stuck  func(name string)

	lock   sync.Mutex
	at     time.Time
	known  *ownNow
	failed time.Time

	// led is where the names led, and when they last did.
	led map[netip.Prefix]time.Time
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
	if age := now.Sub(o.failed); !o.failed.IsZero() && age >= 0 && age < ownStuck {
		return nil, errOwnStuck
	}

	found := &ownNow{}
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

	led, name, err := o.look(ctx, found.six)
	if err != nil {
		// Unless it was the caller who had enough.
		if ctx.Err() == nil {
			o.failed = o.now()
			if o.stuck != nil {
				o.stuck(name)
			}
		}

		return nil, err
	}
	if o.led == nil {
		o.led = map[netip.Prefix]time.Time{}
	}
	for _, place := range led {
		o.led[place] = now
	}
	for place, last := range o.led {
		if now.Sub(last) >= ownKept {
			delete(o.led, place)
			continue
		}
		found.places = append(found.places, place)
	}

	// Of the listed ones, only a single address can be this server's own.
	known := slices.ContainsFunc(found.places, isPublic4) ||
		slices.ContainsFunc(o.listed, func(place netip.Prefix) bool { return place.IsSingleIP() && isPublic4(place) })
	if o.unsure != nil && !known {
		o.unsure()
	}
	found.places = append(found.places, o.listed...)
	o.known, o.at, o.failed = found, now, time.Time{}

	return found, nil
}

func isPublic4(place netip.Prefix) bool {
	return place.Addr().Is4() && pushsend.PublicAddress(place.Addr())
}

// look is where every name leads, or which of them could not be looked up. The
// two families are asked for apart: asked for together, one's answer hides
// that the other's never came.
func (o *ownPlaces) look(ctx context.Context, six bool) (led []netip.Prefix, stuck string, err error) {
	ctx, cancel := context.WithTimeout(ctx, ownTimeout)
	defer cancel()

	type question struct {
		name, family string
		ips          []netip.Addr
		err          error
	}
	questions := []*question{}
	for _, name := range o.names {
		if ip, err := netip.ParseAddr(name); err == nil {
			led = append(led, placeOf(ip.Unmap(), 32))
			continue
		}
		questions = append(questions, &question{name: name, family: "ip4"})
		if six {
			questions = append(questions, &question{name: name, family: "ip6"})
		}
	}

	var asked sync.WaitGroup
	for _, q := range questions {
		asked.Go(func() { q.ips, q.err = o.lookup(ctx, q.family, q.name) })
	}
	asked.Wait()

	for _, q := range questions {
		if q.err != nil && !noneThere(q.err) {
			return nil, q.name, q.err
		}
		for _, ip := range q.ips {
			led = append(led, placeOf(ip.Unmap(), 32))
		}
	}

	return led, "", nil
}

// noneThere is whether a lookup failed because there is nothing to find: no
// such name, or, for one that this machine knows by itself, no address of the
// family asked for.
func noneThere(err error) bool {
	var missing *net.DNSError
	var otherFamily *net.AddrError

	return errors.As(err, &missing) && missing.IsNotFound || errors.As(err, &otherFamily)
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
