---
paths:
  - "cmd/**"
  - "internal/**"
  - "deploy/**"
---

# Security rules

## Threat model in brief

Assets: the home network's inventory and DNS history, the ability to scan hosts on it, the owner's attention (alerts), and the bearer token.

Adversaries, in order of likelihood:

1. **A hostile device on the LAN.** It controls its own hostname, vendor string, DNS queries and open ports. Those strings reach an AI agent, so the realistic attack is prompt injection through data, followed by attempts to steer `rescan_host`, `label_device` or `send_alert`.
2. **Anyone who can reach the MCP endpoint.** The tunnel is outbound-only, but treat the endpoint as exposed.
3. **A compromised or confused agent.** Assume the caller holds a valid token and sends the worst arguments it can.
4. **A compromised dependency or build tool.**

## Trust boundaries

- **MCP request in:** authenticate, check Host, cap body size, validate every argument against a strict type before any other work.
- **Collector data in:** arp-scan, nmap and DNS logs are attacker-influenced. Parse strictly, cap lengths, reject on doubt, store as opaque text.
- **Data out to the agent:** bounded in rows and bytes. Untrusted strings are returned as data fields, never merged into prose or instructions.
- **Process out:** `os/exec` with a fixed binary path and fixed flags. The only variable is one validated IP address, passed as its own argument after validation with `net/netip`.
- **Network out:** only to the configured alert URL.

## Input validation

- MAC: exactly six hex pairs, normalised to lower case with colons.
- IP: parse with `net/netip`, require IPv4 private and membership of the configured prefix. Never accept a hostname, a range, or a string that begins with `-`.
- Enumerations (status, severity, event type): closed sets, rejected when unknown.
- Numbers (hours, top N): clamped to a documented range.
- Free text (labels, alert titles and bodies): length-capped, control characters stripped, valid UTF-8 required.
- Validate at the boundary and convert to a validated type (`MAC`, `PrivateAddr`), so unvalidated strings cannot reach the store or a runner.

## Authentication and transport

- Bearer token from the environment, at least 32 characters, compared with `crypto/subtle.ConstantTimeCompare` on fixed-length digests.
- Reject before reading the body. Return 401 with no detail.
- Host allowlist enforced on every request (DNS-rebinding defence).
- `http.Server` has explicit `ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, `IdleTimeout` and `MaxHeaderBytes`.

## Actions

- Audit row first, then act. The audit table is append-only.
- Rate limits are stored in SQLite so a restart does not reset them.
- `send_alert` is rate-limited and its text is capped: a hostile device must not be able to flood the owner through the agent.
- There is no tool that blocks, deletes, executes, or fetches a URL. Adding one needs the user's explicit decision and a threat-model update.

## Secrets and logs

- Secrets only from the environment (systemd `EnvironmentFile` with mode 0600). `.env.example` documents names, never values.
- A config type that holds a secret implements `LogValue` to redact itself.
- Errors returned to the agent are fixed, deliberate messages. Internal errors are logged, not returned.

## Supply chain

- Minimal dependencies, each justified in `docs/decisions/`.
- `go mod verify` and `govulncheck` in the gate. The checksum database is never disabled.
- Builds use `-trimpath` and are reproducible. No `go generate` step downloads code.

## Deployment

- Dedicated unprivileged user. The collector gets `CAP_NET_RAW` on the binary, never root.
- systemd hardening: `NoNewPrivileges`, `ProtectSystem=strict`, `ProtectHome`, `PrivateTmp`, `ReadWritePaths` limited to the data directory, `Restart=on-failure` with a backoff.
- Database file mode 0600, data directory 0700.
