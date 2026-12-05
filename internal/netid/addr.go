package netid

import (
	"errors"
	"net/netip"
	"strings"
)

// Errors from ParsePrivateAddr.
var (
	// ErrInvalidAddr reports a string that is not one plain IPv4 address.
	ErrInvalidAddr = errors.New("not an IPv4 address")
	// ErrOutsideSubnet reports an address outside the monitored subnet.
	ErrOutsideSubnet = errors.New("address is outside the monitored subnet")
	// ErrNotPrivate reports an address that is not in a private range.
	ErrNotPrivate = errors.New("address is not in a private range")
)

// PrivateAddr is an IPv4 address in a private range (RFC 1918) that was
// inside the monitored subnet when it was parsed. It is the only kind of
// address Netwatch will scan. The zero value is not an address: IsValid
// reports false for it.
type PrivateAddr struct {
	addr netip.Addr
}

// ParsePrivateAddr accepts one dotted-quad IPv4 address, with optional
// surrounding whitespace, that is private and inside subnet.
//
// It is stricter than the prototype, which took any address inside the
// subnet. Hostnames, ranges, lists, IPv6 in any form (including IPv4-mapped)
// and anything starting with a hyphen are ErrInvalidAddr. The private check
// does not rely on subnet being private: configuration enforces that too.
//
// The subnet's first and last addresses (network and broadcast) are accepted,
// as in the prototype: they are single addresses inside the subnet, and on a
// /31 or /32 they are ordinary hosts.
func ParsePrivateAddr(s string, subnet netip.Prefix) (PrivateAddr, error) {
	if len(s) > maxInputLen {
		return PrivateAddr{}, ErrInvalidAddr
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || !addr.Is4() {
		return PrivateAddr{}, ErrInvalidAddr
	}
	if !subnet.Contains(addr) {
		return PrivateAddr{}, ErrOutsideSubnet
	}
	if !addr.IsPrivate() {
		return PrivateAddr{}, ErrNotPrivate
	}
	return PrivateAddr{addr: addr}, nil
}

// IsValid reports whether p came from ParsePrivateAddr. Code about to act on
// an address checks this so a zero value can never be scanned.
func (p PrivateAddr) IsValid() bool {
	return p.addr.IsValid()
}

// Addr returns the address. It is the invalid netip.Addr for the zero value.
func (p PrivateAddr) Addr() netip.Addr {
	return p.addr
}

// String returns the dotted-quad form, or "invalid IP" for the zero value.
func (p PrivateAddr) String() string {
	return p.addr.String()
}
