# Contributing

Thanks for helping. Bug reports, fixes and new features are all welcome.

## Getting set up

You need macOS, Go 1.27+ and the Xcode command line tools (`xcode-select --install`).

```bash
git clone https://github.com/SanjaySunil/whatsapp-mcp && cd whatsapp-mcp
go build -o ~/.local/bin/wa-mcp .
launchctl kickstart -k gui/$(id -u)/com.wa-mcp.daemon   # restart the service on the new build
```

To try a build without touching your real session, point it at another folder and port:

```bash
mkdir -p /tmp/wa-dev && echo '{"listen":"127.0.0.1:47999"}' > /tmp/wa-dev/config.json
WA_MCP_DIR=/tmp/wa-dev go run . daemon
```

## Before you open a pull request

```bash
gofmt -l .          # should print nothing
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@latest ./...
```

CI runs the same checks.

## Ground rules for features

- **Safety first.** Anything that reaches another person must go through a draft that the user approves, count toward the sending limits, and stay off in `read_only` mode.
- **No bulk messaging.** Features for mass sending, scraping other people's data or getting around WhatsApp's limits won't be merged.
- **Keep it local.** The service must only listen on loopback and keep data on the user's machine.

Good places to start: Linux support (systemd instead of launchd), poll results, and tests.
