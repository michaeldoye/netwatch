# 0002: Configuration rules

Date: 2026-12-05. Status: accepted.

## Context

`internal/config` ports the prototype's environment handling. The variable names are unchanged. The prototype validated only the token length and the subnet syntax; a server that runs unattended and hands data to an agent needs more than that, so the Go version is stricter. Each place it differs is listed here so nobody "fixes" it back to parity.

## Decisions

| Variable | Rule | Why it is stricter than the prototype |
| --- | --- | --- |
| `NETWATCH_TOKEN` | 32 to 512 printable ASCII characters, no spaces, at least 8 distinct characters | Safe inside an HTTP header. The distinct-character floor rejects placeholders such as 32 repeated letters. |
| `NETWATCH_SUBNET` | IPv4, no host bits, `/16` or smaller, wholly inside 10.0.0.0/8, 172.16.0.0/12 or 192.168.0.0/16 | This value decides what `rescan_host` may scan. The first address being private is not enough (192.168.0.0/15 ends in public space). The `/16` floor caps the scan surface at 65,536 addresses. |
| `NETWATCH_NTFY_URL` | `http` or `https`, printable ASCII, host is a plain DNS name or IP, no credentials, query or fragment, port (if given) 1 to 65535, at most 2048 bytes | It becomes an outbound request line. The topic in the path is a capability, so the URL is held as a secret and only its host is logged. |
| `NETWATCH_PUBLIC_HOST` | A bare DNS name, ASCII, lower-cased, at most 253 bytes | It is added to the Host allowlist, so it must compare exactly. |
| `NETWATCH_DB` | A plain file path: no control characters, none of `?`, `#` or `%`, no `file:` prefix, no `:memory:` | The store builds the SQLite DSN itself. A DSN-shaped value could switch off WAL or use a database that forgets the audit log and rate limits on restart. |
| `NETWATCH_BIND` | A loopback IP address only (127.0.0.0/8 or `::1`) | See below. |
| `NETWATCH_PORT` | Decimal digits, 1 to 65535 | No signs, spaces or other bases. |

An empty variable is treated as unset. `Load` reports every invalid variable at once. Error messages name the variable and are fixed strings: they never include the rejected value, because a secret pasted into the wrong variable must not reach a log.

### Loopback-only bind

The prototype accepted any bind host. The Go version refuses anything but loopback. The MCP tunnel connects locally, so no current deployment needs a wider bind, and `0.0.0.0` would expose the endpoint to every device on the LAN, which is the most likely adversary in the threat model. Supporting a non-loopback bind later (a container, a tunnel on another host) is a security decision that needs the owner's explicit approval and its own opt-in, not just a different value in this variable.

### Secrets

`config.Secret` wraps the token and the ntfy URL.

- Every `fmt` verb, `slog`, and the text and JSON encoders print `REDACTED`.
- The value sits behind a pointer. When a `Secret` is in an unexported field of another struct, `fmt` cannot call its methods and prints fields by reflection; a nested pointer is printed as an address and never followed.
- `Secret.Equal` compares SHA-256 digests with `crypto/subtle`, so the bearer check is constant-time and independent of length. An unset secret equals nothing, so a zero `Config` cannot authenticate an empty token.
- `Reveal` is the only way to read the value. Call it at the point of use and nowhere else.

## Consequences

- A flat home network on all of 10.0.0.0/8 or 172.16.0.0/12 must configure the `/16` (or smaller) it actually uses.
- An ntfy server that needs a token must take it some other way than the URL query. If that is ever needed, add a separate secret variable sent as a header.
- Plain `http` is allowed for the ntfy URL so that a self-hosted server on the LAN works. Over the internet, use `https`: with `http` the topic crosses the network in clear text.

## DNS source (for slice 11)

AdGuard Home, chosen by the owner on 2026-12-05. It is free, open source and self-hosted, and nothing is running yet. Its query-log format must be confirmed with the `researcher` agent before the import is written.
