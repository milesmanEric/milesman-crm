// Prototype: log Google Messages (SMS + RCS, sent AND received) to a local JSONL file.
//
// Pairs with the phone exactly like https://messages.google.com/web ("Messages for web"),
// using the open-source libgm library from mautrix-gmessages. Every message is appended to messages.jsonl
// next to this program; the CRM in this PC's browser reads client texts from a loopback-only endpoint (serve.go).
//
//	gmessages-bridge pair   - show a QR code; scan it in Google Messages > Device pairing
//	gmessages-bridge relink - pair again with the Google login already saved in session.json (emoji tap only)
//	gmessages-bridge run    - stay connected and append every sent/received text to messages.jsonl
//	gmessages-bridge backfill [N] - append the last N messages (default 50) of every recent chat
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mdp/qrterminal/v3"
	"github.com/rs/zerolog"
	"go.mau.fi/util/exhttp"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
)

const (
	sessionFile = "session.json" // SECRET: whoever has this can read your texts. Never commit/share it.
	logFile     = "messages.jsonl"
	seenFile    = "seen-ids.txt"
	cookieFile  = "cookies.txt" // temporary: deleted right after `pair-google` reads it
	runLogFile  = "bridge.log"  // status only, never message text
	catchUp     = 30            // messages per recent chat re-checked after a restart or an outage
)

var dataDir string

