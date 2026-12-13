package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// Everything that another person would see goes through a draft first:
// Claude creates it, shows you the exact preview, and only sends it after
// you say yes. Drafts live in memory and expire.

type Draft struct {
	ID        string
	Kind      string // message | reaction | edit | delete
	Chat      types.JID
	ChatLabel string
	Text      string
	FilePath  string
	TargetID  string // message being replied to / reacted to / edited / deleted
	Emoji     string
	NewChat   bool
	Created   time.Time
}

type Drafts struct {
	mu sync.Mutex
	m  map[string]*Draft
}

func newDrafts() *Drafts { return &Drafts{m: map[string]*Draft{}} }

func (d *Drafts) add(x *Draft) {
	b := make([]byte, 4)
	rand.Read(b)
	x.ID = "d_" + hex.EncodeToString(b)
	x.Created = time.Now()
	d.mu.Lock()
	d.m[x.ID] = x
	d.mu.Unlock()
}

func (d *Drafts) take(id string) (*Draft, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	x, ok := d.m[id]
	delete(d.m, id)
	return x, ok
}

func (d *Drafts) drop(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.m[id]
	delete(d.m, id)
	return ok
}

func (d *Drafts) expire(ttl time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, x := range d.m {
		if time.Since(x.Created) > ttl {
			delete(d.m, id)
		}
	}
}

