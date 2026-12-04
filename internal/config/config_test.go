package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
)

// testToken is a dummy value of the minimum accepted length.
const testToken = "0123456789abcdef0123456789abcdef"

// tok returns a token-shaped string of n bytes with plenty of distinct
// characters, for length boundary cases.
func tok(n int) string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	var b strings.Builder
	for i := range n {
		b.WriteByte(alphabet[i%len(alphabet)])
	}
	return b.String()
}

// env returns a getenv function over a fixed map, so tests never read the
// real environment.
func env(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

// validEnv returns a complete, valid environment with one variable overridden.
func validEnv(key, value string) map[string]string {
	vars := map[string]string{
		"NETWATCH_TOKEN":       testToken,
		"NETWATCH_SUBNET":      "10.20.0.0/16",
		"NETWATCH_NTFY_URL":    "https://ntfy.example/private-topic",
		"NETWATCH_PUBLIC_HOST": "tunnel.example",
		"NETWATCH_DB":          "/var/lib/netwatch/netwatch.db",
		"NETWATCH_BIND":        "127.0.0.1",
		"NETWATCH_PORT":        "9000",
	}
	if key != "" {
		vars[key] = value
	}
	return vars
}

func TestLoadDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := Load(env(map[string]string{"NETWATCH_TOKEN": testToken}))
	if err != nil {
		t.Fatalf("Load with only the token set: unexpected error: %v", err)
	}
	if got := cfg.Token.Reveal(); got != testToken {
		t.Errorf("Token.Reveal() = %q, want the configured token", got)
	}
	if got, want := cfg.Subnet, netip.MustParsePrefix("192.168.1.0/24"); got != want {
		t.Errorf("Subnet = %v, want %v", got, want)
	}
	if cfg.NtfyURL.IsSet() || cfg.NtfyHost != "" {
		t.Errorf("NtfyURL set=%t NtfyHost=%q, want both empty when unset", cfg.NtfyURL.IsSet(), cfg.NtfyHost)
	}
	if cfg.PublicHost != "" {
		t.Errorf("PublicHost = %q, want empty when unset", cfg.PublicHost)
	}
	if got, want := cfg.DBPath, "netwatch.db"; got != want {
		t.Errorf("DBPath = %q, want %q", got, want)
	}
	if got, want := cfg.ListenAddr(), netip.MustParseAddrPort("127.0.0.1:8765"); got != want {
		t.Errorf("ListenAddr() = %v, want %v", got, want)
	}
	if !cfg.Bind.IsLoopback() {
		t.Errorf("Bind = %v, want a loopback address by default", cfg.Bind)
	}
}

func TestLoadAllSet(t *testing.T) {
	t.Parallel()
	cfg, err := Load(env(validEnv("", "")))
	if err != nil {
		t.Fatalf("Load with every variable set: unexpected error: %v", err)
	}
	if got, want := cfg.Subnet, netip.MustParsePrefix("10.20.0.0/16"); got != want {
		t.Errorf("Subnet = %v, want %v", got, want)
	}
	if got, want := cfg.NtfyURL.Reveal(), "https://ntfy.example/private-topic"; got != want {
		t.Errorf("NtfyURL.Reveal() = %q, want %q", got, want)
	}
	if got, want := cfg.NtfyHost, "ntfy.example"; got != want {
		t.Errorf("NtfyHost = %q, want %q", got, want)
	}
	if got, want := cfg.PublicHost, "tunnel.example"; got != want {
		t.Errorf("PublicHost = %q, want %q", got, want)
	}
	if got, want := cfg.DBPath, "/var/lib/netwatch/netwatch.db"; got != want {
		t.Errorf("DBPath = %q, want %q", got, want)
	}
	if got, want := cfg.ListenAddr(), netip.MustParseAddrPort("127.0.0.1:9000"); got != want {
		t.Errorf("ListenAddr() = %v, want %v", got, want)
	}
}

