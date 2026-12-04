package config

import (
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// The fuzz targets assert invariants of accepted values, not outputs: whatever
// a parser lets through must be safe to hand to the rest of the program.

func FuzzParseSubnet(f *testing.F) {
	for _, seed := range []string{
		"192.168.1.0/24", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/15", "10.2.0.0/15", "10.2.0.0/16",
		"0.0.0.0/0", "fd00::/8", "::ffff:192.168.1.0/120", "192.168.1.5/24",
		"", "/", "192.168.1.0/33", "192.168.1.0/-1", "192.168.1.0/24 ",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		p, err := parseSubnet(s)
		if err != nil {
			if p.IsValid() {
				t.Fatalf("parseSubnet(%q) returned both an error and the prefix %v", s, p)
			}
			return
		}
		if !p.Addr().Is4() {
			t.Fatalf("parseSubnet(%q) accepted a non-IPv4 prefix %v", s, p)
		}
		if p != p.Masked() {
			t.Fatalf("parseSubnet(%q) accepted host bits in %v", s, p)
		}
		// Both ends of the range must be private: the first address and the last.
		first := p.Addr()
		last := lastAddr(p)
		if !first.IsPrivate() || !last.IsPrivate() {
			t.Fatalf("parseSubnet(%q) accepted %v, which spans %v to %v", s, p, first, last)
		}
		if p.Bits() < 16 {
			t.Fatalf("parseSubnet(%q) accepted %v, wider than a /16", s, p)
		}
		if again, err := parseSubnet(p.String()); err != nil || again != p {
			t.Fatalf("parseSubnet(%q) = %v does not round-trip: got %v, %v", s, p, again, err)
		}
	})
}

// lastAddr returns the highest address in an IPv4 prefix.
func lastAddr(p netip.Prefix) netip.Addr {
	a := p.Addr().As4()
	for bit := p.Bits(); bit < 32; bit++ {
		a[bit/8] |= 1 << (7 - bit%8)
	}
	return netip.AddrFrom4(a)
}

func FuzzParsePort(f *testing.F) {
	for _, seed := range []string{"8765", "1", "65535", "0", "65536", "-1", "+80", " 80", "0x50", "80.0", "", "99999999999999999999"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		port, err := parsePort(s)
		if err != nil {
			if port != 0 {
				t.Fatalf("parsePort(%q) returned both an error and port %d", s, port)
			}
			return
		}
		if port == 0 {
			t.Fatalf("parsePort(%q) accepted port 0", s)
		}
		// Agrees with the standard library on everything it accepts.
		n, convErr := strconv.ParseUint(s, 10, 16)
		if convErr != nil || uint16(n) != port {
			t.Fatalf("parsePort(%q) = %d disagrees with strconv: %d, %v", s, port, n, convErr)
		}
	})
}

func FuzzParsePublicHost(f *testing.F) {
	for _, seed := range []string{
		"tunnel.example", "Tunnel.Example", "localhost", "a-b.c", "",
		"https://x", "x:443", "x/y", ".x", "x.", "x..y", "-x", "x-", "*.x", "x y", "tünnel", "\u212a.example",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		host, err := parsePublicHost(s)
		if err != nil {
			if host != "" {
				t.Fatalf("parsePublicHost(%q) returned both an error and host %q", s, host)
			}
			return
		}
		if s == "" {
			if host != "" {
				t.Fatalf("parsePublicHost(\"\") = %q, want empty", host)
			}
			return
		}
		if len(host) > maxHostLen {
			t.Fatalf("parsePublicHost(%q) accepted %d bytes", s, len(host))
		}
		if host != strings.ToLower(host) {
			t.Fatalf("parsePublicHost(%q) = %q is not lower-case", s, host)
		}
		// Nothing that could change the meaning of a Host header comparison.
		if strings.ContainsAny(host, " \t\r\n:/@?#*_\\\x00") {
			t.Fatalf("parsePublicHost(%q) = %q contains a forbidden character", s, host)
		}
		// Lower-casing must not have turned a non-ASCII name into this one.
		if !strings.EqualFold(host, s) || len(host) != len(s) {
			t.Fatalf("parsePublicHost(%q) = %q is not the input lower-cased byte for byte", s, host)
		}
		if again, err := parsePublicHost(host); err != nil || again != host {
			t.Fatalf("parsePublicHost(%q) = %q does not round-trip: got %q, %v", s, host, again, err)
		}
	})
}