// name=value, preceded by start of text, a separator or a quote (so SID doesn't match inside HSID).
var cookiePair = regexp.MustCompile(`(?:^|[;:\s'"])([A-Za-z0-9_-]+)=([^;\s'"\\^]+)`)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	exe, _ := os.Executable()
	dataDir = os.Getenv("GMB_DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Dir(exe)
		if strings.Contains(dataDir, os.TempDir()) { // `go run`
			dataDir, _ = os.Getwd()
		}
	}
	var out io.Writer = zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: "15:04:05"}
	if os.Args[1] == "run" {
		if st, err := os.Stat(path(runLogFile)); err == nil && st.Size() > 5<<20 {
			_ = os.Remove(path(runLogFile))
		}
		if f, err := os.OpenFile(path(runLogFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			out = zerolog.MultiLevelWriter(zerolog.ConsoleWriter{Out: f, NoColor: true, TimeFormat: time.DateTime}, out)
		}
	}
	logger := zerolog.New(out).Level(zerolog.InfoLevel).With().Timestamp().Logger()
	if os.Getenv("GMB_DEBUG") != "" {
		logger = logger.Level(zerolog.DebugLevel)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch os.Args[1] {
	case "pair":
		pair(ctx, logger)
	case "pair-google":
		pairGoogle(ctx, logger)
	case "relink":
		relink(ctx, logger)
	case "run":
		run(ctx, logger, 0)
	case "backfill":
		n := 50
		if len(os.Args) > 2 {
			fmt.Sscanf(os.Args[2], "%d", &n)
		}
		run(ctx, logger, n)
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gmessages-bridge pair | pair-google | relink | run | backfill [N]")
	os.Exit(2)
}

func path(name string) string { return filepath.Join(dataDir, name) }

// ---------------------------------------------------------------- pairing

func pair(ctx context.Context, logger zerolog.Logger) {
	paired := make(chan *gmproto.PairedData, 1)
	cli := libgm.NewClient(libgm.NewAuthData(), nil, logger, exhttp.ClientSettings{})
	cli.SetEventHandler(func(evt any) {})
	cb := func(d *gmproto.PairedData) { paired <- d }
	cli.PairCallback.Store(&cb)
	if err := cli.FetchConfig(ctx); err != nil {
		fatal("fetch config", err)
	}
	bg, cancel := context.WithCancel(ctx)
	defer cancel()
	qr, err := cli.StartLogin(bg)
	if err != nil {
		fatal("start login", err)
	}
	show := func(data string) {
		fmt.Println("\nOn your phone: Google Messages > profile picture > Device pairing > QR code scanner, then scan:")
		qrterminal.GenerateHalfBlock(data, qrterminal.L, os.Stdout)
		fmt.Println("(The code refreshes every 30s. Ctrl+C to cancel.)")
	}
	show(qr)
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for attempts := 0; ; {
		select {
		case <-paired:
			time.Sleep(2 * time.Second) // let the phone store the pairing before anyone reconnects
			b, err := json.MarshalIndent(cli.AuthData, "", "  ")
			if err != nil {
				fatal("serialise session", err)
			}
			if err := os.WriteFile(path(sessionFile), b, 0o600); err != nil {
				fatal("write session", err)
			}
			cli.Disconnect()
			fmt.Println("Paired. Session saved to", path(sessionFile), "- now run: gmessages-bridge run")
			return
		case <-tick.C:
			attempts++
			if attempts > 10 {
				fatal("pairing", fmt.Errorf("timed out"))
			}
			q, err := cli.RefreshPhoneRelay()
			if err != nil {
				fatal("refresh QR", err)
			}
			show(q)
		case <-ctx.Done():
			return
		}
	}
}

// pairGoogle pairs through the signed-in Google account (the method newer phones offer instead of a QR
// scanner). It needs the browser's Cookie header for messages.google.com saved in cookies.txt. The file is
// deleted as soon as it has been read, and only the six or seven cookies libgm needs are kept in session.json.
func pairGoogle(ctx context.Context, logger zerolog.Logger) {
	raw, err := os.ReadFile(path(cookieFile))
	if err != nil {
		fatal("cannot read "+cookieFile+" (see README: 'Google-account pairing')", err)
	}
	_ = os.Remove(path(cookieFile))
	want := map[string]bool{"SID": true, "HSID": true, "OSID": true, "SSID": true, "APISID": true,
		"SAPISID": true, "__Secure-1PSIDTS": true}
	cookies := map[string]string{}
	// Accepts a bare Cookie header or a whole "Copy as cURL" paste: pick the wanted name=value pairs out of it.
	for _, m := range cookiePair.FindAllStringSubmatch(string(raw), -1) {
		if want[m[1]] {
			cookies[m[1]] = m[2]
		}
	}
	for _, need := range []string{"SID", "HSID", "OSID", "SSID", "APISID", "SAPISID"} {
		if cookies[need] == "" {
			fatal("cookies", fmt.Errorf("missing %s - copy the Cookie header of a request to messages.google.com", need))
		}
	}
	ad := libgm.NewAuthData()
	ad.Cookies = cookies
	gaiaPair(ctx, logger, ad)
}

// relink replaces a pairing the phone dropped, reusing the saved Google cookies so nothing has to be copied
// from a browser. If Google no longer accepts them, `pair-google` is the way back.
func relink(ctx context.Context, logger zerolog.Logger) {
	raw, err := os.ReadFile(path(sessionFile))
	if err != nil {
		fatal("no saved session - use `pair-google`", err)
	}
	old := libgm.NewAuthData()
	if err := json.Unmarshal(raw, old); err != nil {
		fatal("parse session", err)
	}
	if len(old.Cookies) == 0 {
		fatal("relink", fmt.Errorf("no saved Google login - use `pair-google`"))
	}
	gaiaPair(ctx, logger, old.CopyForRepair())
}

func gaiaPair(ctx context.Context, logger zerolog.Logger, ad *libgm.AuthData) {
	cli := libgm.NewClient(ad, nil, logger, exhttp.ClientSettings{})
	cli.SetEventHandler(func(evt any) {})
	if err := cli.FetchConfig(ctx); err != nil {
		fatal("fetch config (are the cookies expired? sign in again and recopy)", err)
	}
	bg, cancel := context.WithCancel(ctx)
	defer cancel()
	emoji, sess, err := cli.StartGaiaPairing(ctx, bg)
	if err != nil {
		fatal("start Google pairing", err)
	}
	fmt.Printf("\nGoogle Messages on your phone should now ask to confirm a pairing.\nPick this emoji on the phone:   %s\n\n", emoji)
	if _, err := cli.FinishGaiaPairing(ctx, sess); err != nil {
		fatal("finish Google pairing", err)
	}
	time.Sleep(2 * time.Second)
	out, err := json.MarshalIndent(cli.AuthData, "", "  ")
	if err != nil {
		fatal("serialise session", err)
	}
	if err := os.WriteFile(path(sessionFile), out, 0o600); err != nil {
		fatal("write session", err)
	}
	cli.Disconnect()
	fmt.Println("Paired. Session saved - now run: .\\gmessages-bridge.exe run")
}

// ---------------------------------------------------------------- run

type logEntry struct {
	ID             string   `json:"id"`
	ConversationID string   `json:"conversationId"`
	Direction      string   `json:"direction"` // "sent" | "received"
	Phones         []string `json:"phones"`    // the other side(s), as Google Messages reports them
	Names          []string `json:"names"`
	IsGroup        bool     `json:"isGroup"`
	Text           string   `json:"text"`
	HasMedia       bool     `json:"hasMedia"`
	Transport      string   `json:"transport"` // sms | mms | rcs | unknown
	TS             string   `json:"ts"`        // RFC3339
	Backfill       bool     `json:"backfill,omitempty"`
	Sender         string   `json:"sender,omitempty"` // who wrote a received message (matters in group chats)
}

type bridge struct {
	cli        *libgm.Client
	log        zerolog.Logger
	mu         sync.Mutex
	seen       map[string]bool
	content    map[string]int      // libgm-logged messages by content, to spot the same text read from the web page
	webContent map[string]int      // and the other way round
	byName     map[string]convInfo // chat name -> phone numbers, learned from what libgm logged
	lastWeb    atomic.Int64        // unix time the Chrome extension last checked in
	convs      map[string]*gmproto.Conversation
	queue      chan *libgm.WrappedMessage
	handleMu   sync.Mutex      // one message at a time: live events and catch-up both log
	dead       atomic.Bool     // signed out: keep serving what was logged, and say so
	catch      chan struct{}   // asks for a catch-up pass
	signedOut  func(err error) // the session is gone
}

func run(ctx context.Context, logger zerolog.Logger, backfill int) {
	raw, err := os.ReadFile(path(sessionFile))
	if err != nil {
		fatal("no session - run `pair` first", err)
	}
	auth := libgm.NewAuthData()
	if err := json.Unmarshal(raw, auth); err != nil {
		fatal("parse session", err)
	}
	// Taking the port first also stops a second copy from fighting over the same session.
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		fatal("is the bridge already running?", err)
	}
	b := &bridge{log: logger, seen: map[string]bool{}, content: map[string]int{}, webContent: map[string]int{},
		byName: map[string]convInfo{}, convs: map[string]*gmproto.Conversation{},
		queue: make(chan *libgm.WrappedMessage, 1024), catch: make(chan struct{}, 1)}
	b.signedOut = func(cause error) {
		if b.dead.CompareAndSwap(false, true) {
			logger.Error().Err(cause).Msg("SIGNED OUT - nothing more will be logged until you pair again (README: Google-account pairing)")
			go b.cli.Disconnect()
		}
	}
	b.loadSeen()
	b.loadIndex()
	b.cli = libgm.NewClient(auth, nil, logger.With().Str("component", "libgm").Logger(), exhttp.ClientSettings{})
	b.cli.SetEventHandler(b.onEvent)
	srv := &http.Server{Handler: b.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	if err := b.cli.Connect(ctx); err != nil {
		b.signedOut(err)
	} else {
		logger.Info().Msg("Connected. Waiting for texts (Ctrl+C to stop)")
	}
	go b.worker(ctx)
	if backfill <= 0 {
		backfill = catchUp
	}
	go b.catchUpLoop(ctx, backfill)
	b.wantCatchUp()
	const every = time.Minute
	tick := time.NewTicker(every)
	defer tick.Stop()
	last, saved := time.Now(), time.Now()
	for done := false; !done; {
		select {
		case <-tick.C:
			now := time.Now().Round(0) // wall clock, so time spent asleep counts
			if now.Sub(last.Round(0)) > 5*every {
				logger.Info().Msg("PC was asleep - catching up")
				b.wantCatchUp()
			}
			last = now
			if time.Since(saved) > 10*time.Minute && !b.dead.Load() { // keep rotated cookies/tokens
				b.saveSession(auth)
				saved = time.Now()
			}
		case <-ctx.Done():
			done = true
		}
	}
	logger.Info().Msg("Stopping")
	if !b.dead.Load() {
		b.cli.Disconnect()
		b.saveSession(auth)
	}
}

func (b *bridge) wantCatchUp() {
	select {
	case b.catch <- struct{}{}:
	default:
	}
}

func (b *bridge) catchUpLoop(ctx context.Context, first int) {
	n := first
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.catch:
		}
		select { // let the connection settle
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		if b.dead.Load() {
			continue
		}
		if err := b.loadConversations(ctx); err != nil {
			b.log.Err(err).Msg("could not list conversations")
			continue
		}
		b.doBackfill(ctx, n)
		n = catchUp
	}
}

// onEvent must return quickly: just queue work.
func (b *bridge) onEvent(evt any) {
	switch e := evt.(type) {
	case *libgm.WrappedMessage:
		select {
		case b.queue <- e:
		default:
			b.log.Warn().Msg("queue full, dropping message event")
		}
	case *gmproto.Conversation:
		b.mu.Lock()
		b.convs[e.ConversationID] = e
		b.mu.Unlock()
	case *events.ListenFatalError:
		b.signedOut(e.Error)
	case *events.ListenTemporaryError:
		b.log.Warn().Err(e.Error).Msg("temporary connection error, retrying")
	case *events.ListenRecovered:
		b.log.Info().Msg("connection recovered")
		b.wantCatchUp()
	case *events.PhoneNotResponding:
		b.log.Warn().Msg("phone not responding (is it online?)")
	case *events.PhoneRespondingAgain:
		b.log.Info().Msg("phone responding again")
		b.wantCatchUp()
	case *events.GaiaLoggedOut:
		b.signedOut(fmt.Errorf("logged out of the Google account"))
	}
}

func (b *bridge) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-b.queue:
			b.handle(ctx, m.Message, m.IsOld, false)
		}
	}
}