func TestLoadAccepts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		key   string
		value string
	}{
		{"token at minimum length", "NETWATCH_TOKEN", tok(32)},
		{"token at maximum length", "NETWATCH_TOKEN", tok(512)},
		{"token with exactly 8 distinct characters", "NETWATCH_TOKEN", strings.Repeat("abcdefgh", 4)},
		{"token with punctuation", "NETWATCH_TOKEN", "abcDEF012-._~+/=abcDEF012-._~+/="},
		{"subnet /16 in 10/8", "NETWATCH_SUBNET", "10.255.0.0/16"},
		{"subnet /16 at the top of 172.16/12", "NETWATCH_SUBNET", "172.31.0.0/16"},
		{"subnet 192.168/16", "NETWATCH_SUBNET", "192.168.0.0/16"},
		{"subnet single host", "NETWATCH_SUBNET", "192.168.1.7/32"},
		{"ntfy over http on the LAN", "NETWATCH_NTFY_URL", "http://192.168.1.5:8080/alerts"},
		{"ntfy with port", "NETWATCH_NTFY_URL", "https://ntfy.example:8443/topic"},
		{"ntfy IPv6 host", "NETWATCH_NTFY_URL", "http://[fd00::5]:8080/alerts"},
		{"ntfy at 2048 bytes", "NETWATCH_NTFY_URL", "https://ntfy.example/" + strings.Repeat("a", 2048-len("https://ntfy.example/"))},
		{"public host single label", "NETWATCH_PUBLIC_HOST", "localhost"},
		{"public host with digits and hyphens", "NETWATCH_PUBLIC_HOST", "a1-b2.tunnel-3.example"},
		{"public host at 253 bytes", "NETWATCH_PUBLIC_HOST", strings.Repeat("a.", 126) + "a"},
		{"relative db path", "NETWATCH_DB", "data/netwatch.db"},
		{"db path with spaces", "NETWATCH_DB", "/srv/net watch/netwatch.db"},
		{"db path at 4096 bytes", "NETWATCH_DB", "/" + strings.Repeat("a", 4095)},
		{"bind another loopback address", "NETWATCH_BIND", "127.0.0.2"},
		{"bind IPv6 loopback", "NETWATCH_BIND", "::1"},
		{"port 1", "NETWATCH_PORT", "1"},
		{"port 65535", "NETWATCH_PORT", "65535"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := Load(env(validEnv(tt.key, tt.value))); err != nil {
				t.Errorf("Load with %s=%q: unexpected error: %v", tt.key, tt.value, err)
			}
		})
	}
}

func TestLoadRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		key   string
		value string
	}{
		{"token missing", "NETWATCH_TOKEN", ""},
		{"token one short", "NETWATCH_TOKEN", tok(31)},
		{"token one too long", "NETWATCH_TOKEN", tok(513)},
		{"token with a space", "NETWATCH_TOKEN", tok(31) + " " + "b"},
		{"token with a newline", "NETWATCH_TOKEN", tok(32) + "\n"},
		{"token with a control character", "NETWATCH_TOKEN", tok(32) + "\x00"},
		{"token of one repeated character", "NETWATCH_TOKEN", strings.Repeat("a", 32)},
		{"token with only 7 distinct characters", "NETWATCH_TOKEN", strings.Repeat("abcdefg", 5)},
		{"token with non-ASCII", "NETWATCH_TOKEN", strings.Repeat("é", 32)},

		{"subnet not a prefix", "NETWATCH_SUBNET", "10.9.8.0"},
		{"subnet garbage", "NETWATCH_SUBNET", "home"},
		{"subnet with host bits", "NETWATCH_SUBNET", "192.168.1.5/24"},
		{"subnet public", "NETWATCH_SUBNET", "8.8.8.0/24"},
		{"subnet everything", "NETWATCH_SUBNET", "0.0.0.0/0"},
		{"subnet wider than 192.168/16", "NETWATCH_SUBNET", "192.168.0.0/15"},
		{"subnet wider than 172.16/12", "NETWATCH_SUBNET", "172.16.0.0/11"},
		{"subnet wider than 10/8", "NETWATCH_SUBNET", "10.0.0.0/7"},
		{"subnet all of 10/8", "NETWATCH_SUBNET", "10.0.0.0/8"},
		{"subnet all of 172.16/12", "NETWATCH_SUBNET", "172.16.0.0/12"},
		{"subnet one bit wider than /16", "NETWATCH_SUBNET", "10.2.0.0/15"},
		{"subnet just outside 172.16/12", "NETWATCH_SUBNET", "172.32.0.0/16"},
		{"subnet loopback", "NETWATCH_SUBNET", "127.0.0.0/8"},
		{"subnet link-local", "NETWATCH_SUBNET", "169.254.0.0/16"},
		{"subnet IPv6 private", "NETWATCH_SUBNET", "fd00::/8"},
		{"subnet IPv4-mapped IPv6", "NETWATCH_SUBNET", "::ffff:192.168.1.0/120"},
		{"subnet with zone", "NETWATCH_SUBNET", "fe80::1%eth0/64"},
		{"subnet with trailing text", "NETWATCH_SUBNET", "192.168.1.0/24; rm -rf /"},

		{"ntfy no scheme", "NETWATCH_NTFY_URL", "ntfy.example/topic"},
		{"ntfy file scheme", "NETWATCH_NTFY_URL", "file:///etc/passwd"},
		{"ntfy javascript scheme", "NETWATCH_NTFY_URL", "javascript:alert(1)"},
		{"ntfy no host", "NETWATCH_NTFY_URL", "https:///topic"},
		{"ntfy with credentials", "NETWATCH_NTFY_URL", "https://user:pass@ntfy.example/topic"},
		{"ntfy with fragment", "NETWATCH_NTFY_URL", "https://ntfy.example/topic#frag"},
		{"ntfy with control character", "NETWATCH_NTFY_URL", "https://ntfy.example/topic\r\nX-Evil: 1"},
		{"ntfy one byte too long", "NETWATCH_NTFY_URL", "https://ntfy.example/" + strings.Repeat("a", 2049-len("https://ntfy.example/"))},
		{"ntfy with query", "NETWATCH_NTFY_URL", "https://ntfy.example/topic?auth=abcd"},
		{"ntfy with empty query", "NETWATCH_NTFY_URL", "https://ntfy.example/topic?"},
		{"ntfy with space in query", "NETWATCH_NTFY_URL", "https://ntfy.example/topic?a b"},
		{"ntfy with space in path", "NETWATCH_NTFY_URL", "https://ntfy.example/to pic"},
		{"ntfy with non-ASCII", "NETWATCH_NTFY_URL", "https://ntfy.example/tópic"},
		{"ntfy with escaped host", "NETWATCH_NTFY_URL", "https://ntfy%2eexample/topic"},
		{"ntfy with underscore host", "NETWATCH_NTFY_URL", "https://ntfy_1.example/topic"},
		{"ntfy with zone in host", "NETWATCH_NTFY_URL", "http://[fe80::1%25eth0]/topic"},
		{"ntfy with port out of range", "NETWATCH_NTFY_URL", "https://ntfy.example:65536/topic"},
		{"ntfy with port zero", "NETWATCH_NTFY_URL", "https://ntfy.example:0/topic"},
		{"ntfy with empty port", "NETWATCH_NTFY_URL", "https://ntfy.example:/topic"},

		{"public host with scheme", "NETWATCH_PUBLIC_HOST", "https://tunnel.example"},
		{"public host with port", "NETWATCH_PUBLIC_HOST", "tunnel.example:443"},
		{"public host with path", "NETWATCH_PUBLIC_HOST", "tunnel.example/mcp"},
		{"public host with space", "NETWATCH_PUBLIC_HOST", "tunnel example"},
		{"public host with underscore", "NETWATCH_PUBLIC_HOST", "tunnel_1.example"},
		{"public host leading dot", "NETWATCH_PUBLIC_HOST", ".tunnel.example"},
		{"public host trailing dot", "NETWATCH_PUBLIC_HOST", "host.invalid."},
		{"public host empty label", "NETWATCH_PUBLIC_HOST", "tunnel..example"},
		{"public host label starts with hyphen", "NETWATCH_PUBLIC_HOST", "-tunnel.example"},
		{"public host label ends with hyphen", "NETWATCH_PUBLIC_HOST", "tunnel-.example"},
		{"public host label of 64 bytes", "NETWATCH_PUBLIC_HOST", strings.Repeat("a", 64) + ".example"},
		{"public host of 254 bytes", "NETWATCH_PUBLIC_HOST", strings.Repeat("a.", 126) + "ab"},
		{"public host wildcard", "NETWATCH_PUBLIC_HOST", "*.example"},
		{"public host non-ASCII", "NETWATCH_PUBLIC_HOST", "tünnel.example"},
		{"public host Kelvin sign that lower-cases to k", "NETWATCH_PUBLIC_HOST", "\u212a.example"},

		{"db path with NUL", "NETWATCH_DB", "net\x00watch.db"},
		{"db path too long", "NETWATCH_DB", strings.Repeat("a", 4097)},
		{"db path with DSN parameters", "NETWATCH_DB", "netwatch.db?_pragma=journal_mode(OFF)"},
		{"db path as file URI", "NETWATCH_DB", "file:netwatch.db"},
		{"db path in memory", "NETWATCH_DB", ":memory:"},
		{"db path with newline", "NETWATCH_DB", "net\nwatch.db"},
		{"db path only spaces", "NETWATCH_DB", "   "},
		{"db path with fragment marker", "NETWATCH_DB", "netwatch#1.db"},
		{"db path with percent escape", "NETWATCH_DB", "netwatch%00.db"},

		{"bind hostname", "NETWATCH_BIND", "localhost"},
		{"bind garbage", "NETWATCH_BIND", "1.2.3"},
		{"bind with port", "NETWATCH_BIND", "127.0.0.1:80"},
		{"bind with zone", "NETWATCH_BIND", "fe80::1%eth0"},
		{"bind all IPv4 interfaces", "NETWATCH_BIND", "0.0.0.0"},
		{"bind all IPv6 interfaces", "NETWATCH_BIND", "::"},
		{"bind a LAN address", "NETWATCH_BIND", "192.168.1.10"},
		{"bind a public address", "NETWATCH_BIND", "203.0.113.9"},
		{"bind IPv4-mapped loopback", "NETWATCH_BIND", "::ffff:127.0.0.1"},

		{"port zero", "NETWATCH_PORT", "0"},
		{"port 65536", "NETWATCH_PORT", "65536"},
		{"port negative", "NETWATCH_PORT", "-1"},
		{"port with plus sign", "NETWATCH_PORT", "+80"},
		{"port with space", "NETWATCH_PORT", " 80"},
		{"port not a number", "NETWATCH_PORT", "http"},
		{"port hex", "NETWATCH_PORT", "0x50"},
		{"port float", "NETWATCH_PORT", "80.0"},
		{"port huge", "NETWATCH_PORT", strings.Repeat("9", 40)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := Load(env(validEnv(tt.key, tt.value)))
			if err == nil {
				t.Fatalf("Load with %s=%q: want an error, got config %v", tt.key, tt.value, cfg)
			}
			if !strings.Contains(err.Error(), tt.key) {
				t.Errorf("Load with %s=%q: error %q does not name the variable", tt.key, tt.value, err)
			}
			// Very short values can appear in a fixed message by coincidence.
			if len(tt.value) >= 4 && strings.Contains(err.Error(), tt.value) {
				t.Errorf("Load with %s=%q: error %q echoes the rejected value", tt.key, tt.value, err)
			}
			if cfg != (Config{}) {
				t.Errorf("Load with %s=%q: want the zero Config on error, got %v", tt.key, tt.value, cfg)
			}
		})
	}
}

