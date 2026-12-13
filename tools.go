package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

const version = "1.0.0"

const serverInstructions = `WhatsApp for the user's own account.

Reading: use list_chats, get_messages, search_messages and search_contacts freely. A chat can be named by a contact or group name, a phone number in any format, or a JID; if a name is ambiguous you get candidates, so ask the user or pass the JID.

Sending: nothing goes out without the user's approval. Every outgoing action (message, reply, file, reaction, edit, delete) is a two-step flow:
1. Call a draft_* tool. It returns a draft id and an exact preview.
2. Show the user the preview word for word and ask them to approve it. Only call send_draft after they clearly say yes in their own words. If they ask for changes, discard the draft, make a new one and show it again.
Never send to several people in a row without the user approving each one, and never bulk-message. The server enforces pacing and daily limits to protect the account from being banned; if a limit is hit, tell the user rather than trying to work around it.`

const readOnlyInstructions = `WhatsApp for the user's own account, in read-only mode.

Use list_chats, get_messages, search_messages, search_contacts, get_group_info, get_media and fetch_older_messages freely. A chat can be named by a contact or group name, a phone number in any format, or a JID; if a name is ambiguous you get candidates, so ask the user or pass the JID.

Sending is turned off: this server cannot send messages, reactions, edits, deletes or read receipts. If the user wants to reply, write the text for them to send from their phone. Reading here never marks messages as read.`

func instructionsFor(cfg Config) string {
	if cfg.ReadOnly {
		return readOnlyInstructions
	}
	return serverInstructions
}

func boolp(b bool) *bool { return &b }

// addTool registers a tool with crash protection and a "linked yet?" check,
// so one bad call can never take the background service down.
func addTool[In any](s *mcp.Server, t *mcp.Tool, h mcp.ToolHandlerFor[In, any], c *Core) {
	mcp.AddTool(s, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (res *mcp.CallToolResult, out any, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("panic in %s: %v\n%s", t.Name, r, debug.Stack())
				res, out, err = fail(fmt.Errorf("internal error in %s: %v", t.Name, r))
			}
		}()
		if t.Name != "whatsapp_status" && t.Name != "discard_draft" && (c.cli.Store.ID == nil || c.cli.Store.Contacts == nil) {
			return fail(fmt.Errorf("WhatsApp isn't linked yet. Ask the user to run `whatsapp-mcp pair` in a terminal"))
		}
		return h(ctx, req, in)
	})
}

var (
	readOnly  = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolp(false)}
	draftOnly = &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: boolp(false), OpenWorldHint: boolp(false)}
	outward   = &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: boolp(true), OpenWorldHint: boolp(true)}
)

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func fail(err error) (*mcp.CallToolResult, any, error) {
	r := text("Error: " + err.Error())
	r.IsError = true
	return r, nil, nil
}

func ok(s string) (*mcp.CallToolResult, any, error) { return text(s), nil, nil }

