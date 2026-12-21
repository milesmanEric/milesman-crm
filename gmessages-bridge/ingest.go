// Texts read from Google's own "Messages for web" page by the Chrome extension in ./extension.
// This is a second source next to libgm: it needs no pairing, only a signed-in Messages tab in Chrome.
package main

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"time"
	"unicode"
)

// The extension's ID is fixed by the "key" in extension/manifest.json, so nothing else can post here.
const extOrigin = "chrome-extension://pnaicifabjkjbmfbdkekjjghcgjnmgdk"

// Nothing older than this is accepted (logging started Dec 13).
var ingestCutoff = time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)

type webMsg struct {
	ID       string `json:"id"`
	Conv     string `json:"conv"`  // Messages for web conversation id (from its URL)
	Title    string `json:"title"` // chat title: a contact name or a phone number
	IsGroup  bool   `json:"isGroup"`
	Dir      string `json:"dir"`    // sent | received
	Sender   string `json:"sender"` // who wrote it (for received messages)
	Text     string `json:"text"`
	HasMedia bool   `json:"hasMedia"`
	RCS      bool   `json:"rcs"`
	TS       string `json:"ts"` // RFC3339
}

type convInfo struct {
	phones []string
	convID string
}

func normText(s string, max int) string {
	var sb strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			sb.WriteRune(r)
			space = false
		} else if !space && sb.Len() > 0 {
			sb.WriteByte(' ')
			space = true
		}
	}
	out := strings.TrimSpace(sb.String())
	if r := []rune(out); len(r) > max {
		out = string(r[:max])
	}
	return out
}

// contentKey identifies a message by chat, direction, minute and text, so the same message read by libgm and by
// the extension is only logged once (their ids differ).
func contentKey(title, dir string, ts time.Time, text string) string {
	return normText(title, 80) + "|" + dir + "|" + ts.UTC().Truncate(time.Minute).Format(time.RFC3339) + "|" + normText(text, 120)
}

// index remembers an entry so later messages can reuse its phone numbers and avoid duplicates.
// Each source counts its own messages, so two genuine identical texts in one minute are both kept.
// Callers hold handleMu (or run before anything else does).
func (b *bridge) index(e logEntry) {
	if ts, err := time.Parse(time.RFC3339, e.TS); err == nil {
		k := contentKey(strings.Join(e.Names, ", "), e.Direction, ts, e.Text)
		if strings.HasPrefix(e.ID, "web:") {
			b.webContent[k]++
		} else {
			b.content[k]++
		}
	}
	if len(e.Phones) == 0 || len(e.Names) == 0 {
		return
	}
	info := convInfo{phones: e.Phones, convID: e.ConversationID}
	if !e.IsGroup && len(e.Names) == 1 {
		b.byName[normText(e.Names[0], 80)] = info
	} else if e.IsGroup {
		b.byName[normText(strings.Join(e.Names, ", "), 160)] = info
		if len(e.Names) == len(e.Phones) {
			for i, n := range e.Names {
				if k := normText(n, 80); k != "" {
					if _, ok := b.byName[k]; !ok {
						b.byName[k] = convInfo{phones: []string{e.Phones[i]}}
					}
				}
			}
		}
	}
}

func (b *bridge) loadIndex() {
	f, err := os.Open(path(logFile))
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		var e logEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			b.index(e)
		}
	}
}

// resolve finds the phone numbers (and the libgm conversation id, so notes group together) for a chat title.
func (b *bridge) resolve(title string, group bool) ([]string, string) {
	if last10(title) != "" && !strings.ContainsFunc(title, unicode.IsLetter) {
		return []string{title}, ""
	}
	if ci, ok := b.byName[normText(title, 160)]; ok {
		return ci.phones, ci.convID
	}
	if group {
		var phones []string
		for _, part := range strings.Split(title, ",") {
			part = strings.TrimSpace(part)
			if strings.EqualFold(part, "you") || part == "" {
				continue
			}
			if last10(part) != "" && !strings.ContainsFunc(part, unicode.IsLetter) {
				phones = append(phones, part)
			} else if ci, ok := b.byName[normText(part, 80)]; ok && len(ci.phones) == 1 {
				phones = append(phones, ci.phones[0])
			}
		}
		return phones, ""
	}
	return nil, ""
}

// ingest logs what the extension read. It returns the ids it is finished with (logged, duplicate or unusable),
// so the extension stops re-sending them.
func (b *bridge) ingest(msgs []webMsg) []string {
	b.lastWeb.Store(time.Now().Unix())
	done := []string{}
	if len(msgs) == 0 {
		return done
	}
	b.handleMu.Lock()
	defer b.handleMu.Unlock()
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	logged := 0
	for _, m := range msgs {
		id := "web:" + m.ID
		ts, err := time.Parse(time.RFC3339, m.TS)
		title := strings.TrimSpace(m.Title)
		if m.ID == "" || len(m.ID) > 200 || len(m.Text) > 20000 || err != nil || title == "" ||
			ts.Before(ingestCutoff) || ts.After(time.Now().Add(24*time.Hour)) ||
			(m.Dir != "sent" && m.Dir != "received") || (m.Text == "" && !m.HasMedia) {
			done = append(done, m.ID)
			continue
		}
		key := contentKey(title, m.Dir, ts, m.Text)
		if b.alreadySeen(id) {
			done = append(done, m.ID)
			continue
		}
		if b.content[key] > 0 { // libgm already logged this message
			b.content[key]--
			b.markSeen(id)
			done = append(done, m.ID)
			continue
		}
		phones, convID := b.resolve(title, m.IsGroup)
		if phones == nil {
			phones = []string{}
		}
		if convID == "" {
			convID = "web:" + m.Conv
		}
		transport := "sms"
		if m.RCS {
			transport = "rcs"
		}
		e := logEntry{
			ID: id, ConversationID: convID, Direction: m.Dir, Phones: phones, Names: []string{title},
			IsGroup: m.IsGroup, Text: m.Text, HasMedia: m.HasMedia, Transport: transport,
			TS: ts.UTC().Format(time.RFC3339),
		}
		if m.Dir == "received" {
			e.Sender = strings.TrimSpace(m.Sender)
		}
		if f == nil {
			if f, err = os.OpenFile(path(logFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err != nil {
				b.log.Err(err).Msg("cannot write log")
				return done // not acknowledged: the extension will send them again
			}
		}
		line, _ := json.Marshal(e)
		if _, err := f.Write(append(line, '\n')); err != nil {
			b.log.Err(err).Msg("cannot write log")
			return done
		}
		b.markSeen(id)
		b.webContent[key]++
		done = append(done, m.ID)
		logged++
	}
	if logged > 0 {
		b.log.Info().Int("count", logged).Msg("logged from Messages for web")
	}
	return done
}
