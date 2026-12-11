package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"go.mau.fi/whatsmeow/types"
	"golang.org/x/text/unicode/norm"
)

type contactEntry struct {
	JID     types.JID
	Name    string // best display name
	Alt     []string
	Phone   string
	IsGroup bool
	LastTS  time.Time
}

// contacts builds the searchable directory: address book contacts, people
// we only know by push name, and groups. Cached for a minute.
func (c *Core) contacts(ctx context.Context) []contactEntry {
	c.mu.Lock()
	if time.Since(c.contactsAt) < time.Minute && c.contactsCache != nil {
		out := c.contactsCache
		c.mu.Unlock()
		return out
	}
	c.mu.Unlock()

	byJID := map[types.JID]*contactEntry{}
	add := func(j types.JID, isGroup bool) *contactEntry {
		j = c.canonical(ctx, j)
		if skipChat(j) {
			return nil
		}
		e := byJID[j]
		if e == nil {
			e = &contactEntry{JID: j, IsGroup: isGroup}
			if j.Server == types.DefaultUserServer {
				e.Phone = "+" + j.User
			}
			byJID[j] = e
		}
		return e
	}
	if all, err := c.cli.Store.Contacts.GetAllContacts(ctx); err == nil {
		for j, ci := range all {
			e := add(j, false)
			if e == nil {
				continue
			}
			for _, n := range []string{ci.FullName, ci.FirstName, ci.BusinessName, ci.PushName} {
				if n != "" && !contains(e.Alt, n) {
					e.Alt = append(e.Alt, n)
				}
			}
		}
	}
	chats, _ := c.db.listChats(5000)
	for _, ch := range chats {
		j, err := types.ParseJID(ch.JID)
		if err != nil {
			continue
		}
		e := add(j, ch.IsGroup)
		if e == nil {
			continue
		}
		e.LastTS = ch.LastTS
		if ch.Name != "" && !contains(e.Alt, ch.Name) {
			e.Alt = append([]string{ch.Name}, e.Alt...)
		}
		if len(e.Alt) == 0 && !ch.IsGroup {
			if n := c.db.lastSenderName(ch.JID); n != "" {
				e.Alt = append(e.Alt, n)
			}
		}
	}
	out := make([]contactEntry, 0, len(byJID))
	for _, e := range byJID {
		if len(e.Alt) > 0 {
			e.Name = e.Alt[0]
		} else if e.Phone != "" {
			e.Name = e.Phone
		} else {
			e.Name = e.JID.User
		}
		out = append(out, *e)
	}
	c.mu.Lock()
	c.contactsCache, c.contactsAt = out, time.Now()
	c.mu.Unlock()
	return out
}

func (c *Core) displayName(ctx context.Context, jidStr string) string {
	j, err := types.ParseJID(jidStr)
	if err != nil {
		return jidStr
	}
	if c.cli.Store.ID != nil && j.User == c.cli.Store.ID.User {
		return "Me"
	}
	if j.Server == types.GroupServer {
		if ch, ok := c.db.getChat(jidStr); ok && ch.Name != "" {
			return ch.Name
		}
		return "Group " + j.User
	}
	for _, cand := range []types.JID{j, c.canonical(ctx, j)} {
		if ci, err := c.cli.Store.Contacts.GetContact(ctx, cand); err == nil && ci.Found {
			for _, n := range []string{ci.FullName, ci.FirstName, ci.BusinessName, ci.PushName} {
				if n != "" {
					return n
				}
			}
		}
	}
	if n := c.db.lastSenderName(jidStr); n != "" {
		return "~" + n
	}
	if j.Server == types.DefaultUserServer {
		return "+" + j.User
	}
	return jidStr
}

// labelFor gives "Name (+number)" for people and "Name (group)" for groups,
// so it's always obvious who a message is going to.
func (c *Core) labelFor(ctx context.Context, jidStr string) string {
	n := c.displayName(ctx, jidStr)
	j, _ := types.ParseJID(jidStr)
	switch {
	case j.Server == types.GroupServer:
		return n + " (group)"
	case j.Server == types.DefaultUserServer && n != "+"+j.User:
		return n + " (+" + j.User + ")"
	}
	return n
}

type match struct {
	contactEntry
	score int
}

func (c *Core) search(ctx context.Context, q string, limit int) []match {
	q = strings.TrimSpace(q)
	qn := fold(q)
	digits := onlyDigits(q)
	var out []match
	for _, e := range c.contacts(ctx) {
		best := 0
		for _, n := range e.Alt {
			if s := nameScore(fold(n), qn); s > best {
				best = s
			}
		}
		if len(digits) >= 4 && e.Phone != "" && strings.Contains(e.Phone, digits) {
			s := 85
			if strings.HasSuffix(e.Phone, digits) || "+"+digits == e.Phone {
				s = 95
			}
			if s > best {
				best = s
			}
		}
		if best > 0 {
			out = append(out, match{e, best})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].LastTS.After(out[j].LastTS)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func nameScore(name, q string) int {
	if q == "" || name == "" {
		return 0
	}
	switch {
	case name == q:
		return 100
	case strings.HasPrefix(name, q):
		return 80
	}
	for _, w := range strings.Fields(name) {
		if strings.HasPrefix(w, q) {
			return 70
		}
	}
	if strings.Contains(name, q) {
		return 50
	}
	// every query word is a prefix of some name word: "jo smi" -> "John Smith"
	qws := strings.Fields(q)
	if len(qws) > 1 {
		nws := strings.Fields(name)
		ok := true
		for _, qw := range qws {
			hit := false
			for _, nw := range nws {
				if strings.HasPrefix(nw, qw) {
					hit = true
					break
				}
			}
			ok = ok && hit
		}
		if ok {
			return 60
		}
	}
	return 0
}

// resolveChat turns what Claude passes (a JID, a phone number in any
// format, or a name) into exactly one chat. It refuses to guess between
// several matches.
func (c *Core) resolveChat(ctx context.Context, ref string) (types.JID, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return types.JID{}, fmt.Errorf("chat is required")
	}
	if strings.Contains(ref, "@") {
		j, err := types.ParseJID(ref)
		if err != nil {
			return j, err
		}
		return c.canonical(ctx, j), nil
	}
	d := onlyDigits(ref)
	if len(d) >= 7 && len(d) >= len(strings.Map(keepAlnum, ref))-1 {
		return types.NewJID(d, types.DefaultUserServer), nil
	}
	ms := c.search(ctx, ref, 8)
	if len(ms) == 0 {
		return types.JID{}, fmt.Errorf("no chat or contact matches %q. Try search_contacts with part of the name or number", ref)
	}
	var exact []match
	for _, m := range ms {
		if m.score == 100 {
			exact = append(exact, m)
		}
	}
	if len(exact) == 1 {
		return exact[0].JID, nil
	}
	if len(ms) == 1 {
		return ms[0].JID, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%q matches more than one chat. Pass the exact JID of the one you mean:\n", ref)
	for _, m := range ms {
		fmt.Fprintf(&b, "- %s  jid=%s\n", c.labelFor(ctx, m.JID.String()), m.JID)
	}
	return types.JID{}, fmt.Errorf("%s", b.String())
}

func fold(s string) string {
	s = norm.NFD.String(strings.ToLower(s))
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, s)
}

func onlyDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

func keepAlnum(r rune) rune {
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return r
	}
	return -1
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
