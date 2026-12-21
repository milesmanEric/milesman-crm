// Local-only endpoint the CRM (open in this PC's browser) reads client texts from.
package main

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	listenAddr = "127.0.0.1:47615" // loopback only: nothing off this PC can reach it
	crmOrigin  = "https://milesmaneric.github.io"
)

type textsRequest struct {
	Phones []string `json:"phones"` // client numbers; only messages involving one of them are returned
	Names  []string `json:"names"`  // client names, for chats the Chrome extension could only name, not number
	Since  string   `json:"since"`  // RFC3339; older messages are never returned
}

func last10(s string) string {
	d := make([]byte, 0, len(s))
	for _, c := range []byte(s) {
		if c >= '0' && c <= '9' {
			d = append(d, c)
		}
	}
	if len(d) < 10 { // short codes and partial numbers never match a client
		return ""
	}
	return string(d[len(d)-10:])
}

// matching returns logged messages at or after since that involve one of the given numbers.
func (b *bridge) matching(phones, names []string, since time.Time) ([]logEntry, error) {
	want := map[string]bool{}
	for _, p := range phones {
		if k := last10(p); k != "" {
			want[k] = true
		}
	}
	wantName := map[string]bool{}
	for _, n := range names {
		if k := normText(n, 80); k != "" {
			wantName[k] = true
		}
	}
	out := []logEntry{}
	b.handleMu.Lock() // don't read a half-written line
	defer b.handleMu.Unlock()
	f, err := os.Open(path(logFile))
	if os.IsNotExist(err) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		var e logEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if ts, err := time.Parse(time.RFC3339, e.TS); err != nil || ts.Before(since) {
			continue
		}
		matched := false
		for _, p := range e.Phones {
			if want[last10(p)] {
				matched = true
				break
			}
		}
		// A one-to-one chat with no known number: match on the contact's name instead.
		if !matched && len(e.Phones) == 0 && !e.IsGroup && len(e.Names) == 1 && wantName[normText(e.Names[0], 80)] {
			matched = true
		}
		if matched {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

// handler only answers the CRM: the Host check stops DNS-rebinding, the Origin check stops other web pages.
func (b *bridge) handler() http.Handler {
	allowed := map[string]bool{crmOrigin: true, extOrigin: true}
	crm := map[string]bool{crmOrigin: true}
	if o := os.Getenv("GMB_EXTRA_ORIGIN"); o != "" { // for testing a local copy of the CRM
		allowed[o] = true
		crm[o] = true
	}
	originOf := func(r *http.Request) string { return strings.TrimSuffix(r.Header.Get("Origin"), "/") }
	// browserFresh: the Chrome extension has checked in recently, so texts are still being captured.
	browserFresh := func() bool {
		t := b.lastWeb.Load()
		return t != 0 && time.Since(time.Unix(t, 0)) < 5*time.Minute
	}
	signedOut := func() bool { return b.dead.Load() && !browserFresh() }
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"signedOut": signedOut(), "browserLogger": browserFresh()})
	})
	mux.HandleFunc("POST /v1/ingest", func(w http.ResponseWriter, r *http.Request) {
		if originOf(r) != extOrigin {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req struct {
			Messages []webMsg `json:"messages"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		reply(w, map[string]any{"accepted": b.ingest(req.Messages)})
	})
	mux.HandleFunc("POST /v1/texts", func(w http.ResponseWriter, r *http.Request) {
		if !crm[originOf(r)] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req textsRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		since, err := time.Parse(time.RFC3339, req.Since)
		if err != nil {
			http.Error(w, "since must be RFC3339", http.StatusBadRequest)
			return
		}
		msgs, err := b.matching(req.Phones, req.Names, since)
		if err != nil {
			b.log.Err(err).Msg("cannot read log")
			http.Error(w, "cannot read log", http.StatusInternalServerError)
			return
		}
		reply(w, map[string]any{"signedOut": signedOut(), "browserLogger": browserFresh(), "messages": msgs})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, port, _ := net.SplitHostPort(listenAddr)
		origin := r.Header.Get("Origin")
		if (r.Host != listenAddr && r.Host != "localhost:"+port) || !allowed[strings.TrimSuffix(origin, "/")] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Vary", "Origin")
		if r.Method == http.MethodOptions {
			h.Set("Access-Control-Allow-Methods", "GET, POST")
			h.Set("Access-Control-Allow-Headers", "Content-Type")
			h.Set("Access-Control-Allow-Private-Network", "true")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