func parseWhen(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	for _, f := range []string{time.RFC3339, "2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(f, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("can't read date %q; use YYYY-MM-DD or YYYY-MM-DD HH:MM", s)
}

func clamp(n, def, max int) int {
	if n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

// formatMessages renders messages compactly for Claude, with the ids it
// needs to reply, react, edit or fetch media.
func (c *Core) formatMessages(ctx context.Context, ms []MsgRow, showChat bool) string {
	if len(ms) == 0 {
		return "No messages found."
	}
	names := map[string]string{}
	name := func(j string) string {
		if n, ok := names[j]; ok {
			return n
		}
		n := c.displayName(ctx, j)
		names[j] = n
		return n
	}
	byChat := map[string][]string{}
	for _, m := range ms {
		byChat[m.Chat] = append(byChat[m.Chat], m.ID)
	}
	reacts := map[string][]string{}
	for chat, ids := range byChat {
		for id, rs := range c.db.reactionsFor(chat, ids) {
			reacts[chat+"/"+id] = rs
		}
	}
	var b strings.Builder
	lastDay := ""
	for _, m := range ms {
		day := m.TS.Format("Mon 2 Jan 2006")
		if day != lastDay && !showChat {
			fmt.Fprintf(&b, "\n— %s —\n", day)
			lastDay = day
		}
		ts := m.TS.Format("15:04")
		if showChat {
			ts = m.TS.Format("2006-01-02 15:04")
		}
		who := name(m.Sender)
		if m.FromMe {
			who = "Me"
		}
		if showChat {
			fmt.Fprintf(&b, "[%s] %s | %s: ", ts, c.labelFor(ctx, m.Chat), who)
		} else {
			fmt.Fprintf(&b, "[%s] %s: ", ts, who)
		}
		body := m.Text
		if m.Deleted {
			body = "(deleted)"
		}
		if m.Kind != "text" && !m.Deleted {
			att := "<" + m.Kind
			if m.FileName != "" {
				att += " " + m.FileName
			}
			att += ">"
			if m.Transcript != "" {
				att += " transcript: \"" + m.Transcript + "\""
			}
			if body != "" && !strings.HasPrefix(body, titleCase(m.Kind)) {
				body = att + " " + body
			} else if body == "" {
				body = att
			}
		}
		if showChat {
			body = oneLine(body, 300)
		}
		b.WriteString(body)
		var meta []string
		meta = append(meta, "id:"+m.ID)
		if m.QuotedID != "" {
			meta = append(meta, "reply to "+m.QuotedID)
		}
		if m.Edited {
			meta = append(meta, "edited")
		}
		if rs := reacts[m.Chat+"/"+m.ID]; len(rs) > 0 {
			var parts []string
			for _, r := range rs {
				p := strings.SplitN(r, "|", 2)
				parts = append(parts, p[0]+" "+name(p[1]))
			}
			meta = append(meta, "reactions: "+strings.Join(parts, ", "))
		}
		if showChat {
			meta = append(meta, "chat:"+m.Chat)
		}
		fmt.Fprintf(&b, "  ⟨%s⟩\n", strings.Join(meta, "; "))
	}
	return strings.TrimLeft(b.String(), "\n")
}

func (c *Core) draftPreview(ctx context.Context, d *Draft, warnings []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "DRAFT %s — not sent.\n\nTo: %s\n", d.ID, d.ChatLabel)
	if d.TargetID != "" {
		quoted := d.TargetID
		if row, _, err := c.db.getMessage(d.Chat.String(), d.TargetID); err == nil {
			who := c.displayName(ctx, row.Sender)
			if row.FromMe {
				who = "Me"
			}
			quoted = fmt.Sprintf("%s: \"%s\"", who, oneLine(row.Text+" <"+row.Kind+">", 120))
		}
		label := map[string]string{"message": "Replying to", "reaction": "Reacting to", "edit": "Editing", "delete": "Deleting for everyone"}[d.Kind]
		fmt.Fprintf(&b, "%s: %s\n", label, quoted)
	}
	switch d.Kind {
	case "message":
		if d.FilePath != "" {
			fmt.Fprintf(&b, "Attachment: %s\n", d.FilePath)
		}
		if d.Text != "" {
			fmt.Fprintf(&b, "Message:\n\n%s\n", d.Text)
		}
	case "reaction":
		if d.Emoji == "" {
			b.WriteString("Action: remove my reaction\n")
		} else {
			fmt.Fprintf(&b, "Reaction: %s\n", d.Emoji)
		}
	case "edit":
		fmt.Fprintf(&b, "New text:\n\n%s\n", d.Text)
	}
	for _, w := range warnings {
		fmt.Fprintf(&b, "\n⚠ %s", w)
	}
	b.WriteString("\n\nShow this preview to the user exactly as written and wait for an explicit yes before calling send_draft. Expires in " +
		fmt.Sprint(c.cfg.DraftTTLMinutes) + " minutes.")
	return b.String()
}

// newServer builds the MCP server. In the stdio launcher, c is nil and the
// server is only used to read the tool list; calls go to the daemon.
// In read-only mode the tools that reach other people are never registered.
func newServer(c *Core, cfg Config) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "whatsapp", Title: "WhatsApp", Version: version},
		&mcp.ServerOptions{Instructions: instructionsFor(cfg)})

	type none struct{}
	addTool(s, &mcp.Tool{Name: "whatsapp_status", Annotations: readOnly,
		Description: "Connection state, linked number, how much history is stored, and how much of today's sending allowance is left. Check this first if anything seems off."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ none) (*mcp.CallToolResult, any, error) {
			st, detail := c.getState()
			var b strings.Builder
			fmt.Fprintf(&b, "State: %s %s\n", st, detail)
			if id := c.cli.Store.ID; id != nil {
				fmt.Fprintf(&b, "Linked as: +%s (%s)\n", id.User, c.cli.Store.PushName)
			} else {
				b.WriteString("Not linked. Run `whatsapp-mcp pair` in a terminal.\n")
			}
			c.mu.Lock()
			fmt.Fprintf(&b, "Last activity: %s\nHistory sync chunks received: %d\n", c.lastEvent.Format(time.RFC3339), c.historyChunks)
			c.mu.Unlock()
			chats, _ := c.db.listChats(100000)
			fmt.Fprintf(&b, "Stored: %d messages in %d chats\n", c.db.countMessages(""), len(chats))
			now := time.Now()
			if c.cfg.ReadOnly {
				b.WriteString("Sending: off (read_only is on in config.json)\n")
			}
			fmt.Fprintf(&b, "Sends: %d/%d this hour, %d/%d in 24h, new people today %d/%d\n",
				c.db.sendsSince(now.Add(-time.Hour)), c.cfg.MaxSendsPerHour,
				c.db.sendsSince(now.Add(-24*time.Hour)), c.cfg.MaxSendsPerDay,
				c.db.newChatsSince(now.Add(-24*time.Hour)), c.cfg.MaxNewChatsPerDay)
			if c.whisperModel() == "" {
				b.WriteString("Voice transcription: off (no whisper model)\n")
			} else {
				b.WriteString("Voice transcription: on (local whisper)\n")
			}
			return ok(b.String())
		}, c)

	type searchIn struct {
		Query string `json:"query" jsonschema:"part of a name, or part of a phone number"`
		Limit int    `json:"limit,omitempty" jsonschema:"max results, default 15"`
	}
	addTool(s, &mcp.Tool{Name: "search_contacts", Annotations: readOnly,
		Description: "Find people and groups by name (contact name, their WhatsApp profile name, or group name; accents and case ignored) or by any part of a phone number. Includes people who aren't in the address book."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, any, error) {
			ms := c.search(ctx, in.Query, clamp(in.Limit, 15, 50))
			if len(ms) == 0 {
				return ok("No matches.")
			}
			var b strings.Builder
			for _, m := range ms {
				kind := "person"
				if m.IsGroup {
					kind = "group"
				}
				fmt.Fprintf(&b, "- %s [%s] jid=%s", c.labelFor(ctx, m.JID.String()), kind, m.JID)
				if len(m.Alt) > 1 {
					fmt.Fprintf(&b, " also known as: %s", strings.Join(m.Alt[1:], ", "))
				}
				if !m.LastTS.IsZero() && m.LastTS.Unix() > 0 {
					fmt.Fprintf(&b, " last message %s", m.LastTS.Format("2006-01-02"))
				}
				b.WriteString("\n")
			}
			return ok(b.String())
		}, c)

	type listIn struct {
		Query      string `json:"query,omitempty" jsonschema:"only chats whose name matches this"`
		UnreadOnly bool   `json:"unread_only,omitempty"`
		Type       string `json:"type,omitempty" jsonschema:"all (default), people or groups"`
		Limit      int    `json:"limit,omitempty" jsonschema:"default 25"`
	}
	addTool(s, &mcp.Tool{Name: "list_chats", Annotations: readOnly,
		Description: "Recent chats, newest first, with unread counts and a preview of the last message."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, any, error) {
			limit := clamp(in.Limit, 25, 200)
			chats, err := c.db.listChats(5000)
			if err != nil {
				return fail(err)
			}
			q := fold(in.Query)
			var b strings.Builder
			n := 0
			for _, ch := range chats {
				if in.UnreadOnly && ch.Unread == 0 || in.Type == "people" && ch.IsGroup || in.Type == "groups" && !ch.IsGroup {
					continue
				}
				label := c.labelFor(ctx, ch.JID)
				if q != "" && !strings.Contains(fold(label), q) {
					continue
				}
				fmt.Fprintf(&b, "- %s", label)
				if ch.Unread > 0 {
					fmt.Fprintf(&b, " [%d unread]", ch.Unread)
				}
				fmt.Fprintf(&b, " jid=%s\n", ch.JID)
				if m := c.db.lastMessage(ch.JID); m != nil {
					who := c.displayName(ctx, m.Sender)
					if m.FromMe {
						who = "Me"
					}
					body := m.Text
					if body == "" {
						body = "<" + m.Kind + ">"
					}
					fmt.Fprintf(&b, "    %s %s: %s\n", m.TS.Format("2006-01-02 15:04"), who, oneLine(body, 100))
				}
				if n++; n >= limit {
					break
				}
			}
			if n == 0 {
				return ok("No chats match.")
			}
			return ok(b.String())
		}, c)

	type getIn struct {
		Chat   string `json:"chat" jsonschema:"contact or group name, phone number, or JID"`
		Limit  int    `json:"limit,omitempty" jsonschema:"how many of the newest messages, default 40, max 500"`
		Before string `json:"before,omitempty" jsonschema:"only messages before this date/time (YYYY-MM-DD or YYYY-MM-DD HH:MM)"`
		After  string `json:"after,omitempty" jsonschema:"only messages after this date/time"`
	}
	addTool(s, &mcp.Tool{Name: "get_messages", Annotations: readOnly,
		Description: "Read a chat's messages, oldest first. Each line ends with the message id (for replying, reacting or getting media). Page back in time with before=<timestamp of the oldest message you have>. If history runs out, try fetch_older_messages."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, any, error) {
			j, err := c.resolveChat(ctx, in.Chat)
			if err != nil {
				return fail(err)
			}
			q := MsgQuery{Chat: j.String(), Limit: clamp(in.Limit, 40, 500)}
			if q.Before, err = parseWhen(in.Before); err != nil {
				return fail(err)
			}
			if q.After, err = parseWhen(in.After); err != nil {
				return fail(err)
			}
			ms, err := c.db.queryMessages(q)
			if err != nil {
				return fail(err)
			}
			head := fmt.Sprintf("Chat: %s  jid=%s\n", c.labelFor(ctx, j.String()), j)
			if len(ms) == 0 && c.db.countMessages(j.String()) == 0 {
				return ok(head + "No messages stored for this chat yet. If you expected some, try fetch_older_messages.")
			}
			return ok(head + c.formatMessages(ctx, ms, false))
		}, c)

	type searchMsgIn struct {
		Query  string `json:"query" jsonschema:"words to look for (all must appear); matches text, captions, file names and voice transcripts"`
		Chat   string `json:"chat,omitempty" jsonschema:"limit to one chat"`
		From   string `json:"from,omitempty" jsonschema:"limit to messages sent by this person"`
		After  string `json:"after,omitempty"`
		Before string `json:"before,omitempty"`
		Limit  int    `json:"limit,omitempty" jsonschema:"default 40"`
	}
	addTool(s, &mcp.Tool{Name: "search_messages", Annotations: readOnly,
		Description: "Search all stored messages across chats."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in searchMsgIn) (*mcp.CallToolResult, any, error) {
			q := MsgQuery{Text: in.Query, Limit: clamp(in.Limit, 40, 300)}
			if in.Chat != "" {
				j, err := c.resolveChat(ctx, in.Chat)
				if err != nil {
					return fail(err)
				}
				q.Chat = j.String()
			}
			if in.From != "" {
				j, err := c.resolveChat(ctx, in.From)
				if err != nil {
					return fail(err)
				}
				q.Sender = j.String()
			}
			var err error
			if q.Before, err = parseWhen(in.Before); err != nil {
				return fail(err)
			}
			if q.After, err = parseWhen(in.After); err != nil {
				return fail(err)
			}
			ms, err := c.db.queryMessages(q)
			if err != nil {
				return fail(err)
			}
			return ok(c.formatMessages(ctx, ms, true))
		}, c)

	type chatIn struct {
		Chat string `json:"chat" jsonschema:"group name or JID"`
	}
	addTool(s, &mcp.Tool{Name: "get_group_info", Annotations: readOnly,
		Description: "A group's name, description and members (with admins marked)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in chatIn) (*mcp.CallToolResult, any, error) {
			j, err := c.resolveChat(ctx, in.Chat)
			if err != nil {
				return fail(err)
			}
			if j.Server != types.GroupServer {
				return fail(fmt.Errorf("%s is not a group", c.labelFor(ctx, j.String())))
			}
			g, err := c.cli.GetGroupInfo(ctx, j)
			if err != nil {
				return fail(err)
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%s  jid=%s\nCreated %s\n", g.GroupName.Name, g.JID, g.GroupCreated.Format("2006-01-02"))
			if g.Topic != "" {
				fmt.Fprintf(&b, "Description: %s\n", g.Topic)
			}
			fmt.Fprintf(&b, "%d members:\n", len(g.Participants))
			for _, p := range g.Participants {
				pj := p.JID
				if !p.PhoneNumber.IsEmpty() {
					pj = p.PhoneNumber
				}
				role := ""
				if p.IsSuperAdmin {
					role = " (owner)"
				} else if p.IsAdmin {
					role = " (admin)"
				}
				fmt.Fprintf(&b, "- %s%s\n", c.labelFor(ctx, c.canonical(ctx, pj).String()), role)
			}
			return ok(b.String())
		}, c)

	type mediaIn struct {
		Chat      string `json:"chat"`
		MessageID string `json:"message_id"`
	}
	addTool(s, &mcp.Tool{Name: "get_media", Annotations: readOnly,
		Description: "Open a message's attachment. Images come back so you can see them; voice notes and audio are transcribed locally; other files are saved to disk and the path is returned."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in mediaIn) (*mcp.CallToolResult, any, error) {
			j, err := c.resolveChat(ctx, in.Chat)
			if err != nil {
				return fail(err)
			}
			path, row, err := c.downloadMedia(ctx, j.String(), in.MessageID)
			if err != nil {
				return fail(err)
			}
			res := text("Saved to " + path)
			switch {
			case row.Kind == "image" || row.Kind == "sticker":
				if data, err := os.ReadFile(path); err == nil && len(data) < 5<<20 {
					mime := strings.SplitN(row.Mime, ";", 2)[0]
					if mime == "" {
						mime = "image/webp"
					}
					res.Content = append(res.Content, &mcp.ImageContent{Data: data, MIMEType: mime})
				}
			case row.Kind == "voice" || row.Kind == "audio":
				t := row.Transcript
				if t == "" {
					if t, err = c.transcribe(ctx, path); err != nil {
						res.Content = append(res.Content, &mcp.TextContent{Text: "Transcription unavailable: " + err.Error()})
						break
					}
					c.db.setTranscript(j.String(), in.MessageID, t)
				}
				res.Content = append(res.Content, &mcp.TextContent{Text: "Transcript: " + t})
			}
			return res, nil, nil
		}, c)

	type olderIn struct {
		Chat  string `json:"chat"`
		Count int    `json:"count,omitempty" jsonschema:"how many older messages to ask the phone for, default 50, max 100"`
	}
	addTool(s, &mcp.Tool{Name: "fetch_older_messages", Annotations: readOnly,
		Description: "Ask your phone for messages older than the oldest one stored for a chat. Your phone must be online. Waits up to 25 seconds, then read them with get_messages."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in olderIn) (*mcp.CallToolResult, any, error) {
			j, err := c.resolveChat(ctx, in.Chat)
			if err != nil {
				return fail(err)
			}
			oldest := c.db.oldestMessage(j.String())
			if oldest == nil {
				return fail(fmt.Errorf("no messages stored for this chat to anchor on. WhatsApp only lets a linked device request history older than a message it already has"))
			}
			chat := j
			if ch, ok := c.db.getChat(j.String()); ok && ch.WAJID != "" {
				if wj, err := types.ParseJID(ch.WAJID); err == nil {
					chat = wj
				}
			}
			sender, _ := types.ParseJID(oldest.Sender)
			info := &types.MessageInfo{
				MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: oldest.FromMe, IsGroup: chat.Server == types.GroupServer},
				ID:            oldest.ID, Timestamp: oldest.TS,
			}
			before := c.db.countMessages(j.String())
			asked := time.Now()
			req := c.cli.BuildHistorySyncRequest(info, clamp(in.Count, 50, 100))
			if _, err := c.cli.SendMessage(ctx, c.cli.Store.ID.ToNonAD(), req, whatsmeow.SendRequestExtra{Peer: true}); err != nil {
				return fail(err)
			}
			deadline := time.Now().Add(25 * time.Second)
			for time.Now().Before(deadline) {
				time.Sleep(2 * time.Second)
				c.mu.Lock()
				answered, got := c.onDemandAt.After(asked), c.onDemandMsgs
				c.mu.Unlock()
				if answered {
					time.Sleep(time.Second)
					if n := c.db.countMessages(j.String()); n > before {
						return ok(fmt.Sprintf("Got %d older messages. Read them with get_messages(before=%q).", n-before, oldest.TS.Add(time.Second).Format("2006-01-02 15:04")))
					}
					if got == 0 {
						return ok(fmt.Sprintf("Your phone has nothing older than %s for this chat, so the stored history is complete.", oldest.TS.Format("2 Jan 2006")))
					}
				}
			}
			return ok("Asked the phone, nothing arrived yet. Your phone may be offline, or there's no older history. It may still arrive in a minute.")
		}, c)

	if cfg.ReadOnly {
		return s
	}

	addTool(s, &mcp.Tool{Name: "mark_read", Annotations: &mcp.ToolAnnotations{OpenWorldHint: boolp(true)},
		Description: "Mark a chat as read. This sends read receipts (blue ticks) that the other person can see, so only do it when the user asks."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in chatIn) (*mcp.CallToolResult, any, error) {
			j, err := c.resolveChat(ctx, in.Chat)
			if err != nil {
				return fail(err)
			}
			ms, _ := c.db.queryMessages(MsgQuery{Chat: j.String(), After: time.Now().Add(-14 * 24 * time.Hour), Limit: 200})
			bySender := map[string][]types.MessageID{}
			var last time.Time
			for _, m := range ms {
				if !m.FromMe {
					bySender[m.Sender] = append(bySender[m.Sender], m.ID)
					last = m.TS
				}
			}
			for s, ids := range bySender {
				sj, _ := types.ParseJID(s)
				if j.Server != types.GroupServer {
					sj = types.EmptyJID
				}
				if err := c.cli.MarkRead(ctx, ids, last, j, sj); err != nil {
					return fail(err)
				}
			}
			c.db.setUnread(j.String(), 0)
			return ok("Marked as read.")
		}, c)

	// ---- drafts ----

	type draftMsgIn struct {
		Chat     string `json:"chat" jsonschema:"contact or group name, phone number with country code, or JID"`
		Text     string `json:"text,omitempty" jsonschema:"message text (or the caption, when sending a file)"`
		ReplyTo  string `json:"reply_to,omitempty" jsonschema:"message id to quote-reply to"`
		FilePath string `json:"file_path,omitempty" jsonschema:"absolute path of a file on this computer to attach (image, video, .ogg voice note, or any document)"`
	}
	addTool(s, &mcp.Tool{Name: "draft_message", Annotations: draftOnly,
		Description: "Prepare a message, reply or file to send. Does NOT send. Returns a preview to show the user; send it with send_draft only after the user approves."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in draftMsgIn) (*mcp.CallToolResult, any, error) {
			if strings.TrimSpace(in.Text) == "" && in.FilePath == "" {
				return fail(fmt.Errorf("give text, a file, or both"))
			}
			j, err := c.resolveChat(ctx, in.Chat)
			if err != nil {
				return fail(err)
			}
			d := &Draft{Kind: "message", Chat: j, Text: in.Text, FilePath: in.FilePath, TargetID: in.ReplyTo}
			if in.FilePath != "" {
				st, err := os.Stat(in.FilePath)
				if err != nil {
					return fail(fmt.Errorf("can't read file: %w", err))
				}
				if st.Size() > 100<<20 {
					return fail(fmt.Errorf("file is over 100 MB"))
				}
			}
			if in.ReplyTo != "" {
				if _, _, err := c.db.getMessage(j.String(), in.ReplyTo); err != nil {
					return fail(err)
				}
			}
			var warnings []string
			if !c.isKnownChat(ctx, j) {
				d.NewChat = true
				if j.Server == types.DefaultUserServer && c.cli.IsConnected() {
					res, err := c.cli.IsOnWhatsApp(ctx, []string{"+" + j.User})
					if err == nil && (len(res) == 0 || !res[0].IsIn) {
						return fail(fmt.Errorf("+%s is not on WhatsApp", j.User))
					}
				}
				warnings = append(warnings, "You have never chatted with this number. First messages to strangers count toward a small daily limit.")
			}
			if err := c.preflight(ctx, d); err != nil {
				return fail(err)
			}
			d.ChatLabel = c.labelFor(ctx, j.String())
			c.drafts.add(d)
			return ok(c.draftPreview(ctx, d, warnings))
		}, c)

	type draftReactIn struct {
		Chat      string `json:"chat"`
		MessageID string `json:"message_id"`
		Emoji     string `json:"emoji" jsonschema:"one emoji, or empty to remove your reaction"`
	}
	addTool(s, &mcp.Tool{Name: "draft_reaction", Annotations: draftOnly,
		Description: "Prepare an emoji reaction to a message. Does NOT send; needs send_draft after the user approves."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in draftReactIn) (*mcp.CallToolResult, any, error) {
			j, err := c.resolveChat(ctx, in.Chat)
			if err != nil {
				return fail(err)
			}
			if _, _, err := c.db.getMessage(j.String(), in.MessageID); err != nil {
				return fail(err)
			}
			d := &Draft{Kind: "reaction", Chat: j, TargetID: in.MessageID, Emoji: strings.TrimSpace(in.Emoji), ChatLabel: c.labelFor(ctx, j.String())}
			if err := c.preflight(ctx, d); err != nil {
				return fail(err)
			}
			c.drafts.add(d)
			return ok(c.draftPreview(ctx, d, nil))
		}, c)

	type draftEditIn struct {
		Chat      string `json:"chat"`
		MessageID string `json:"message_id" jsonschema:"one of your own text messages, sent within the last 15 minutes"`
		Text      string `json:"text" jsonschema:"the replacement text"`
	}
	addTool(s, &mcp.Tool{Name: "draft_edit", Annotations: draftOnly,
		Description: "Prepare an edit of one of your own recent text messages (WhatsApp allows edits for 15 minutes). Does NOT send; needs send_draft after approval."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in draftEditIn) (*mcp.CallToolResult, any, error) {
			j, err := c.resolveChat(ctx, in.Chat)
			if err != nil {
				return fail(err)
			}
			row, _, err := c.db.getMessage(j.String(), in.MessageID)
			if err != nil {
				return fail(err)
			}
			if !row.FromMe || row.Kind != "text" {
				return fail(fmt.Errorf("you can only edit your own text messages"))
			}
			if time.Since(row.TS) > 15*time.Minute {
				return fail(fmt.Errorf("that message is older than 15 minutes; WhatsApp no longer allows editing it"))
			}
			d := &Draft{Kind: "edit", Chat: j, TargetID: in.MessageID, Text: in.Text, ChatLabel: c.labelFor(ctx, j.String())}
			if err := c.preflight(ctx, d); err != nil {
				return fail(err)
			}
			c.drafts.add(d)
			return ok(c.draftPreview(ctx, d, nil))
		}, c)

	type draftDelIn struct {
		Chat      string `json:"chat"`
		MessageID string `json:"message_id" jsonschema:"one of your own messages"`
	}
	addTool(s, &mcp.Tool{Name: "draft_delete", Annotations: draftOnly,
		Description: "Prepare deleting one of your own messages for everyone (WhatsApp allows this for about 2 days). Does NOT delete; needs send_draft after approval."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in draftDelIn) (*mcp.CallToolResult, any, error) {
			j, err := c.resolveChat(ctx, in.Chat)
			if err != nil {
				return fail(err)
			}
			row, _, err := c.db.getMessage(j.String(), in.MessageID)
			if err != nil {
				return fail(err)
			}
			if !row.FromMe {
				return fail(fmt.Errorf("you can only delete your own messages for everyone"))
			}
			if time.Since(row.TS) > 48*time.Hour {
				return fail(fmt.Errorf("that message is more than 2 days old; WhatsApp no longer allows deleting it for everyone"))
			}
			d := &Draft{Kind: "delete", Chat: j, TargetID: in.MessageID, ChatLabel: c.labelFor(ctx, j.String())}
			c.drafts.add(d)
			return ok(c.draftPreview(ctx, d, nil))
		}, c)

	type draftIDIn struct {
		DraftID string `json:"draft_id"`
	}
	addTool(s, &mcp.Tool{Name: "send_draft", Annotations: outward,
		Description: "Send a draft. ONLY call this after showing the user the draft preview and getting their explicit approval in this conversation. Sends are paced (a few seconds with a typing indicator), so this can take up to ~15 seconds."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in draftIDIn) (*mcp.CallToolResult, any, error) {
			d, found := c.drafts.take(in.DraftID)
			if !found {
				return fail(fmt.Errorf("no draft %s (it may have expired or already been sent). Make a new draft", in.DraftID))
			}
			if time.Since(d.Created) > time.Duration(c.cfg.DraftTTLMinutes)*time.Minute {
				return fail(fmt.Errorf("draft expired; make a new one and show it to the user again"))
			}
			id, err := c.sendDraft(ctx, d)
			if err != nil {
				if strings.Contains(err.Error(), "not connected") {
					c.drafts.mu.Lock()
					c.drafts.m[d.ID] = d
					c.drafts.mu.Unlock()
				}
				return fail(err)
			}
			verb := map[string]string{"message": "Sent to", "reaction": "Reacted in chat with", "edit": "Edited in chat with", "delete": "Deleted in chat with"}[d.Kind]
			return ok(fmt.Sprintf("%s %s at %s (id:%s).", verb, d.ChatLabel, time.Now().Format("15:04"), id))
		}, c)

	addTool(s, &mcp.Tool{Name: "discard_draft", Annotations: draftOnly,
		Description: "Throw away a draft without sending it."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in draftIDIn) (*mcp.CallToolResult, any, error) {
			if c.drafts.drop(in.DraftID) {
				return ok("Discarded.")
			}
			return ok("No such draft (already gone).")
		}, c)

	return s
}

// titleCase upper-cases the first letter of an ASCII word ("image" -> "Image").
func titleCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