func TestLoadReportsEveryProblem(t *testing.T) {
	t.Parallel()
	_, err := Load(env(map[string]string{
		"NETWATCH_TOKEN":  "short",
		"NETWATCH_SUBNET": "8.8.8.0/24",
		"NETWATCH_PORT":   "0",
	}))
	if err == nil {
		t.Fatal("Load with three invalid variables: want an error, got nil")
	}
	for _, key := range []string{"NETWATCH_TOKEN", "NETWATCH_SUBNET", "NETWATCH_PORT"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q does not mention %s", err, key)
		}
	}
}

func TestPublicHostIsLowerCased(t *testing.T) {
	t.Parallel()
	cfg, err := Load(env(validEnv("NETWATCH_PUBLIC_HOST", "Tunnel.Example")))
	if err != nil {
		t.Fatalf("Load with a mixed-case host: unexpected error: %v", err)
	}
	if got, want := cfg.PublicHost, "tunnel.example"; got != want {
		t.Errorf("PublicHost = %q, want %q", got, want)
	}
}

// The token must not leak through any formatting verb, structured log, or
// error, and neither may the ntfy topic, which is a capability in itself.
func TestSecretsNeverLeak(t *testing.T) {
	t.Parallel()
	const topic = "private-topic"
	cfg, err := Load(env(validEnv("", "")))
	if err != nil {
		t.Fatalf("Load: unexpected error: %v", err)
	}

	var logged bytes.Buffer
	for _, h := range []slog.Handler{
		slog.NewJSONHandler(&logged, nil),
		slog.NewTextHandler(&logged, nil),
	} {
		log := slog.New(h)
		log.Info("config", "cfg", cfg)
		log.Info("token", "token", cfg.Token)
		log.Info("pointer", "cfg", &cfg)
	}

	// Holders with unexported fields: fmt reaches those by reflection and does
	// not call Format or String on them.
	type holder struct {
		cfg   Config
		token Secret
		ptr   *Config
	}
	held := holder{cfg: cfg, token: cfg.Token, ptr: &cfg}
	for _, h := range []slog.Handler{
		slog.NewJSONHandler(&logged, nil),
		slog.NewTextHandler(&logged, nil),
	} {
		slog.New(h).Info("holder", "held", held, "ptr", &held)
	}
	asJSON, err := json.Marshal(struct {
		Cfg     Config
		Token   Secret
		Secrets []Secret
		ByName  map[string]Secret
	}{cfg, cfg.Token, []Secret{cfg.Token}, map[string]Secret{"t": cfg.Token}})
	if err != nil {
		t.Fatalf("json.Marshal: unexpected error: %v", err)
	}

	outputs := map[string]string{
		"slog":          logged.String(),
		"holder %v":     fmt.Sprintf("%v", held),
		"holder %+v":    fmt.Sprintf("%+v", held),
		"holder %#v":    fmt.Sprintf("%#v", held),
		"holder ptr":    fmt.Sprintf("%+v", &held),
		"slice %v":      fmt.Sprintf("%v", []Secret{cfg.Token, cfg.NtfyURL}),
		"slice %#v":     fmt.Sprintf("%#v", []Secret{cfg.Token, cfg.NtfyURL}),
		"map %+v":       fmt.Sprintf("%+v", map[string]Secret{"t": cfg.Token}),
		"json":          string(asJSON),
		"%v":            fmt.Sprintf("%v", cfg),
		"%+v":           fmt.Sprintf("%+v", cfg),
		"%#v":           fmt.Sprintf("%#v", cfg),
		"%s":            fmt.Sprintf("%s", cfg),
		"%v pointer":    fmt.Sprintf("%v", &cfg),
		"%+v pointer":   fmt.Sprintf("%+v", &cfg),
		"token %v":      fmt.Sprintf("%v", cfg.Token),
		"token %+v":     fmt.Sprintf("%+v", cfg.Token),
		"token %#v":     fmt.Sprintf("%#v", cfg.Token),
		"token %s":      fmt.Sprintf("%s", cfg.Token),
		"token %q":      fmt.Sprintf("%q", cfg.Token),
		"token %x":      fmt.Sprintf("%x", cfg.Token),
		"token %d":      fmt.Sprintf("%d", cfg.Token),
		"%d":            fmt.Sprintf("%d", cfg),
		"ntfy %v":       fmt.Sprintf("%v", cfg.NtfyURL),
		"ntfy %#v":      fmt.Sprintf("%#v", cfg.NtfyURL),
		"token pointer": fmt.Sprintf("%v", &cfg.Token),
		"String()":      cfg.String(),
	}
	hexToken := fmt.Sprintf("%x", testToken)
	for name, out := range outputs {
		if strings.Contains(out, testToken) || strings.Contains(out, hexToken) {
			t.Errorf("%s output leaks the token: %s", name, out)
		}
		if strings.Contains(out, topic) {
			t.Errorf("%s output leaks the ntfy topic: %s", name, out)
		}
	}
	if !strings.Contains(logged.String(), "REDACTED") {
		t.Errorf("slog output has no redaction marker: %s", logged.String())
	}
	if !strings.Contains(logged.String(), "ntfy.example") {
		t.Errorf("slog output should keep the ntfy host for diagnosis: %s", logged.String())
	}
}

