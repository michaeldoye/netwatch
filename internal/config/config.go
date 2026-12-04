// Package config reads Netwatch's configuration from the environment and
// validates all of it at startup. A Config that exists is valid.
//
// Error messages name the offending variable and never echo its value: a
// secret pasted into the wrong variable must not end up in a log.
package config

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"strings"
)

// Limits on configuration values.
const (
	MinTokenLen = 32
	maxTokenLen = 512
	// minTokenDistinct rejects placeholder tokens such as 32 repeated
	// characters. A random hex token of 32 characters has about 14.
	minTokenDistinct = 8
	// minSubnetBits caps the scan surface at 65,536 addresses.
	minSubnetBits = 16
	maxURLLen     = 2048
	maxHostLen    = 253
	maxLabelLen   = 63
	maxPathLen    = 4096
	maxPortLen    = 5
	maxPort       = 65535
)

// Defaults used when a variable is unset or empty.
const (
	defaultSubnet = "192.168.1.0/24"
	defaultDB     = "netwatch.db"
	defaultBind   = "127.0.0.1"
	defaultPort   = "8765"
)

const redacted = "REDACTED"

// Secret holds a value that must never be logged or formatted. Every
// formatting verb, slog and the text and JSON encoders print the word
// REDACTED. Reveal is the only way to read it.
//
// The value sits behind a pointer on purpose. When a Secret is held in an
// unexported field of another struct, fmt cannot call its methods and prints
// the fields by reflection instead: a nested pointer is printed as an address,
// never followed.
type Secret struct {
	value *string
}

func newSecret(v string) Secret {
	if v == "" {
		return Secret{}
	}
	return Secret{value: &v}
}

// Reveal returns the secret, or the empty string when unset. Call it only at
// the point of use.
func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}

// IsSet reports whether the secret holds a value.
func (s Secret) IsSet() bool { return s.value != nil }

// Equal reports whether candidate matches the secret, in time that does not
// depend on where they differ. Both sides are hashed first so the comparison
// runs over fixed-length digests. An unset secret equals nothing.
func (s Secret) Equal(candidate string) bool {
	if s.value == nil {
		return false
	}
	want := sha256.Sum256([]byte(*s.value))
	got := sha256.Sum256([]byte(candidate))
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1
}

// MarshalText implements encoding.TextMarshaler, which encoding/json also
// uses, so an encoded Secret is the fixed marker.
func (s Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// String returns a fixed marker, never the secret.
func (s Secret) String() string { return redacted }

// Format implements fmt.Formatter so that every verb, including %#v and %d,
// prints the marker.
func (s Secret) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, redacted) // fmt.State buffers in memory: the error is always nil.
}

// LogValue implements slog.LogValuer.
func (s Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// Config is the validated configuration shared by both binaries.
type Config struct {
	// Token is the bearer token every MCP request must present.
	Token Secret
	// Subnet is the private IPv4 network that rescan_host may target.
	Subnet netip.Prefix
	// NtfyURL is the alert endpoint. The topic in its path is a capability, so
	// it is held as a secret. Unset means alerts are disabled.
	NtfyURL Secret
	// NtfyHost is the host part of NtfyURL, kept for logs.
	NtfyHost string
	// PublicHost is the lower-case Host header the MCP tunnel sends, or empty.
	PublicHost string
	// DBPath is the SQLite database file.
	DBPath string
	// Bind and Port are the listen address of the MCP server.
	Bind netip.Addr
	Port uint16
}

// ListenAddr returns the address the MCP server listens on.
func (c Config) ListenAddr() netip.AddrPort {
	return netip.AddrPortFrom(c.Bind, c.Port)
}

// String returns a one-line description that is safe to print.
func (c Config) String() string {
	return fmt.Sprintf("config{listen=%s subnet=%s db=%q public_host=%q ntfy_host=%q token=%s}",
		c.ListenAddr(), c.Subnet, c.DBPath, c.PublicHost, c.NtfyHost, redacted)
}

// Format implements fmt.Formatter so that every verb prints the safe form.
func (c Config) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, c.String()) // fmt.State buffers in memory: the error is always nil.
}

// LogValue implements slog.LogValuer with secrets redacted.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("listen", c.ListenAddr().String()),
		slog.String("subnet", c.Subnet.String()),
		slog.String("db", c.DBPath),
		slog.String("public_host", c.PublicHost),
		slog.String("ntfy_host", c.NtfyHost),
		slog.String("token", redacted),
	)
}

