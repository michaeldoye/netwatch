package netid

import (
	"errors"
	"strings"
	"testing"
)

func TestParseMAC(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"lower case with colons", "aa:bb:cc:dd:ee:ff", "aa:bb:cc:dd:ee:ff"},
		{"upper case with hyphens", "AA-BB-CC-DD-EE-FF", "aa:bb:cc:dd:ee:ff"},
		{"mixed case", "aA:Bb:0c:1D:e2:F3", "aa:bb:0c:1d:e2:f3"},
		{"mixed separators, as the prototype allows", "aa:bb-cc:dd-ee:ff", "aa:bb:cc:dd:ee:ff"},
		{"surrounding whitespace", "  aa:bb:cc:dd:ee:ff\r\n", "aa:bb:cc:dd:ee:ff"},
		{"all zeros", "00:00:00:00:00:00", "00:00:00:00:00:00"},
		{"all ones", "ff:ff:ff:ff:ff:ff", "ff:ff:ff:ff:ff:ff"},
		{"digits only", "01:23:45:67:89:10", "01:23:45:67:89:10"},
		{"longest input that is read", strings.Repeat(" ", maxInputLen-17) + "aa:bb:cc:dd:ee:ff", "aa:bb:cc:dd:ee:ff"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseMAC(tt.in)
			if err != nil {
				t.Fatalf("ParseMAC(%q): unexpected error: %v", tt.in, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseMAC(%q) = %q, want %q", tt.in, got.String(), tt.want)
			}
			if !got.IsValid() {
				t.Errorf("ParseMAC(%q).IsValid() = false, want true", tt.in)
			}
		})
	}
}

func TestParseMACRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
	}{
		{"empty", ""},
		{"whitespace only", "   "},
		{"five pairs", "aa:bb:cc:dd:ee"},
		{"seven pairs", "aa:bb:cc:dd:ee:ff:00"},
		{"no separators", "aabbccddeeff"},
		{"dotted form", "aabb.ccdd.eeff"},
		{"dot separators", "aa.bb.cc.dd.ee.ff"},
		{"single digit group", "a:bb:cc:dd:ee:ff"},
		{"three digit group", "aaa:bb:cc:dd:ee:f"},
		{"non-hex letter", "gg:bb:cc:dd:ee:ff"},
		{"trailing separator", "aa:bb:cc:dd:ee:ff:"},
		{"leading separator", ":aa:bb:cc:dd:ee:ff"},
		{"separator in place of a digit", "aa:bb:cc:dd:ee::"},
		{"inner whitespace", "aa:bb:cc: dd:ee:f"},
		{"embedded NUL", "aa:bb:cc:dd:ee:f\x00"},
		{"NUL after a valid address", "aa:bb:cc:dd:ee:ff\x00"},
		{"full-width digits", "００:00:00:00:00"},
		{"sign accepted by strconv", "+a:bb:cc:dd:ee:ff"},
		{"hex prefix", "0x:bb:cc:dd:ee:ff"},
		{"shell after a valid address", "aa:bb:cc:dd:ee:ff; rm -rf /"},
		{"SQL after a valid address", "aa:bb:cc:dd:ee:ff' OR '1'='1"},
		{"one byte over the input cap", strings.Repeat(" ", maxInputLen-16) + "aa:bb:cc:dd:ee:ff"},
		{"very long", strings.Repeat("aa:", 1<<20)},
		{"invalid UTF-8", "aa:bb:cc:dd:ee:\xff\xfe"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseMAC(tt.in)
			if !errors.Is(err, ErrInvalidMAC) {
				t.Fatalf("ParseMAC(%.40q) error = %v, want ErrInvalidMAC", tt.in, err)
			}
			if got != (MAC{}) {
				t.Errorf("ParseMAC(%.40q) returned %v with its error, want the zero MAC", tt.in, got)
			}
			// The error is a fixed message: untrusted input is never echoed.
			if err.Error() != ErrInvalidMAC.Error() {
				t.Errorf("ParseMAC(%.40q) error text = %q, want exactly %q", tt.in, err.Error(), ErrInvalidMAC.Error())
			}
		})
	}
}

// The zero value must be recognisable, so an unset field or a dropped error
// is never mistaken for the real address 00:00:00:00:00:00.
func TestZeroMACIsNotValid(t *testing.T) {
	t.Parallel()
	var zero MAC
	if zero.IsValid() {
		t.Error("zero MAC.IsValid() = true, want false")
	}
	if _, err := ParseMAC(zero.String()); !errors.Is(err, ErrInvalidMAC) {
		t.Errorf("zero MAC.String() = %q parses as an address (error %v), want ErrInvalidMAC", zero.String(), err)
	}
	zeros, err := ParseMAC("00:00:00:00:00:00")
	if err != nil {
		t.Fatalf("ParseMAC(all zeros): unexpected error: %v", err)
	}
	if zeros == zero {
		t.Error("the parsed all-zeros address equals the zero MAC, want them distinct")
	}
}

func TestMACIsComparable(t *testing.T) {
	t.Parallel()
	a, errA := ParseMAC("AA-BB-CC-DD-EE-FF")
	b, errB := ParseMAC("aa:bb:cc:dd:ee:ff")
	if errA != nil || errB != nil {
		t.Fatalf("ParseMAC: unexpected errors: %v, %v", errA, errB)
	}
	if a != b {
		t.Errorf("two spellings of one address compare unequal: %v != %v", a, b)
	}
}

func FuzzParseMAC(f *testing.F) {
	for _, seed := range []string{
		"aa:bb:cc:dd:ee:ff", "AA-BB-CC-DD-EE-FF", " 00:11:22:33:44:55\n", "",
		"aabbccddeeff", "aa:bb:cc:dd:ee", "aa:bb:cc:dd:ee:ff:00", "gg:hh:ii:jj:kk:ll",
		"aa:bb:cc:dd:ee:ff; id", "\x00\xff", "００:00:00:00:00",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		mac, err := ParseMAC(in)
		if err != nil {
			if !errors.Is(err, ErrInvalidMAC) {
				t.Fatalf("ParseMAC(%q) error = %v, want ErrInvalidMAC", in, err)
			}
			if mac != (MAC{}) {
				t.Fatalf("ParseMAC(%q) returned %v with an error", in, mac)
			}
			return
		}
		if !mac.IsValid() {
			t.Fatalf("ParseMAC(%q) accepted the input but IsValid() = false", in)
		}
		out := mac.String()
		if len(out) != 17 {
			t.Fatalf("ParseMAC(%q).String() = %q, want 17 bytes", in, out)
		}
		if strings.Trim(out, "0123456789abcdef:") != "" {
			t.Fatalf("ParseMAC(%q).String() = %q, want only lower-case hex and colons", in, out)
		}
		// The prototype's normalisation, applied to an accepted input, gives
		// the same text.
		if want := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(in)), "-", ":"); out != want {
			t.Fatalf("ParseMAC(%q).String() = %q, want %q", in, out, want)
		}
		again, err := ParseMAC(out)
		if err != nil || again != mac {
			t.Fatalf("round trip of %q: got %v, %v", out, again, err)
		}
	})
}
