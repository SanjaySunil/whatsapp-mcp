package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// Core owns the one and only WhatsApp connection. Exactly one process may
// hold it at a time (see lock in main.go): two clients on the same session are a
// classic cause of disconnect loops and of WhatsApp flagging the device.
type Core struct {
	cfg    Config
	cli    *whatsmeow.Client
	db     *Store
	drafts *Drafts

	sendMu sync.Mutex

	mu            sync.Mutex
	state         string // connecting | connected | disconnected | logged_out | banned
	stateDetail   string
	lastEvent     time.Time
	historyChunks int
	lastHistory   time.Time
	banUntil      time.Time
	onDemandAt    time.Time
	onDemandMsgs  int
	contactsCache []contactEntry
	contactsAt    time.Time
}

func newCore(ctx context.Context, cfg Config) (*Core, error) {
	db, err := openStore(pathIn("messages.db"))
	if err != nil {
		return nil, err
	}
	// Identify honestly as a desktop companion and ask for full history,
	// like WhatsApp Desktop does. A desktop companion gets a much fuller
	// initial sync than a "web" one.
	store.SetOSInfo("whatsapp-mcp ("+osName()+")", [3]uint32{1, 0, 0})
	store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_DESKTOP.Enum()
	store.DeviceProps.RequireFullSync = proto.Bool(true)
	store.DeviceProps.HistorySyncConfig.FullSyncDaysLimit = proto.Uint32(3650)
	store.DeviceProps.HistorySyncConfig.FullSyncSizeMbLimit = proto.Uint32(4096)

	container, err := sqlstore.New(ctx, "sqlite",
		sqliteDSN(pathIn("session.db"), "foreign_keys(1)", "journal_mode(WAL)", "busy_timeout(10000)"),
		waLog.Stdout("store", "WARN", false))
	if err != nil {
		return nil, fmt.Errorf("open session store: %w", err)
	}
	dev, err := container.GetFirstDevice(ctx)
	if err != nil {
		return nil, err
	}
	cli := whatsmeow.NewClient(dev, waLog.Stdout("wa", "WARN", false))
	cli.EnableAutoReconnect = true
	cli.AutomaticMessageRerequestFromPhone = true

	c := &Core{cfg: cfg, cli: cli, db: db, drafts: newDrafts(), state: "disconnected"}
	if b, err := os.ReadFile(pathIn("ban_until")); err == nil {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b))); err == nil {
			c.banUntil = t
		}
	}
	cli.AddEventHandler(c.onEvent)
	return c, nil
}

func (c *Core) setState(s, detail string) {
	c.mu.Lock()
	c.state, c.stateDetail = s, detail
	c.mu.Unlock()
	log.Printf("state: %s %s", s, detail)
}

func (c *Core) getState() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state, c.stateDetail
}

func (c *Core) onEvent(evt any) {
	c.mu.Lock()
	c.lastEvent = time.Now()
	c.mu.Unlock()
	ctx := context.Background()

	switch e := evt.(type) {
	case *events.Connected:
		c.setState("connected", "")
		// Don't appear "online": staying unavailable keeps notifications
		// flowing to your phone and looks like a normal idle desktop app.
		c.cli.SendPresence(ctx, types.PresenceUnavailable)
		go c.refreshGroups(ctx)
		go c.mergeLIDs(ctx)
	case *events.Disconnected:
		c.setState("disconnected", "reconnecting automatically")
	case *events.KeepAliveTimeout:
		c.setState("connected", fmt.Sprintf("keepalive timeouts: %d", e.ErrorCount))
	case *events.StreamReplaced:
		c.setState("disconnected", "another client took over this session; restart the daemon")
	case *events.LoggedOut:
		c.setState("logged_out", fmt.Sprintf("unlinked by phone (reason %v). Run: whatsapp-mcp pair", e.Reason))
	case *events.TemporaryBan:
		until := time.Now().Add(e.Expire)
		c.mu.Lock()
		c.banUntil = until
		c.mu.Unlock()
		// Keep it across restarts, so a relaunched daemon doesn't start sending again early.
		if err := os.WriteFile(pathIn("ban_until"), []byte(until.Format(time.RFC3339)), 0o600); err != nil {
			log.Printf("save ban time: %v", err)
		}
		c.setState("banned", e.String())
	case *events.ConnectFailure:
		c.setState("disconnected", fmt.Sprintf("connect failure: %v %s", e.Reason, e.Message))
	case *events.Message:
		c.ingest(c.db.db, e, true)
	case *events.HistorySync:
		c.ingestHistory(ctx, e)
	case *events.MarkChatAsRead:
		if e.Action.GetRead() {
			c.db.setUnread(c.canonical(ctx, e.JID).String(), 0)
		}
	case *events.JoinedGroup:
		c.db.setChatName(e.JID.String(), e.GroupName.Name, true)
	case *events.GroupInfo:
		if e.Name != nil {
			c.db.setChatName(e.JID.String(), e.Name.Name, true)
		}
	case *events.Contact, *events.PushName:
		c.mu.Lock()
		c.contactsAt = time.Time{}
		c.mu.Unlock()
	}
}

