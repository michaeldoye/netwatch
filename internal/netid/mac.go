// Package netid holds the validated network identifiers Netwatch works with.
//
// Strings that arrive from the agent or from the network are converted to
// these types at the boundary, so an unvalidated string cannot reach the
// store or an external command. Errors are fixed messages: they never repeat
// the rejected input.
package netid

import (
	"errors"
	"strings"
)

// maxInputLen bounds how much of an untrusted string a parser will look at.
// It leaves room for generous padding around the longest valid identifier.
const maxInputLen = 64

// ErrInvalidMAC reports a string that is not a MAC address.
var ErrInvalidMAC = errors.New("not a MAC address")

const (
	macBytes   = 6
	macTextLen = macBytes*3 - 1 // two digits per byte and five separators
	hexDigits  = "0123456789abcdef"
)

// invalidMAC is what String returns for the zero MAC. It is not a parsable
// address, so it can never be mistaken for one.
const invalidMAC = "invalid MAC"

// MAC is a 48-bit hardware address. It is comparable. The zero value is not
// an address: IsValid reports false for it, which keeps an unset field or a
// dropped error apart from the parsed address 00:00:00:00:00:00.
type MAC struct {
	b     [macBytes]byte
	valid bool
}

// ParseMAC accepts six pairs of hex digits separated by colons or hyphens, in
// either case, with optional surrounding whitespace. Anything else is
// ErrInvalidMAC.
//
// Those are the forms the prototype's norm_mac accepts, with two narrowings:
// input longer than 64 bytes is rejected before it is trimmed, and the
// whitespace trimmed is Unicode white space, which leaves out the control
// characters 0x1c to 0x1f that Python's strip removes.
func ParseMAC(s string) (MAC, error) {
	if len(s) > maxInputLen {
		return MAC{}, ErrInvalidMAC
	}
	s = strings.TrimSpace(s)
	if len(s) != macTextLen {
		return MAC{}, ErrInvalidMAC
	}
	var m MAC
	for i := range macBytes {
		hi, okHi := unhex(s[i*3])
		lo, okLo := unhex(s[i*3+1])
		if !okHi || !okLo {
			return MAC{}, ErrInvalidMAC
		}
		if i < macBytes-1 && s[i*3+2] != ':' && s[i*3+2] != '-' {
			return MAC{}, ErrInvalidMAC
		}
		m.b[i] = hi<<4 | lo
	}
	m.valid = true
	return m, nil
}

// IsValid reports whether m came from ParseMAC. Code about to store or look
// up an address checks this so a zero value never becomes a device key.
func (m MAC) IsValid() bool {
	return m.valid
}

// String returns the address in lower case with colons, the form stored in
// the database, or "invalid MAC" for the zero value.
func (m MAC) String() string {
	if !m.valid {
		return invalidMAC
	}
	out := make([]byte, 0, macTextLen)
	for i, b := range m.b {
		if i > 0 {
			out = append(out, ':')
		}
		out = append(out, hexDigits[b>>4], hexDigits[b&0x0f])
	}
	return string(out)
}

func unhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}
