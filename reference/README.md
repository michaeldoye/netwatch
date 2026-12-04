# Reference implementations (read-only)

- `netwatch_mcp.py`: the Python prototype. This is the behavioural spec for the port.
- `go-prototype/`: an earlier single-file Go port of the same server, with its end-to-end tests. Useful for MCP SDK usage and Go idiom. It predates the project rules and does not meet them.

The Go prototype's files all carry a `.txt` suffix (`main.go.txt`, `go.mod.txt`, and so on) so that neither the quality gate nor dependency scanners treat them as project code. To run the prototype's tests, copy the directory somewhere outside the repository, strip the `.txt` suffixes, and run `go test ./...` there.

Nothing here is built, shipped or edited.