// canonical maps a JID to the form we file messages under: phone-number
// JIDs for people when the mapping is known, without device suffixes.
func (c *Core) canonical(ctx context.Context, j types.JID) types.JID {
	j = j.ToNonAD()
	if j.Server == types.HiddenUserServer {
		if pn, err := c.cli.Store.LIDs.GetPNForLID(ctx, j); err == nil && !pn.IsEmpty() {
			return pn.ToNonAD()
		}
	}
	return j
}

func skipChat(j types.JID) bool {
	return j.Server == types.BroadcastServer || j.Server == types.NewsletterServer || j.IsEmpty()
}

func (c *Core) ingest(x execer, e *events.Message, live bool) {
	ctx := context.Background()
	info := e.Info
	if skipChat(info.Chat) {
		return
	}
	chat := c.canonical(ctx, info.Chat)
	sender := info.Sender
	if sender.Server == types.HiddenUserServer && !info.SenderAlt.IsEmpty() && info.SenderAlt.Server == types.DefaultUserServer {
		sender = info.SenderAlt
	}
	sender = c.canonical(ctx, sender)
	if info.IsFromMe && c.cli.Store.ID != nil {
		sender = c.cli.Store.ID.ToNonAD()
	}
	msg := e.Message

	if pm := msg.GetProtocolMessage(); pm != nil {
		switch pm.GetType() {
		case waE2E.ProtocolMessage_REVOKE:
			c.db.markDeleted(x, chat.String(), pm.GetKey().GetID())
		case waE2E.ProtocolMessage_MESSAGE_EDIT:
			k, t, _, _ := describe(pm.GetEditedMessage())
			if k != "" {
				c.db.applyEdit(x, chat.String(), pm.GetKey().GetID(), t)
			}
		}
		return
	}
	if r := msg.GetReactionMessage(); r != nil {
		c.db.putReaction(x, chat.String(), r.GetKey().GetID(), sender.String(), r.GetText(), info.Timestamp)
		return
	}

	kind, text, mime, fname := describe(msg)
	if kind == "" {
		return
	}
	raw, _ := proto.Marshal(msg)
	row := MsgRow{
		Chat: chat.String(), ID: info.ID, Sender: sender.String(), SenderName: info.PushName,
		FromMe: info.IsFromMe, TS: info.Timestamp, Kind: kind, Text: text, Mime: mime,
		FileName: fname, QuotedID: quotedID(msg), Raw: raw,
	}
	if err := c.db.putMessage(x, row); err != nil {
		log.Printf("store message: %v", err)
	}
	waJID := info.Chat.ToNonAD().String()
	c.db.touchChat(x, chat.String(), waJID, info.IsGroup, info.Timestamp, live && !info.IsFromMe, live && info.IsFromMe)
}

func (c *Core) ingestHistory(ctx context.Context, e *events.HistorySync) {
	d := e.Data
	tx, err := c.db.db.Begin()
	if err != nil {
		log.Printf("history tx: %v", err)
		return
	}
	n := 0
	for _, conv := range d.GetConversations() {
		cj, err := types.ParseJID(conv.GetID())
		if err != nil || skipChat(cj) {
			continue
		}
		canon := c.canonical(ctx, cj)
		if name := conv.GetName(); name != "" && cj.Server == types.GroupServer {
			tx.Exec(`INSERT INTO chats (jid, name, is_group) VALUES (?,?,1) ON CONFLICT(jid) DO UPDATE SET name=excluded.name`, canon.String(), name)
		}
		for _, hm := range conv.GetMessages() {
			evt, err := c.cli.ParseWebMessage(cj, hm.GetMessage())
			if err != nil {
				continue
			}
			c.ingest(tx, evt, false)
			n++
		}
		if conv.UnreadCount != nil {
			tx.Exec(`UPDATE chats SET unread=? WHERE jid=?`, conv.GetUnreadCount(), canon.String())
		}
	}
	if err := tx.Commit(); err != nil {
		log.Printf("history commit: %v", err)
	}
	c.mu.Lock()
	c.historyChunks++
	c.lastHistory = time.Now()
	if d.GetSyncType().String() == "ON_DEMAND" {
		c.onDemandAt, c.onDemandMsgs = time.Now(), n
	}
	c.mu.Unlock()
	log.Printf("history sync (%s): %d conversations, %d messages", d.GetSyncType(), len(d.GetConversations()), n)
}

func (c *Core) refreshGroups(ctx context.Context) {
	groups, err := c.cli.GetJoinedGroups(ctx)
	if err != nil {
		log.Printf("get groups: %v", err)
		return
	}
	for _, g := range groups {
		c.db.setChatName(g.JID.String(), g.GroupName.Name, true)
	}
}

