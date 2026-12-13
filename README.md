<div align="center">

# WhatsApp MCP Server

**A safe-by-default WhatsApp MCP server for Claude and other AI assistants. One command: `wa-mcp`.**

Read, search and summarise your own WhatsApp chats from Claude Desktop, Claude Code, Cursor or any MCP client.
Voice notes are transcribed on your Mac. Read-only out of the box. Nothing is ever sent without your approval.

[![CI](https://github.com/SanjaySunil/whatsapp-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/SanjaySunil/whatsapp-mcp/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/SanjaySunil/whatsapp-mcp)](https://github.com/SanjaySunil/whatsapp-mcp/releases/latest)
[![Go Report Card](https://goreportcard.com/badge/github.com/SanjaySunil/whatsapp-mcp)](https://goreportcard.com/report/github.com/SanjaySunil/whatsapp-mcp)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
![macOS](https://img.shields.io/badge/platform-macOS-lightgrey)

<img src="docs/social-preview.png" alt="whatsapp-mcp: ask Claude what you missed in a WhatsApp group" width="720">

</div>

> **Unofficial.** This project is not affiliated with, endorsed by, or supported by WhatsApp or Meta. It connects as a linked device using a reverse-engineered protocol, which WhatsApp's terms don't allow. Using it can get your number temporarily or permanently banned. Read-only mode and the sending limits below lower that risk; they can't remove it. Use it on your own account, at your own risk.

## What you can ask

Once it's connected, talk to Claude about your WhatsApp like you'd ask an assistant:

- "What did I miss in the family group this week?"
- "Find the address Priya sent me last month."
- "Summarise the voice notes from Ahmed today."
- "Which chats have I left unanswered for more than two days?"
- "Draft a reply to the landlord saying Thursday works." (Claude writes it; you send it, or approve it if sending is on.)

## Why wa-mcp

- **Read-only by default.** Out of the box the server has no tool that can message anyone. Turn sending on only if you want it.
- **Approve before anything sends.** With sending on, every message, reaction, edit and delete is a draft first. Claude shows you the exact preview and sends only after you say yes.
- **Limits that guard against bans.** Pacing with a typing indicator, hourly and daily caps, a tight cap on messaging new people, a block on sending identical texts to many chats, and an automatic stop if WhatsApp issues a temporary ban.
- **Private voice note transcription.** Voice notes are turned into text on your Mac with whisper.cpp. The audio is never uploaded.
- **Your whole history, searchable.** It pulls your chat history from your phone into a local SQLite archive and keeps it in sync, including edits, deletes and reactions. Older messages can be fetched on demand.
- **One binary, one connection.** A single Go program with no Python, Node or Docker. A small background service holds the only WhatsApp connection, so every Claude window shares it without fighting over the session.
- **Local only.** The service listens on `127.0.0.1` with a random token, and blocks DNS-rebinding attempts from web pages.

## Quick start

**1. Install** (macOS, Apple Silicon or Intel):

```bash
mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/wa-mcp https://github.com/SanjaySunil/whatsapp-mcp/releases/latest/download/wa-mcp-macos && chmod +x ~/.local/bin/wa-mcp
```

Or build from source (needs Go 1.27+ and `xcode-select --install`):

```bash
GOBIN=~/.local/bin go install github.com/SanjaySunil/whatsapp-mcp@latest
```

**2. Link your WhatsApp** and start the background service:

```bash
~/.local/bin/wa-mcp pair        # scan the QR code: WhatsApp → Settings → Linked devices
~/.local/bin/wa-mcp install     # keep it connected in the background
```

**3. Add it to your AI app.**

Claude Code:

```bash
claude mcp add -s user whatsapp -- ~/.local/bin/wa-mcp stdio
```

Claude Desktop (`~/Library/Application Support/Claude/claude_desktop_config.json`), Cursor (`~/.cursor/mcp.json`) and most other MCP clients take the same shape:

```json
{ "mcpServers": { "whatsapp": { "command": "/Users/YOU/.local/bin/wa-mcp", "args": ["stdio"] } } }
```

Restart the app, then ask: "What's new on WhatsApp?"

### Voice note transcription (optional)

Install the tools and a model:

```bash
brew install ffmpeg whisper-cpp
curl -L -o ~/Library/Application\ Support/wa-mcp/whisper-model.bin \
  https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.bin
```

`ggml-base.bin` (~150 MB) is a good default. For better accuracy use `ggml-small.bin`, or point `whisper_model` in `config.json` at any ggml model file. Without a model, everything else still works and `get_media` just skips the transcript.

## Read-only mode (the default)

Out of the box, wa-mcp only reads. `read_only` is `true` in `config.json`, and the server doesn't offer any tool that reaches another person: no drafts, sending, reactions, edits, deletes or read receipts (blue ticks). Claude can still read, search, open media and transcribe voice notes, and can write replies for you to send from your phone.

Reading is the lowest-risk way to use an unofficial client, since WhatsApp's spam detection mostly looks at what you send. It isn't risk-free (see the warning at the top).

To turn sending on, set `"read_only": false` in `~/Library/Application Support/wa-mcp/config.json`, then restart the service and your AI app:

```bash
launchctl kickstart -k gui/$(id -u)/com.wa-mcp.daemon
```

## Tools

| Tool | What it does |
|---|---|
| `whatsapp_status` | Connection state, linked number, archive size, sending allowance left |
| `list_chats` | Recent chats with unread counts and last-message previews |
| `get_messages` | Messages in a chat, paging back in time |
| `search_messages` | Search all chats, including file names and voice note transcripts |
| `search_contacts` | Find people and groups by name or number |
| `get_group_info` | Group members, admins and description |
| `get_media` | Open an attachment: images come back to Claude, voice notes are transcribed, files are saved |
| `fetch_older_messages` | Ask your phone for history older than what's stored |
| `draft_message`, `draft_reaction`, `draft_edit`, `draft_delete` | Prepare an outgoing action and return a preview *(sending on only)* |
| `send_draft`, `discard_draft` | Send an approved draft, or throw it away *(sending on only)* |
| `mark_read` | Send read receipts (blue ticks) for a chat, only when asked *(sending on only)* |

### About approval

Nothing is sent by a `draft_*` tool, and the server tells Claude to show you each draft and wait for your yes before calling `send_draft`. The server itself can't tell whether you actually approved: that step relies on the client following those instructions. If your MCP client is set to run tools without asking (an "always allow" or auto-approve setting for `send_draft`), messages can go out without you seeing them. Keep `send_draft` on manual approval.

Attachments are read from the path in the draft when it's sent, so the preview shows that path. Check it before approving.

## Settings (`config.json`)

| Setting | Default |
|---|---|
| `read_only` | `true`: no sending tools at all |
| `min_seconds_between_sends` | 8, plus random jitter and a typing indicator |
| `max_sends_per_hour` / `max_sends_per_day` | 30 / 120 |
| `max_new_chats_per_day` | 5 (people you've never chatted with) |
| `max_same_text_recipients_per_hour` | 3 |
| `draft_ttl_minutes` | 30 |
| `whisper_model` | path to a ggml whisper model |

Other protections:
- Sending stops automatically if WhatsApp reports a temporary ban, and stays off until the ban ends.
- Your presence stays "unavailable", so your phone keeps getting notifications.
- Only one process can hold the session at a time.

## How it's put together

- `wa-mcp daemon` is a background service (launchd, `com.wa-mcp.daemon`) that holds the only WhatsApp connection and keeps every message in a local SQLite archive. It serves MCP on `127.0.0.1:47823`, protected by a token.
- `wa-mcp stdio` is what your AI app launches. It relays tool calls to the daemon, so every window shares one connection.

Data lives in `~/Library/Application Support/wa-mcp/`:
- `session.db`: WhatsApp keys
- `messages.db`: the message archive
- `media/`: downloaded attachments
- `config.json`: limits and settings
- `token`: auth token between the launcher and the daemon

The log is at `~/Library/Logs/wa-mcp.log`.

## Commands

```
wa-mcp pair [--phone +15551234567]   link WhatsApp (QR code, or pairing code)
wa-mcp install | uninstall           start/stop the background service
wa-mcp status                        connection state and sending allowance
wa-mcp logout                        unlink this device
```

## FAQ

**Is this the official WhatsApp API?** No. The official WhatsApp Business Platform is for businesses messaging customers and can't read your personal chats. wa-mcp links to your personal account the same way WhatsApp Desktop does.

**Will I get banned?** It's possible; see the warning at the top. Bans mostly follow spam-like sending: many messages, messaging strangers, identical texts. Read-only mode avoids sending entirely. If your number matters a lot, link a spare number instead.

**Does my data leave my Mac?** Your archive, media and voice transcription stay on your Mac. The messages Claude reads in a conversation are sent to your AI provider as part of that conversation, like anything else you show it.

**Does it work on Linux or Windows?** Not yet. The WhatsApp side is cross-platform; the background service setup is macOS-specific. Contributions welcome.

**Does it work with clients other than Claude?** Yes, any MCP client that can launch a stdio server.

## Contributing

Issues and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md). To report a security problem privately, see [SECURITY.md](SECURITY.md).

If wa-mcp is useful to you, a ⭐ helps other people find it.

## License

MIT, see [LICENSE](LICENSE). Built on [whatsmeow](https://github.com/tulir/whatsmeow) (MPL-2.0). WhatsApp is a trademark of Meta Platforms, Inc.
