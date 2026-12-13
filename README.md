# whatsapp-mcp

[![CI](https://github.com/SanjaySunil/whatsapp-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/SanjaySunil/whatsapp-mcp/actions/workflows/ci.yml)

An MCP server for your personal WhatsApp. It links to your account as a device (like WhatsApp Desktop does), keeps your chats in a local SQLite database, and lets Claude, Cursor or any other MCP client read and search them. Voice notes get transcribed locally with whisper.cpp.

It's read-only unless you turn sending on, and even then every message is a draft you have to approve first.

Works on macOS, Linux and Windows. One Go binary, nothing else to install.

> [!WARNING]
> This isn't official and isn't affiliated with WhatsApp or Meta. It uses a reverse-engineered protocol ([whatsmeow](https://github.com/tulir/whatsmeow)), which is against WhatsApp's terms, so your number could get banned. Sending is what usually gets accounts flagged, which is why it's off by default. Use it at your own risk.

Things you can ask once it's set up:

```
what did I miss in the family group this week?
find the address someone sent me last month
transcribe the voice notes I got today
which chats haven't I replied to?
```

## Install

macOS (Apple Silicon and Intel):

```bash
mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/whatsapp-mcp https://github.com/SanjaySunil/whatsapp-mcp/releases/latest/download/whatsapp-mcp-macos && chmod +x ~/.local/bin/whatsapp-mcp
```

Linux (swap in `whatsapp-mcp-linux-arm64` on ARM, e.g. a Raspberry Pi):

```bash
mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/whatsapp-mcp https://github.com/SanjaySunil/whatsapp-mcp/releases/latest/download/whatsapp-mcp-linux-amd64 && chmod +x ~/.local/bin/whatsapp-mcp
```

Windows, in PowerShell (`whatsapp-mcp-windows-arm64.exe` on ARM):

```powershell
$d = "$env:LOCALAPPDATA\Programs\whatsapp-mcp"; New-Item -ItemType Directory -Force $d | Out-Null
Invoke-WebRequest https://github.com/SanjaySunil/whatsapp-mcp/releases/latest/download/whatsapp-mcp-windows-amd64.exe -OutFile "$d\whatsapp-mcp.exe"
```

Or with Go 1.27+: `go install github.com/SanjaySunil/whatsapp-mcp@latest` (ends up in `~/go/bin`).

Then link your phone and start the background service:

```bash
whatsapp-mcp pair      # scan the QR code from WhatsApp > Settings > Linked devices
whatsapp-mcp install   # runs in the background and starts at login
```

(If it's not on your PATH, use the full path: `~/.local/bin/whatsapp-mcp`, or `$env:LOCALAPPDATA\Programs\whatsapp-mcp\whatsapp-mcp.exe` on Windows.)

The first sync pulls your history from your phone, so keep WhatsApp open on it for a minute.

### Hooking it up to Claude

Claude Code:

```bash
claude mcp add -s user whatsapp -- ~/.local/bin/whatsapp-mcp stdio
```

Claude Desktop, Cursor, etc. use the usual MCP config, pointing at the binary:

```json
{ "mcpServers": { "whatsapp": { "command": "/Users/YOU/.local/bin/whatsapp-mcp", "args": ["stdio"] } } }
```

Claude Desktop keeps that in `~/Library/Application Support/Claude/claude_desktop_config.json` on macOS and `%AppData%\Claude\claude_desktop_config.json` on Windows. Cursor's is `~/.cursor/mcp.json`. On Windows the path in the JSON needs double backslashes (`C:\\Users\\YOU\\...\\whatsapp-mcp.exe`).

Restart the app after editing it.

### Voice notes (optional)

You need `ffmpeg` and whisper.cpp's `whisper-cli` on your PATH (`brew install ffmpeg whisper-cpp` on a Mac; on Linux and Windows get them from your package manager or the [whisper.cpp releases](https://github.com/ggml-org/whisper.cpp/releases)), plus a model saved as `whisper-model.bin` in the data folder:

```bash
curl -L -o ~/Library/Application\ Support/whatsapp-mcp/whisper-model.bin \
  https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.bin
```

`ggml-base.bin` is about 150 MB and fine for most things. `ggml-small.bin` is more accurate. You can also point `whisper_model` in `config.json` at any ggml model. Without one, everything else still works, you just don't get transcripts.

## Sending

Sending is off by default (`"read_only": true` in `config.json`). In that mode the tools for sending, reacting, editing, deleting and marking chats as read don't exist at all, so Claude can't message anyone even by accident. It can still write a reply for you to copy.

To turn it on, set `"read_only": false` and run `whatsapp-mcp restart`, then restart your AI app.

With sending on, everything goes through a draft. Claude calls `draft_message` (or `draft_reaction`, `draft_edit`, `draft_delete`), shows you the preview, and only calls `send_draft` once you say yes. One catch: the server can't actually check that you said yes. That part depends on your client asking you before it runs `send_draft`, so don't set that tool to "always allow".

There are also limits to keep the account looking normal:

| Setting | Default |
|---|---|
| `min_seconds_between_sends` | 8, plus some random jitter and a typing indicator |
| `max_sends_per_hour` / `max_sends_per_day` | 30 / 120 |
| `max_new_chats_per_day` | 5 (people you've never messaged) |
| `max_same_text_recipients_per_hour` | 3 |
| `draft_ttl_minutes` | 30 |

If WhatsApp hands out a temporary ban, sending stops until it's over, including across restarts. Your presence stays "unavailable" the whole time, so your phone keeps getting notifications.

## Tools

| Tool | |
|---|---|
| `whatsapp_status` | connection state, how much is stored, sending allowance left |
| `list_chats` | recent chats with unread counts |
| `get_messages` | messages in a chat, paging back in time |
| `search_messages` | search across all chats, including file names and transcripts |
| `search_contacts` | find a person or group by name or number |
| `get_group_info` | members, admins, description |
| `get_media` | images go back to Claude, voice notes get transcribed, other files are saved to disk |
| `fetch_older_messages` | ask your phone for history older than what's stored |
| `draft_*`, `send_draft`, `discard_draft`, `mark_read` | only when sending is on |

## How it works

`whatsapp-mcp daemon` is the background service. It holds the one WhatsApp connection, saves every message to SQLite, and serves MCP on `127.0.0.1:47823` behind a random token. `whatsapp-mcp stdio` is what your AI app actually launches; it just forwards tool calls to the daemon. That way several Claude windows can share one connection instead of fighting over the session.

Where things live:

| | service | data | log |
|---|---|---|---|
| macOS | launchd | `~/Library/Application Support/whatsapp-mcp` | `~/Library/Logs/whatsapp-mcp.log` |
| Linux | systemd user service | `~/.config/whatsapp-mcp` | `whatsapp-mcp.log` in the data folder |
| Windows | starts at login, hidden, no admin needed | `%AppData%\whatsapp-mcp` | `whatsapp-mcp.log` in the data folder |

The data folder has `session.db` (your WhatsApp keys, so treat it like a password), `messages.db`, downloaded `media/`, `config.json` and the `token`.

On a Linux box you don't stay logged into, run `loginctl enable-linger $USER` or the service stops when you log out. No systemd? Run `whatsapp-mcp daemon` under whatever you use instead.

Other commands:

```
whatsapp-mcp status      connection state
whatsapp-mcp restart     after updating or editing config.json
whatsapp-mcp uninstall   remove the background service (keeps your data)
whatsapp-mcp logout      unlink this device
whatsapp-mcp pair --phone +15551234567   link with a code instead of a QR
```

To update, replace the binary and run `whatsapp-mcp restart`.

If you installed v1.0.0, when the command was still called `wa-mcp`: install `whatsapp-mcp`, run `whatsapp-mcp install`, and update the path in your AI app's config. It removes the old service and moves your data over. You don't need to pair again.

## Privacy

Your messages, media and transcripts stay on your machine. Whatever Claude reads during a conversation does go to your AI provider, same as anything else you paste into a chat.

## Contributing

Issues and PRs welcome, see [CONTRIBUTING.md](CONTRIBUTING.md). Please report security problems privately ([SECURITY.md](SECURITY.md)).

MIT licensed. WhatsApp is a trademark of Meta.