// Load reads and validates the configuration through getenv, normally
// os.Getenv. An unset or empty variable takes its default. It reports every
// invalid variable at once and returns the zero Config on any error.
func Load(getenv func(string) string) (Config, error) {
	if getenv == nil {
		return Config{}, errors.New("invalid configuration: no environment source")
	}
	get := func(key, fallback string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return fallback
	}

	var (
		cfg  Config
		errs []error
	)
	check := func(key string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
		}
	}

	var err error
	cfg.Token, err = parseToken(getenv("NETWATCH_TOKEN"))
	check("NETWATCH_TOKEN", err)

	cfg.Subnet, err = parseSubnet(get("NETWATCH_SUBNET", defaultSubnet))
	check("NETWATCH_SUBNET", err)

	cfg.NtfyURL, cfg.NtfyHost, err = parseNtfyURL(getenv("NETWATCH_NTFY_URL"))
	check("NETWATCH_NTFY_URL", err)

	cfg.PublicHost, err = parsePublicHost(getenv("NETWATCH_PUBLIC_HOST"))
	check("NETWATCH_PUBLIC_HOST", err)

	cfg.DBPath, err = parseDBPath(get("NETWATCH_DB", defaultDB))
	check("NETWATCH_DB", err)

	cfg.Bind, err = parseBind(get("NETWATCH_BIND", defaultBind))
	check("NETWATCH_BIND", err)

	cfg.Port, err = parsePort(get("NETWATCH_PORT", defaultPort))
	check("NETWATCH_PORT", err)

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return cfg, nil
}

func parseToken(s string) (Secret, error) {
	if s == "" {
		return Secret{}, errors.New("is required: set it to a random secret of at least 32 characters")
	}
	if len(s) < MinTokenLen || len(s) > maxTokenLen {
		return Secret{}, fmt.Errorf("must be %d to %d characters long", MinTokenLen, maxTokenLen)
	}
	// Printable ASCII without the space: safe inside an HTTP header.
	if !isVisibleASCII(s) {
		return Secret{}, errors.New("must contain only printable ASCII characters and no spaces")
	}
	var seen [256]bool
	distinct := 0
	for i := 0; i < len(s); i++ {
		if !seen[s[i]] {
			seen[s[i]] = true
			distinct++
		}
	}
	if distinct < minTokenDistinct {
		return Secret{}, errors.New("is too repetitive: generate it with 'openssl rand -hex 32'")
	}
	return newSecret(s), nil
}

// isVisibleASCII reports whether every byte of s is printable ASCII other
// than the space.
func isVisibleASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// privateBlocks are the RFC 1918 networks. A scan target must sit inside one.
func privateBlocks() [3]netip.Prefix {
	return [3]netip.Prefix{
		netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 0, 0, 0}), 8),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{172, 16, 0, 0}), 12),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 168, 0, 0}), 16),
	}
}

func parseSubnet(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, errors.New("must be an IPv4 network in CIDR form, for example 192.168.1.0/24")
	}
	if !p.Addr().Is4() {
		return netip.Prefix{}, errors.New("must be an IPv4 network")
	}
	if p != p.Masked() {
		return netip.Prefix{}, errors.New("must be a network address with no host bits set")
	}
	if p.Bits() < minSubnetBits {
		return netip.Prefix{}, fmt.Errorf("must be a /%d network or smaller", minSubnetBits)
	}
	if inPrivateBlock(p) {
		return p, nil
	}
	return netip.Prefix{}, errors.New("must lie inside 10.0.0.0/8, 172.16.0.0/12 or 192.168.0.0/16")
}

// inPrivateBlock reports whether the whole of p lies inside one RFC 1918
// network.
func inPrivateBlock(p netip.Prefix) bool {
	for _, block := range privateBlocks() {
		// The whole prefix must fit, not only its first address:
		// 192.168.0.0/15 starts in private space and ends outside it.
		if block.Contains(p.Addr()) && p.Bits() >= block.Bits() {
			return true
		}
	}
	return false
}

