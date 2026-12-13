# Contributing

Thanks for helping. Bug reports, fixes and new features are all welcome.

## Getting set up

You need Go 1.27+ on macOS, Linux or Windows. No C compiler is needed.

```bash
git clone https://github.com/SanjaySunil/whatsapp-mcp && cd whatsapp-mcp
go build -o ~/.local/bin/wa-mcp ./cmd/wa-mcp
wa-mcp restart   # restart the background service on the new build
```

To try a build without touching your real session, point it at another folder and port:

```bash
mkdir -p /tmp/wa-dev && echo '{"listen":"127.0.0.1:47999"}' > /tmp/wa-dev/config.json
WA_MCP_DIR=/tmp/wa-dev go run ./cmd/wa-mcp daemon
```

## Before you open a pull request

```bash
gofmt -l .          # should print nothing
go vet ./...
GOOS=windows go vet ./... && GOOS=linux go vet ./...   # platform-specific files
go run honnef.co/go/tools/cmd/staticcheck@latest ./...
```

CI runs the same checks, and starts the daemon on real macOS, Linux and Windows machines.

## Ground rules for features

- **Safety first.** Anything that reaches another person must go through a draft that the user approves, count toward the sending limits, and stay off in `read_only` mode.
- **No bulk messaging.** Features for mass sending, scraping other people's data or getting around WhatsApp's limits won't be merged.
- **Keep it local.** The service must only listen on loopback and keep data on the user's machine.

Good places to start: poll results, group admin tools, and tests.