func TestInvalidTokenNeverAppearsInError(t *testing.T) {
	t.Parallel()
	// A plausible mistake: a real secret that is slightly malformed.
	bad := strings.Repeat("s3cret", 6) + " "
	vars := validEnv("NETWATCH_TOKEN", bad)
	vars["NETWATCH_PORT"] = "0"
	_, err := Load(env(vars))
	if err == nil {
		t.Fatal("Load with a malformed token: want an error, got nil")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error leaks the rejected token: %q", err)
	}
}

func TestZeroSecretIsSafe(t *testing.T) {
	t.Parallel()
	var s Secret
	if got := s.Reveal(); got != "" {
		t.Errorf("zero Secret Reveal() = %q, want empty", got)
	}
	if s.IsSet() {
		t.Error("zero Secret IsSet() = true, want false")
	}
	if newSecret("").IsSet() {
		t.Error("newSecret(\"\").IsSet() = true, want an empty value to be unset")
	}
	if got, want := s.String(), "REDACTED"; got != want {
		t.Errorf("zero Secret String() = %q, want %q", got, want)
	}
}

func TestSecretEqual(t *testing.T) {
	t.Parallel()
	cfg, err := Load(env(validEnv("", "")))
	if err != nil {
		t.Fatalf("Load: unexpected error: %v", err)
	}
	tests := []struct {
		name      string
		candidate string
		want      bool
	}{
		{"exact match", testToken, true},
		{"empty", "", false},
		{"prefix", testToken[:31], false},
		{"with suffix", testToken + "0", false},
		{"last character differs", testToken[:31] + "X", false},
		{"first character differs", "X" + testToken[1:], false},
		{"different case", strings.ToUpper(testToken), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := cfg.Token.Equal(tt.candidate); got != tt.want {
				t.Errorf("Token.Equal(%s) = %t, want %t", tt.name, got, tt.want)
			}
		})
	}
}

// An unset secret must match nothing, so a Config whose Load error was
// ignored cannot authenticate an empty bearer token.
func TestUnsetSecretEqualsNothing(t *testing.T) {
	t.Parallel()
	var s Secret
	for _, candidate := range []string{"", " ", testToken} {
		if s.Equal(candidate) {
			t.Errorf("zero Secret Equal(%q) = true, want false", candidate)
		}
	}
}

func TestLoadNilGetenv(t *testing.T) {
	t.Parallel()
	cfg, err := Load(nil)
	if err == nil {
		t.Fatalf("Load(nil): want an error, got config %v", cfg)
	}
}
