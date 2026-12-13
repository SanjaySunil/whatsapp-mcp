# Contributing

You just need Go 1.27+. Build and swap it in for your installed copy:

```bash
go build -o ~/.local/bin/whatsapp-mcp . && whatsapp-mcp restart
```

To mess around without touching your real session, give it its own folder and port:

```bash
mkdir -p /tmp/wa-dev && echo '{"listen":"127.0.0.1:47999"}' > /tmp/wa-dev/config.json
WHATSAPP_MCP_DIR=/tmp/wa-dev go run . daemon
```

Before opening a PR, run `gofmt`, `go vet ./...` (also with `GOOS=windows` and `GOOS=linux`, since some files are platform specific) and staticcheck. CI does the same and boots the daemon on macOS, Linux and Windows.

A few things I won't merge: anything that sends without going through a draft, skips the rate limits or works in read-only mode; bulk messaging or scraping; anything that listens on more than localhost.

If you're looking for something to do: poll results, group admin tools, and tests are all missing.
