<div align="center">

# WhatsApp MCP Server

**A safe-by-default WhatsApp MCP server for Claude and other AI assistants.**

Read, search and summarise your own WhatsApp chats from Claude Desktop, Claude Code, Cursor or any MCP client.
Runs on macOS, Linux and Windows. Voice notes are transcribed locally. Read-only out of the box. Nothing is ever sent without your approval.

[![CI](https://github.com/SanjaySunil/whatsapp-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/SanjaySunil/whatsapp-mcp/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/SanjaySunil/whatsapp-mcp)](https://github.com/SanjaySunil/whatsapp-mcp/releases/latest)
[![Go Report Card](https://goreportcard.com/badge/github.com/SanjaySunil/whatsapp-mcp)](https://goreportcard.com/report/github.com/SanjaySunil/whatsapp-mcp)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
![Platforms](https://img.shields.io/badge/platform-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey)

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

## Why whatsapp-mcp

- **Read-only by default.** Out of the box the server has no tool that can message anyone. Turn sending on only if you want it.
- **Approve before anything sends.** With sending on, every message, reaction, edit and delete is a draft first. Claude shows you the exact preview and sends only after you say yes.
- **Limits that guard against bans.** Pacing with a typing indicator, hourly and daily caps, a tight cap on messaging new people, a block on sending identical texts to many chats, and an automatic stop if WhatsApp issues a temporary ban.
- **Private voice note transcription.** Voice notes are turned into text on your own computer with whisper.cpp. The audio is never uploaded.
- **Your whole history, searchable.** It pulls your chat history from your phone into a local SQLite archive and keeps it in sync, including edits, deletes and reactions. Older messages can be fetched on demand.
- **One binary, one connection.** A single Go program for macOS, Linux and Windows, with no Python, Node, Docker or C compiler needed. A small background service holds the only WhatsApp connection, so every Claude window shares it without fighting over the session.
- **Local only.** The service listens on `127.0.0.1` with a random token, and blocks DNS-rebinding attempts from web pages.

## Quick start

### 1. Install

**macOS** (Apple Silicon or Intel):

```bash
mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/whatsapp-mcp https://github.com/SanjaySunil/whatsapp-mcp/releases/latest/download/whatsapp-mcp-macos && chmod +x ~/.local/bin/whatsapp-mcp
```

**Linux** (use `whatsapp-mcp-linux-arm64` on ARM, such as a Raspberry Pi):

```bash
mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/whatsapp-mcp https://github.com/SanjaySunil/whatsapp-mcp/releases/latest/download/whatsapp-mcp-linux-amd64 && chmod +x ~/.local/bin/whatsapp-mcp
```

**Windows** (PowerShell; use `whatsapp-mcp-windows-arm64.exe` on ARM):

```powershell
$d = "$env:LOCALAPPDATA\Programs\whatsapp-mcp"; New-Item -ItemType Directory -Force $d | Out-Null
Invoke-WebRequest https://github.com/SanjaySunil/whatsapp-mcp/releases/latest/download/whatsapp-mcp-windows-amd64.exe -OutFile "$d\whatsapp-mcp.exe"
```

**From source**, on any platform with Go 1.27+:

```bash
go install github.com/SanjaySunil/whatsapp-mcp@latest   # installs to ~/go/bin
```

### 2. Link your WhatsApp and start the background service

```bash
whatsapp-mcp pair        # scan the QR code: WhatsApp → Settings → Linked devices
whatsapp-mcp install     # keep it connected in the background, starting at login
```

Use the full path if the folder isn't on your PATH: `~/.local/bin/whatsapp-mcp` on macOS and Linux, or `& "$env:LOCALAPPDATA\Programs\whatsapp-mcp\whatsapp-mcp.exe"` in PowerShell.

| | Background service | Data folder | Log |
|---|---|---|---|
| macOS | launchd user agent | `~/Library/Application Support/whatsapp-mcp` | `~/Library/Logs/whatsapp-mcp.log` |
| Linux | systemd user service | `~/.config/whatsapp-mcp` | `whatsapp-mcp.log` in the data folder |
| Windows | runs at login, hidden (no admin needed) | `%AppData%\whatsapp-mcp` | `whatsapp-mcp.log` in the data folder |

On a Linux server you don't stay logged in to, run `loginctl enable-linger $USER` so the service keeps running. Without systemd, run `whatsapp-mcp daemon` under your own process manager.

### 3. Add it to your AI app

Claude Code (any platform):

```bash
claude mcp add -s user whatsapp -- ~/.local/bin/whatsapp-mcp stdio
```

Claude Desktop, Cursor and most other MCP clients take the same JSON, with the full path to `whatsapp-mcp`:

```json
{ "mcpServers": { "whatsapp": { "command": "/Users/YOU/.local/bin/whatsapp-mcp", "args": ["stdio"] } } }
```

- Claude Desktop config: `~/Library/Application Support/Claude/claude_desktop_config.json` (macOS) or `%AppData%\Claude\claude_desktop_config.json` (Windows)
- Cursor config: `~/.cursor/mcp.json`
- On Windows, the command is `C:\\Users\\YOU\\AppData\\Local\\Programs\\whatsapp-mcp\\whatsapp-mcp.exe` (double backslashes in JSON)

Restart the app, then ask: "What's new on WhatsApp?"

### Voice note transcription (optional)

Install [ffmpeg](https://ffmpeg.org) and [whisper.cpp](https://github.com/ggml-org/whisper.cpp) so `ffmpeg` and `whisper-cli` are on your PATH:

- macOS: `brew install ffmpeg whisper-cpp`
- Linux: ffmpeg from your package manager; whisper.cpp from your package manager, Homebrew, or built from source
- Windows: `winget install ffmpeg`, plus a [whisper.cpp release](https://github.com/ggml-org/whisper.cpp/releases)

Then download a model to `whisper-model.bin` in the data folder, for example on macOS:

```bash
curl -L -o ~/Library/Application\ Support/whatsapp-mcp/whisper-model.bin \
  https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.bin
```

`ggml-base.bin` (~150 MB) is a good default. For better accuracy use `ggml-small.bin`, or point `whisper_model` in `config.json` at any ggml model file. Without a model, everything else still works and `get_media` just skips the transcript.

## Read-only mode (the default)

Out of the box, whatsapp-mcp only reads. `read_only` is `true` in `config.json`, and the server doesn't offer any tool that reaches another person: no drafts, sending, reactions, edits, deletes or read receipts (blue ticks). Claude can still read, search, open media and transcribe voice notes, and can write replies for you to send from your phone.

Reading is the lowest-risk way to use an unofficial client, since WhatsApp's spam detection mostly looks at what you send. It isn't risk-free (see the warning at the top).

To turn sending on, set `"read_only": false` in `config.json` in the data folder, then restart the service and your AI app:

```bash
whatsapp-mcp restart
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

- `whatsapp-mcp daemon` is the background service. It holds the only WhatsApp connection and keeps every message in a local SQLite archive. It serves MCP on `127.0.0.1:47823`, protected by a token.
- `whatsapp-mcp stdio` is what your AI app launches. It relays tool calls to the daemon, so every window shares one connection.

The data folder (see the table above) holds:
- `session.db`: WhatsApp keys
- `messages.db`: the message archive
- `media/`: downloaded attachments
- `config.json`: limits and settings
- `token`: auth token between the launcher and the daemon

## Commands

```
whatsapp-mcp pair [--phone +15551234567]   link WhatsApp (QR code, or pairing code)
whatsapp-mcp install | uninstall           start/stop the background service at login
whatsapp-mcp restart                       restart it (after updating or editing config.json)
whatsapp-mcp status                        connection state and sending allowance
whatsapp-mcp logout                        unlink this device
```

To update, download the new binary over the old one (or rerun `go install`), then run `whatsapp-mcp restart`.

**Upgrading from v1.0.0**, when the command was called `wa-mcp`: install `whatsapp-mcp` as above, run `whatsapp-mcp install`, and point your AI app's config at the new path. It removes the old background service and moves your data folder, and your WhatsApp link stays: no re-pairing.

## FAQ

**Is this the official WhatsApp API?** No. The official WhatsApp Business Platform is for businesses messaging customers and can't read your personal chats. whatsapp-mcp links to your personal account the same way WhatsApp Desktop does.

**Will I get banned?** It's possible; see the warning at the top. Bans mostly follow spam-like sending: many messages, messaging strangers, identical texts. Read-only mode avoids sending entirely. If your number matters a lot, link a spare number instead.

**Does my data leave my computer?** Your archive, media and voice transcription stay on your computer. The messages Claude reads in a conversation are sent to your AI provider as part of that conversation, like anything else you show it.

**Which platforms does it run on?** macOS (launchd), Linux (systemd) and Windows (10 and 11), on Intel/AMD and ARM. It's a single static binary, so it also runs on a home server or Raspberry Pi.

**Does it work with clients other than Claude?** Yes, any MCP client that can launch a stdio server.

## Contributing

Issues and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md). To report a security problem privately, see [SECURITY.md](SECURITY.md).

If whatsapp-mcp is useful to you, a ⭐ helps other people find it.

## License

MIT, see [LICENSE](LICENSE). Built on [whatsmeow](https://github.com/tulir/whatsmeow) (MPL-2.0). WhatsApp is a trademark of Meta Platforms, Inc.