// mergeLIDs refiles anything stored under an @lid JID once WhatsApp has
// told us which phone number it belongs to.
func (c *Core) mergeLIDs(ctx context.Context) {
	for _, s := range c.db.lidJIDs() {
		j, err := types.ParseJID(s)
		if err != nil {
			continue
		}
		if pn := c.canonical(ctx, j); pn != j {
			if err := c.db.mergeJID(s, pn.String()); err != nil {
				log.Printf("merge %s -> %s: %v", s, pn, err)
			}
		}
	}
}

func (c *Core) maintenance(ctx context.Context) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if c.cli.IsConnected() {
				c.mergeLIDs(ctx)
			}
			c.drafts.expire(time.Duration(c.cfg.DraftTTLMinutes) * time.Minute)
		}
	}
}

// ---- message content helpers ----

func describe(m *waE2E.Message) (kind, text, mime, fname string) {
	if m == nil {
		return
	}
	switch {
	case m.GetConversation() != "":
		return "text", m.GetConversation(), "", ""
	case m.GetExtendedTextMessage() != nil:
		return "text", m.GetExtendedTextMessage().GetText(), "", ""
	case m.GetImageMessage() != nil:
		x := m.GetImageMessage()
		return "image", x.GetCaption(), x.GetMimetype(), ""
	case m.GetVideoMessage() != nil:
		x := m.GetVideoMessage()
		k := "video"
		if x.GetGifPlayback() {
			k = "gif"
		}
		return k, x.GetCaption(), x.GetMimetype(), ""
	case m.GetPtvMessage() != nil:
		return "video_note", "", m.GetPtvMessage().GetMimetype(), ""
	case m.GetAudioMessage() != nil:
		x := m.GetAudioMessage()
		k := "audio"
		if x.GetPTT() {
			k = "voice"
		}
		return k, "", x.GetMimetype(), ""
	case m.GetDocumentMessage() != nil:
		x := m.GetDocumentMessage()
		return "document", x.GetCaption(), x.GetMimetype(), x.GetFileName()
	case m.GetStickerMessage() != nil:
		return "sticker", "", m.GetStickerMessage().GetMimetype(), ""
	case m.GetContactMessage() != nil:
		return "contact", "Contact card: " + m.GetContactMessage().GetDisplayName(), "", ""
	case m.GetContactsArrayMessage() != nil:
		var names []string
		for _, ct := range m.GetContactsArrayMessage().GetContacts() {
			names = append(names, ct.GetDisplayName())
		}
		return "contact", "Contact cards: " + strings.Join(names, ", "), "", ""
	case m.GetLocationMessage() != nil:
		x := m.GetLocationMessage()
		return "location", fmt.Sprintf("Location: %s %s (%.6f, %.6f)", x.GetName(), x.GetAddress(), x.GetDegreesLatitude(), x.GetDegreesLongitude()), "", ""
	case m.GetLiveLocationMessage() != nil:
		x := m.GetLiveLocationMessage()
		return "location", fmt.Sprintf("Live location (%.6f, %.6f)", x.GetDegreesLatitude(), x.GetDegreesLongitude()), "", ""
	}
	for _, p := range []*waE2E.PollCreationMessage{m.GetPollCreationMessage(), m.GetPollCreationMessageV2(), m.GetPollCreationMessageV3()} {
		if p != nil {
			var opts []string
			for _, o := range p.GetOptions() {
				opts = append(opts, o.GetOptionName())
			}
			return "poll", fmt.Sprintf("Poll: %s [%s]", p.GetName(), strings.Join(opts, " / ")), "", ""
		}
	}
	if m.GetEventMessage() != nil {
		x := m.GetEventMessage()
		return "event", fmt.Sprintf("Event: %s — %s", x.GetName(), x.GetDescription()), "", ""
	}
	if m.GetCall() != nil {
		return "call", "Call", "", ""
	}
	return "", "", "", ""
}

func contextInfo(m *waE2E.Message) *waE2E.ContextInfo {
	switch {
	case m.GetExtendedTextMessage() != nil:
		return m.GetExtendedTextMessage().GetContextInfo()
	case m.GetImageMessage() != nil:
		return m.GetImageMessage().GetContextInfo()
	case m.GetVideoMessage() != nil:
		return m.GetVideoMessage().GetContextInfo()
	case m.GetAudioMessage() != nil:
		return m.GetAudioMessage().GetContextInfo()
	case m.GetDocumentMessage() != nil:
		return m.GetDocumentMessage().GetContextInfo()
	case m.GetStickerMessage() != nil:
		return m.GetStickerMessage().GetContextInfo()
	}
	return nil
}

func quotedID(m *waE2E.Message) string {
	return contextInfo(m).GetStanzaID()
}