func (b *bridge) loadConversations(ctx context.Context) error {
	resp, err := b.cli.ListConversations(ctx, &gmproto.ListConversationsRequest{
		Count: 100, Folder: gmproto.ListConversationsRequest_INBOX})
	if err != nil {
		return err
	}
	b.mu.Lock()
	for _, c := range resp.GetConversations() {
		b.convs[c.ConversationID] = c
	}
	b.mu.Unlock()
	b.log.Info().Int("conversations", len(resp.GetConversations())).Msg("loaded conversation list")
	return nil
}

func (b *bridge) doBackfill(ctx context.Context, n int) {
	b.mu.Lock()
	ids := make([]string, 0, len(b.convs))
	for id := range b.convs {
		ids = append(ids, id)
	}
	b.mu.Unlock()
	total := 0
	for _, id := range ids {
		resp, err := b.cli.FetchMessages(ctx, id, int64(n), nil)
		if err != nil {
			b.log.Warn().Err(err).Str("conv", id).Msg("backfill fetch failed")
			continue
		}
		msgs := resp.GetMessages()
		for i := len(msgs) - 1; i >= 0; i-- { // oldest first
			if b.handle(ctx, msgs[i], true, true) {
				total++
			}
		}
	}
	b.log.Info().Int("logged", total).Msg("backfill done")
}