func parseNtfyURL(s string) (Secret, string, error) {
	if s == "" {
		return Secret{}, "", nil
	}
	if len(s) > maxURLLen {
		return Secret{}, "", fmt.Errorf("must be at most %d bytes", maxURLLen)
	}
	// Checked before parsing: the value ends up in a request line.
	if !isVisibleASCII(s) {
		return Secret{}, "", errors.New("must contain only printable ASCII characters and no spaces")
	}
	u, err := url.Parse(s)
	if err != nil {
		// The parse error quotes its input, so it is not wrapped.
		return Secret{}, "", errors.New("must be a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return Secret{}, "", errors.New("must be an http or https URL")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return Secret{}, "", errors.New("must include a host")
	}
	if !validHost(host) {
		return Secret{}, "", errors.New("must have a plain DNS name or IP address as its host")
	}
	if u.User != nil {
		return Secret{}, "", errors.New("must not contain credentials")
	}
	if u.Fragment != "" || strings.Contains(s, "#") {
		return Secret{}, "", errors.New("must not contain a fragment")
	}
	// A port, when given, must be usable, so a typo fails at startup and not
	// at the first alert. A trailing colon with no port is refused as well.
	if strings.HasSuffix(u.Host, ":") {
		return Secret{}, "", errors.New("must not have an empty port")
	}
	if port := u.Port(); port != "" {
		if _, err := parsePort(port); err != nil {
			return Secret{}, "", errors.New("must use a port from 1 to 65535")
		}
	}
	if u.RawQuery != "" || u.ForceQuery {
		return Secret{}, "", errors.New("must not contain a query string")
	}
	return newSecret(u.String()), host, nil
}

func parsePublicHost(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	// ASCII is checked before lower-casing: some non-ASCII letters, such as
	// the Kelvin sign, lower-case into ASCII ones.
	if !isVisibleASCII(s) || !validDNSName(strings.ToLower(s)) {
		return "", errors.New("must be a bare DNS name such as tunnel.example.com, with no scheme, port or path")
	}
	return strings.ToLower(s), nil
}

// validDNSName reports whether s is a lower-case DNS name of at most 253
// bytes made of valid labels.
func validDNSName(s string) bool {
	if s == "" || len(s) > maxHostLen {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if !validLabel(label) {
			return false
		}
	}
	return true
}

// validHost reports whether s is a lower-case DNS name or an IP address
// without a zone.
func validHost(s string) bool {
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Zone() == ""
	}
	return validDNSName(s)
}

// validLabel reports whether s is a lower-case DNS label: letters, digits and
// inner hyphens, 1 to 63 bytes.
func validLabel(s string) bool {
	if s == "" || len(s) > maxLabelLen {
		return false
	}
	if s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func parseDBPath(s string) (string, error) {
	if len(s) > maxPathLen {
		return "", fmt.Errorf("must be at most %d bytes", maxPathLen)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] == 0x7f {
			return "", errors.New("must not contain control characters")
		}
	}
	if strings.TrimSpace(s) == "" {
		return "", errors.New("must not be blank")
	}
	// The store builds the SQLite DSN itself. A value that could be read as a
	// DSN would let the environment turn off WAL or point at a database that
	// forgets the audit log and rate limits on restart.
	// '#' and '%' are refused too: in a SQLite URI one ends the file name and
	// the other starts an escape, so either could open a different file.
	if strings.ContainsAny(s, "?#%") || strings.HasPrefix(s, "file:") || strings.Contains(s, ":memory:") {
		return "", errors.New("must be a plain file path, not a SQLite URI or in-memory database")
	}
	return s, nil
}

func parseBind(s string) (netip.Addr, error) {
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" || a.Is4In6() {
		return netip.Addr{}, errors.New("must be an IP address such as 127.0.0.1, not a host name")
	}
	// The MCP tunnel connects locally, so nothing needs a wider bind. Allowing
	// one is a security decision to make deliberately, not through a variable.
	if !a.IsLoopback() {
		return netip.Addr{}, errors.New("must be a loopback address: 127.0.0.0/8 or ::1")
	}
	return a, nil
}

func parsePort(s string) (uint16, error) {
	invalid := fmt.Errorf("must be a whole number from 1 to %d", maxPort)
	if s == "" || len(s) > maxPortLen {
		return 0, invalid
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, invalid
		}
		n = n*10 + int(s[i]-'0')
	}
	if n < 1 || n > maxPort {
		return 0, invalid
	}
	return uint16(n), nil
}
