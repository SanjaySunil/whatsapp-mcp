# wa-mcp

A WhatsApp MCP server for Claude, on your own WhatsApp account (linked device, via whatsmeow).

## Install

Requires Go and a C compiler (Xcode command line tools). Voice transcription needs `ffmpeg` and `whisper-cpp` from Homebrew, plus a ggml whisper model.

```bash
go install github.com/SanjaySunil/wa-mcp@latest   # or: go build -o ~/.local/bin/wa-mcp .
wa-mcp pair        # scan the QR code with your phone
wa-mcp install     # keep it connected in the background
```

Add it to Claude Code:

```bash
claude mcp add -s user whatsapp -- ~/.local/bin/wa-mcp stdio
```

For Claude Desktop, add this to `claude_desktop_config.json`:

```json
"mcpServers": { "whatsapp": { "command": "/Users/YOU/.local/bin/wa-mcp", "args": ["stdio"] } }
```

## How it's put together

- `wa-mcp daemon` is a background service (launchd, `com.wa-mcp.daemon`) that holds the only WhatsApp connection and keeps every message in a local SQLite archive. It serves MCP on `127.0.0.1:47823`, protected by a token.
- `wa-mcp stdio` is what Claude Desktop and Claude Code launch. It relays tool calls to the daemon, so every Claude window shares one connection.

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

## Rebuild after changing the code

```bash
go build -o ~/.local/bin/wa-mcp . && launchctl kickstart -k gui/$(id -u)/com.wa-mcp.daemon
```

## Tools

- **Read:** `whatsapp_status`, `list_chats`, `get_messages`, `search_messages`, `search_contacts`, `get_group_info`, `get_media` (images, files, and voice notes transcribed with local whisper), `fetch_older_messages`
- **Outgoing:** `draft_message` (text, replies, files), `draft_reaction`, `draft_edit`, `draft_delete`, then `send_draft` after you approve. `discard_draft` throws a draft away.
- **Read receipts:** `mark_read` sends blue ticks, so Claude uses it only when asked.

## Ban-safety limits (`config.json`)

| Setting | Default |
|---|---|
| `min_seconds_between_sends` | 8, plus random jitter and a typing indicator |
| `max_sends_per_hour` / `max_sends_per_day` | 30 / 120 |
| `max_new_chats_per_day` | 5 (people you've never chatted with) |
| `max_same_text_recipients_per_hour` | 3 |
| `draft_ttl_minutes` | 30 |
| `whisper_model` | path to a ggml whisper model |

Other protections:
- Sending stops automatically if WhatsApp reports a temporary ban.
- Your presence stays "unavailable", so your phone keeps getting notifications.
- Only one process can hold the session at a time.
