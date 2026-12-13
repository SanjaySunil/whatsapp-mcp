# wa-mcp

A WhatsApp MCP server for Claude, on your own WhatsApp account (linked device, via [whatsmeow](https://github.com/tulir/whatsmeow)).

> **Unofficial.** This project is not affiliated with, endorsed by, or supported by WhatsApp or Meta. It connects as a linked device using a reverse-engineered protocol, which WhatsApp's terms don't allow. Using it can get your number temporarily or permanently banned. The sending limits below lower that risk; they can't remove it. Use it on your own account, at your own risk.

**macOS only.** The background service uses launchd and macOS folders (`~/Library/...`). Linux and Windows aren't supported yet.

## Install

Requires Go 1.27+ and a C compiler (`xcode-select --install`).

```bash
GOBIN=~/.local/bin go install github.com/SanjaySunil/wa-mcp@latest   # or, from a clone: go build -o ~/.local/bin/wa-mcp .
~/.local/bin/wa-mcp pair        # scan the QR code with your phone
~/.local/bin/wa-mcp install     # keep it connected in the background
```

### Voice note transcription (optional)

Voice notes are transcribed on your Mac with whisper.cpp; nothing is uploaded. Install the tools and a model:

```bash
brew install ffmpeg whisper-cpp
curl -L -o ~/Library/Application\ Support/wa-mcp/whisper-model.bin \
  https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.bin
```

`ggml-base.bin` (~150 MB) is a good default. For better accuracy use `ggml-small.bin`, or point `whisper_model` in `config.json` at any ggml model file. Without a model, everything else still works and `get_media` just skips the transcript.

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

## Read-only mode (the default)

Out of the box, wa-mcp only reads. `read_only` is `true` in `config.json`, and the server doesn't offer any tool that reaches another person: no drafts, sending, reactions, edits, deletes or read receipts (blue ticks). Claude can still read, search, open media and transcribe voice notes, and can write replies for you to send from your phone.

Reading is the lowest-risk way to use an unofficial client, since WhatsApp's spam detection mostly looks at what you send. It isn't risk-free (see the warning at the top).

To turn sending on, set `"read_only": false` in `~/Library/Application Support/wa-mcp/config.json`, then restart the service and your Claude app:

```bash
launchctl kickstart -k gui/$(id -u)/com.wa-mcp.daemon
```

## Tools

- **Read:** `whatsapp_status`, `list_chats`, `get_messages`, `search_messages`, `search_contacts`, `get_group_info`, `get_media` (images, files, and voice notes transcribed with local whisper), `fetch_older_messages`
- **Outgoing (only when `read_only` is off):** `draft_message` (text, replies, files), `draft_reaction`, `draft_edit`, `draft_delete`, then `send_draft` after you approve. `discard_draft` throws a draft away.
- **Read receipts (only when `read_only` is off):** `mark_read` sends blue ticks, so Claude uses it only when asked.

### About approval

Nothing is sent by a `draft_*` tool, and the server tells Claude to show you each draft and wait for your yes before calling `send_draft`. The server itself can't tell whether you actually approved: that step relies on the client following those instructions. If your MCP client is set to run tools without asking (an "always allow" or auto-approve setting for `send_draft`), messages can go out without you seeing them. Keep `send_draft` on manual approval.

Attachments are read from the path in the draft when it's sent, so the preview shows that path. Check it before approving.

## Ban-safety limits (`config.json`)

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

## License

MIT, see [LICENSE](LICENSE). whatsmeow is licensed separately under MPL-2.0.