func FuzzParseNtfyURL(f *testing.F) {
	for _, seed := range []string{
		"https://ntfy.example/topic", "http://192.168.1.5:8080/alerts", "",
		"ntfy.example/topic", "file:///etc/passwd", "https:///topic",
		"https://user:pass@ntfy.example/topic", "https://ntfy.example/topic#frag",
		"https://ntfy.example/topic\r\nX-Evil: 1", "https://[::1]/t", "HTTPS://NTFY.EXAMPLE/T",
		"https://ntfy.example:65536/t", "https://ntfy.example:/t", "https://ntfy.example/t?a b", "https://ntfy.example/t?", "https://ntfy%2eexample/t", "http://[fe80::1%25eth0]/t",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		secret, host, err := parseNtfyURL(s)
		if err != nil {
			if secret.IsSet() || host != "" {
				t.Fatalf("parseNtfyURL(%q) returned an error together with a value", s)
			}
			// No message may quote the input: the topic is a secret.
			if len(s) >= 8 && strings.Contains(err.Error(), s) {
				t.Fatalf("parseNtfyURL error echoes its input")
			}
			return
		}
		if s == "" {
			if secret.IsSet() || host != "" {
				t.Fatalf("parseNtfyURL(\"\") returned a value, want alerts disabled")
			}
			return
		}
		raw := secret.Reveal()
		if len(raw) > 3*maxURLLen {
			t.Fatalf("parseNtfyURL(%q) produced %d bytes", s, len(raw))
		}
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parseNtfyURL(%q) accepted a value that does not re-parse: %v", s, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			t.Fatalf("parseNtfyURL(%q) accepted scheme %q", s, u.Scheme)
		}
		if u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
			t.Fatalf("parseNtfyURL(%q) kept credentials, a query or a fragment", s)
		}
		if port := u.Port(); port != "" {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				t.Fatalf("parseNtfyURL(%q) accepted port %q", s, port)
			}
		}
		if strings.HasSuffix(u.Host, ":") {
			t.Fatalf("parseNtfyURL(%q) accepted an empty port", s)
		}
		if host == "" || !strings.EqualFold(u.Hostname(), host) {
			t.Fatalf("parseNtfyURL(%q): host %q does not match the URL host %q", s, host, u.Hostname())
		}
		// The host is logged, so it must be short and plain.
		if len(host) > maxHostLen || !isVisibleASCII(host) || host != strings.ToLower(host) {
			t.Fatalf("parseNtfyURL(%q): host %q is not safe to log", s, host)
		}
		// Safe to place in a request line or header.
		if !isVisibleASCII(raw) {
			t.Fatalf("parseNtfyURL(%q) = %q contains a space, control or non-ASCII byte", s, raw)
		}
	})
}

func FuzzParseToken(f *testing.F) {
	for _, seed := range []string{
		testToken, testToken[:31], strings.Repeat("a", 32), strings.Repeat(testToken, 17),
		testToken + "\n", strings.Repeat("é", 32), "",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		secret, err := parseToken(s)
		if err != nil {
			if secret.IsSet() {
				t.Fatalf("parseToken returned both an error and a value")
			}
			// The message must not depend on the input, so it cannot leak it.
			switch err.Error() {
			case "is required: set it to a random secret of at least 32 characters",
				"must be 32 to 512 characters long",
				"is too repetitive: generate it with 'openssl rand -hex 32'",
				"must contain only printable ASCII characters and no spaces":
			default:
				t.Fatalf("parseToken returned an unexpected message: %q", err)
			}
			return
		}
		got := secret.Reveal()
		if got != s {
			t.Fatalf("parseToken changed an accepted token")
		}
		if len(got) < MinTokenLen || len(got) > maxTokenLen {
			t.Fatalf("parseToken accepted a token of %d bytes", len(got))
		}
		if !isVisibleASCII(got) {
			t.Fatalf("parseToken accepted a byte outside printable ASCII")
		}
		if !secret.Equal(s) || secret.Equal(s+"x") {
			t.Fatalf("an accepted token must equal itself and nothing longer")
		}
	})
}

func FuzzParseBind(f *testing.F) {
	for _, seed := range []string{
		"127.0.0.1", "::1", "127.0.0.2", "0.0.0.0", "::", "192.168.1.10",
		"::ffff:127.0.0.1", "fe80::1%eth0", "localhost", "127.0.0.1:80", "",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		addr, err := parseBind(s)
		if err != nil {
			if addr.IsValid() {
				t.Fatalf("parseBind(%q) returned both an error and %v", s, addr)
			}
			return
		}
		if !addr.IsLoopback() || addr.Zone() != "" {
			t.Fatalf("parseBind(%q) accepted %v, which is not a plain loopback address", s, addr)
		}
	})
}

func FuzzParseDBPath(f *testing.F) {
	for _, seed := range []string{
		"netwatch.db", "/var/lib/netwatch/netwatch.db", "a b/c.db", "", "   ",
		":memory:", "file:x.db", "a#b", "a%00b", "x.db?_pragma=journal_mode(OFF)", "x\x00y", "x\ny",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		path, err := parseDBPath(s)
		if err != nil {
			if path != "" {
				t.Fatalf("parseDBPath(%q) returned both an error and %q", s, path)
			}
			return
		}
		if path != s {
			t.Fatalf("parseDBPath(%q) changed an accepted path to %q", s, path)
		}
		if len(path) > maxPathLen || strings.TrimSpace(path) == "" {
			t.Fatalf("parseDBPath(%q) accepted a blank or oversized path", s)
		}
		// Nothing SQLite could read as a URI, a parameter list or a memory database.
		if strings.ContainsAny(path, "?#%\x00\r\n") || strings.HasPrefix(path, "file:") || strings.Contains(path, ":memory:") {
			t.Fatalf("parseDBPath(%q) accepted a value SQLite could read as a DSN", s)
		}
	})
}