func textHash(s string) string {
	s = strings.Join(strings.Fields(strings.ToLower(s)), " ")
	if s == "" {
		return ""
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

func jitter(max time.Duration) time.Duration {
	n, _ := rand.Int(rand.Reader, big.NewInt(int64(max)))
	return time.Duration(n.Int64())
}

// isKnownChat is true if we've ever exchanged messages with this chat or
// it's in your address book. Cold messaging unknown numbers is the single
// biggest ban trigger, so those get their own tight daily cap.
func (c *Core) isKnownChat(ctx context.Context, j types.JID) bool {
	if j.Server == types.GroupServer || (c.cli.Store.ID != nil && j.User == c.cli.Store.ID.User) {
		return true
	}
	if c.db.countMessages(j.String()) > 0 {
		return true
	}
	ci, err := c.cli.Store.Contacts.GetContact(ctx, j)
	return err == nil && ci.Found && (ci.FullName != "" || ci.FirstName != "")
}

// preflight checks the limits that would block a send. It runs when the
// draft is made (so you hear about it early) and again right before sending.
func (c *Core) preflight(ctx context.Context, d *Draft) error {
	if c.cfg.ReadOnly {
		return fmt.Errorf("sending is turned off (read_only in config.json)")
	}
	st, detail := c.getState()
	c.mu.Lock()
	banUntil := c.banUntil
	c.mu.Unlock()
	// The state can flip back to "connected" on a reconnect while the ban
	// is still running, so check the recorded end time as well.
	if wait := time.Until(banUntil); wait > 0 {
		return fmt.Errorf("sending is disabled: WhatsApp reported a temporary ban that ends in about %s. Wait it out; do not retry", wait.Round(time.Minute))
	}
	switch st {
	case "banned":
		return fmt.Errorf("sending is disabled: WhatsApp reported a temporary ban (%s). Wait it out; do not retry", detail)
	case "logged_out":
		return fmt.Errorf("not linked to WhatsApp. Run: whatsapp-mcp pair")
	}
	now := time.Now()
	if n := c.db.sendsSince(now.Add(-time.Hour)); n >= c.cfg.MaxSendsPerHour {
		return fmt.Errorf("hourly safety limit reached (%d sends in the last hour, max %d). Try again later", n, c.cfg.MaxSendsPerHour)
	}
	if n := c.db.sendsSince(now.Add(-24 * time.Hour)); n >= c.cfg.MaxSendsPerDay {
		return fmt.Errorf("daily safety limit reached (%d sends in 24h, max %d)", n, c.cfg.MaxSendsPerDay)
	}
	if d.NewChat {
		if n := c.db.newChatsSince(now.Add(-24 * time.Hour)); n >= c.cfg.MaxNewChatsPerDay {
			return fmt.Errorf("you've already messaged %d new people today (max %d). Messaging many strangers is what gets numbers banned", n, c.cfg.MaxNewChatsPerDay)
		}
	}
	if d.Kind == "message" {
		if h := textHash(d.Text); h != "" && len(d.Text) > 20 {
			if n := c.db.sameTextRecipientsSince(h, now.Add(-time.Hour), d.Chat.String()); n >= c.cfg.MaxSameTextRecipientsPerHour {
				return fmt.Errorf("this same text already went to %d other chats in the last hour. Sending identical messages to many people looks like spam to WhatsApp; personalise it or wait", n)
			}
		}
	}
	return nil
}

func (c *Core) sendDraft(ctx context.Context, d *Draft) (string, error) {
	c.sendMu.Lock() // one send at a time, never parallel bursts
	defer c.sendMu.Unlock()

	if !c.cli.IsConnected() {
		return "", fmt.Errorf("not connected to WhatsApp right now; the draft was kept, try again shortly")
	}
	if err := c.preflight(ctx, d); err != nil {
		return "", err
	}
	// Pace sends like a human: minimum gap plus random jitter.
	gap := time.Duration(c.cfg.MinSecondsBetweenSends) * time.Second
	if wait := time.Until(c.db.lastSendTime().Add(gap)); wait > 0 {
		time.Sleep(wait + jitter(3*time.Second))
	}

	msg, err := c.buildMessage(ctx, d)
	if err != nil {
		return "", err
	}

	if c.cfg.TypingSimulation && d.Kind == "message" {
		c.cli.SendPresence(ctx, types.PresenceAvailable)
		media := types.ChatPresenceMediaText
		c.cli.SendChatPresence(ctx, d.Chat, types.ChatPresenceComposing, media)
		typing := 1500*time.Millisecond + time.Duration(len(d.Text))*40*time.Millisecond
		if typing > 7*time.Second {
			typing = 7 * time.Second
		}
		time.Sleep(typing + jitter(1500*time.Millisecond))
		c.cli.SendChatPresence(ctx, d.Chat, types.ChatPresencePaused, media)
		defer c.cli.SendPresence(context.Background(), types.PresenceUnavailable)
	}

	resp, err := c.cli.SendMessage(ctx, d.Chat, msg)
	if err != nil {
		return "", fmt.Errorf("WhatsApp rejected the send: %w", err)
	}
	c.db.logSend(d.Chat.String(), d.Kind, textHash(d.Text), d.NewChat)

	// Store our own outgoing message right away so reads see it.
	if d.Kind == "message" {
		kind, text, mime, fname := describe(msg)
		raw, _ := proto.Marshal(msg)
		c.db.putMessage(c.db.db, MsgRow{Chat: d.Chat.String(), ID: resp.ID, Sender: c.cli.Store.ID.ToNonAD().String(),
			FromMe: true, TS: resp.Timestamp, Kind: kind, Text: text, Mime: mime, FileName: fname, QuotedID: d.TargetID, Raw: raw})
		c.db.touchChat(c.db.db, d.Chat.String(), d.Chat.String(), d.Chat.Server == types.GroupServer, resp.Timestamp, false, true)
	} else if d.Kind == "edit" {
		c.db.applyEdit(c.db.db, d.Chat.String(), d.TargetID, d.Text)
	} else if d.Kind == "delete" {
		c.db.markDeleted(c.db.db, d.Chat.String(), d.TargetID)
	} else if d.Kind == "reaction" {
		c.db.putReaction(c.db.db, d.Chat.String(), d.TargetID, c.cli.Store.ID.ToNonAD().String(), d.Emoji, resp.Timestamp)
	}
	return resp.ID, nil
}

func (c *Core) targetInfo(d *Draft) (*MsgRow, *waE2E.Message, error) {
	row, raw, err := c.db.getMessage(d.Chat.String(), d.TargetID)
	if err != nil {
		return nil, nil, err
	}
	m := &waE2E.Message{}
	if len(raw) > 0 {
		proto.Unmarshal(raw, m)
	}
	return row, m, nil
}

func (c *Core) senderJID(row *MsgRow) types.JID {
	if row.FromMe {
		return c.cli.Store.ID.ToNonAD()
	}
	j, _ := types.ParseJID(row.Sender)
	return j
}

func (c *Core) buildMessage(ctx context.Context, d *Draft) (*waE2E.Message, error) {
	switch d.Kind {
	case "reaction":
		row, _, err := c.targetInfo(d)
		if err != nil {
			return nil, err
		}
		return c.cli.BuildReaction(d.Chat, c.senderJID(row), d.TargetID, d.Emoji), nil
	case "edit":
		return c.cli.BuildEdit(d.Chat, d.TargetID, &waE2E.Message{Conversation: proto.String(d.Text)}), nil
	case "delete":
		return c.cli.BuildRevoke(d.Chat, types.EmptyJID, d.TargetID), nil
	}

	var ctxInfo *waE2E.ContextInfo
	if d.TargetID != "" {
		row, quoted, err := c.targetInfo(d)
		if err != nil {
			return nil, err
		}
		ctxInfo = &waE2E.ContextInfo{
			StanzaID:      proto.String(d.TargetID),
			Participant:   proto.String(c.senderJID(row).String()),
			QuotedMessage: quoted,
		}
	}
	if d.FilePath == "" {
		if ctxInfo == nil {
			return &waE2E.Message{Conversation: proto.String(d.Text)}, nil
		}
		return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(d.Text), ContextInfo: ctxInfo}}, nil
	}

	data, err := os.ReadFile(d.FilePath)
	if err != nil {
		return nil, err
	}
	mime := detectMime(d.FilePath, data)
	switch {
	case strings.HasPrefix(mime, "image/") && mime != "image/gif" && mime != "image/svg+xml":
		up, err := c.cli.Upload(ctx, data, whatsmeow.MediaImage)
		if err != nil {
			return nil, err
		}
		return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			Caption: proto.String(d.Text), Mimetype: proto.String(mime),
			URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength,
			ContextInfo: ctxInfo,
		}}, nil
	case strings.HasPrefix(mime, "video/"):
		up, err := c.cli.Upload(ctx, data, whatsmeow.MediaVideo)
		if err != nil {
			return nil, err
		}
		return &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
			Caption: proto.String(d.Text), Mimetype: proto.String(mime),
			URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength,
			ContextInfo: ctxInfo,
		}}, nil
	case mime == "audio/ogg" || mime == "audio/ogg; codecs=opus":
		up, err := c.cli.Upload(ctx, data, whatsmeow.MediaAudio)
		if err != nil {
			return nil, err
		}
		return &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
			Mimetype: proto.String("audio/ogg; codecs=opus"), PTT: proto.Bool(true),
			URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength,
			ContextInfo: ctxInfo,
		}}, nil
	default:
		up, err := c.cli.Upload(ctx, data, whatsmeow.MediaDocument)
		if err != nil {
			return nil, err
		}
		name := filepath.Base(d.FilePath)
		return &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			Caption: proto.String(d.Text), Mimetype: proto.String(mime), FileName: &name, Title: &name,
			URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength,
			ContextInfo: ctxInfo,
		}}, nil
	}
}

func detectMime(path string, data []byte) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".pdf":
		return "application/pdf"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".mp4":
		return "video/mp4"
	}
	m := http.DetectContentType(data)
	if i := strings.Index(m, ";"); i > 0 && !strings.HasPrefix(m, "audio/ogg") {
		m = m[:i]
	}
	return m
}