func (b *bridge) conversation(ctx context.Context, id string) *gmproto.Conversation {
	b.mu.Lock()
	c := b.convs[id]
	b.mu.Unlock()
	if c != nil && len(c.Participants) > 0 {
		return c
	}
	c, err := b.cli.GetConversation(ctx, id)
	if err != nil {
		b.log.Warn().Err(err).Str("conv", id).Msg("could not fetch conversation")
		return nil
	}
	b.mu.Lock()
	b.convs[id] = c
	b.mu.Unlock()
	return c
}

// handle logs one message if it is final and new. Returns true when logged.
func (b *bridge) handle(ctx context.Context, m *gmproto.Message, isOld, backfill bool) bool {
	if m == nil {
		return false
	}
	b.handleMu.Lock()
	defer b.handleMu.Unlock()
	var direction string
	switch st := m.GetMessageStatus().GetStatus(); st {
	case gmproto.MessageStatusType_OUTGOING_COMPLETE, gmproto.MessageStatusType_OUTGOING_DELIVERED,
		gmproto.MessageStatusType_OUTGOING_DISPLAYED:
		direction = "sent"
	case gmproto.MessageStatusType_INCOMING_COMPLETE, gmproto.MessageStatusType_INCOMING_DELIVERED,
		gmproto.MessageStatusType_INCOMING_DISPLAYED:
		direction = "received"
	default:
		return false // sending / draft / failed / deleted / download pending...
	}
	if m.MessageID == "" || b.alreadySeen(m.MessageID) {
		return false
	}
	var text []string
	hasMedia := false
	for _, info := range m.GetMessageInfo() {
		switch d := info.GetData().(type) {
		case *gmproto.MessageInfo_MessageContent:
			if t := d.MessageContent.GetContent(); t != "" {
				text = append(text, t)
			}
		case *gmproto.MessageInfo_MediaContent:
			hasMedia = true
		case *gmproto.MessageInfo_LocationContent:
			hasMedia = true
			text = append(text, "[location]")
		}
	}
	if len(text) == 0 && !hasMedia {
		return false // reaction/status-only update
	}
	conv := b.conversation(ctx, m.ConversationID)
	e := logEntry{
		ID: m.MessageID, ConversationID: m.ConversationID, Direction: direction,
		Text: strings.Join(text, "\n"), HasMedia: hasMedia, Backfill: backfill,
		TS: time.UnixMicro(m.Timestamp).UTC().Format(time.RFC3339), Transport: transport(m.Type),
	}
	if conv != nil {
		e.IsGroup = conv.IsGroupChat
		for _, p := range conv.Participants {
			if p.IsMe {
				continue
			}
			if n := p.GetID().GetNumber(); n != "" {
				e.Phones = append(e.Phones, n)
			} else if p.FormattedNumber != "" {
				e.Phones = append(e.Phones, p.FormattedNumber)
			}
			e.Names = append(e.Names, p.FullName)
		}
		if len(e.Phones) == 0 && direction == "received" {
			if n := m.GetSenderParticipant().GetID().GetNumber(); n != "" {
				e.Phones = []string{n}
			}
		}
	}
	if direction == "received" {
		sp := m.GetSenderParticipant()
		if sp == nil && conv != nil {
			for _, p := range conv.Participants {
				if p.GetID().GetParticipantID() == m.ParticipantID {
					sp = p
				}
			}
		}
		for _, v := range []string{sp.GetFullName(), sp.GetFirstName(), sp.GetID().GetNumber()} {
			if v != "" {
				e.Sender = v
				break
			}
		}
	}
	if ts, err := time.Parse(time.RFC3339, e.TS); err == nil {
		if k := contentKey(strings.Join(e.Names, ", "), direction, ts, e.Text); b.webContent[k] > 0 {
			b.webContent[k]-- // the Chrome extension already logged this one
			b.markSeen(m.MessageID)
			return false
		}
	}
	line, _ := json.Marshal(e)
	f, err := os.OpenFile(path(logFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		b.log.Err(err).Msg("cannot write log")
		return false
	}
	f.Write(append(line, '\n'))
	f.Close()
	b.index(e)
	b.markSeen(m.MessageID)
	if !backfill {
		b.log.Info().Str("dir", direction).Bool("old", isOld).Msg("logged")
	}
	return true
}

func transport(t int64) string {
	switch t {
	case 1:
		return "sms"
	case 2, 3:
		return "mms"
	case 4:
		return "rcs" // libgm marks this "rcs?"; verify in real data
	}
	return "unknown"
}

func (b *bridge) loadSeen() {
	raw, _ := os.ReadFile(path(seenFile))
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			b.seen[l] = true
		}
	}
}
func (b *bridge) alreadySeen(id string) bool { b.mu.Lock(); defer b.mu.Unlock(); return b.seen[id] }
func (b *bridge) markSeen(id string) {
	b.mu.Lock()
	b.seen[id] = true
	b.mu.Unlock()
	if f, err := os.OpenFile(path(seenFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.WriteString(id + "\n")
		f.Close()
	}
}

// Keep refreshed auth tokens (the session rotates them) so the next start still works.
func (b *bridge) saveSession(auth *libgm.AuthData) {
	if out, err := json.MarshalIndent(auth, "", "  "); err == nil {
		_ = os.WriteFile(path(sessionFile), out, 0o600)
	}
}

func fatal(what string, err error) {
	fmt.Fprintf(os.Stderr, "error: %s: %v\n", what, err)
	// The background build has no console, so leave the reason where it can be read.
	if f, ferr := os.OpenFile(path(runLogFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); ferr == nil {
		fmt.Fprintf(f, "%s error: %s: %v\n", time.Now().Format(time.DateTime), what, err)
		f.Close()
	}
	os.Exit(1)
}
