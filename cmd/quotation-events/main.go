// Command quotation-events connects the call engine's async quote tool to the
// CRM through call-scoped MCP Events subscriptions on a private listener.
package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const maxBody = 4 << 20
const ready = "quotation.ready"
const failed = "quotation.failed"

type job struct {
	id, event string
	result    []byte
	status    int
	name      string
	done      chan struct{}
	delivered bool
}
type scope struct {
	call, session string
	superseded    chan struct{}
	id            string
	key           []byte
	subscriptions map[string]string
	jobs          map[string]*job
	last          *job
	lastConfig    map[string]any
	identity      string
	expires       time.Time
	init          chan struct{}
	initErr       error
}
type bridge struct {
	traceDir          string
	mu                sync.Mutex
	bySession, byID   map[string]*scope
	local, crm, token string
	http              *http.Client
}

func newBridge(local, crm, token string) *bridge {
	return &bridge{bySession: map[string]*scope{}, byID: map[string]*scope{}, local: local, crm: crm, token: token, http: &http.Client{Timeout: 110 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func reply(w http.ResponseWriter, code int, b any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(b)
}
func read(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	return io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
}
func (b *bridge) post(ctx context.Context, path string, data []byte, headers map[string]string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", path, bytes.NewReader(data))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := b.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if len(raw) > maxBody {
		return 0, nil, errors.New("response too large")
	}
	return res.StatusCode, raw, err
}
func (b *bridge) protected(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !hmac.Equal([]byte(r.Header.Get("Authorization")), []byte("Bearer "+b.token)) {
			http.Error(w, "unauthorized", 401)
			return
		}
		fn(w, r)
	}
}
func (b *bridge) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	m.HandleFunc("POST /mcp", b.protected(b.rpc))
	m.HandleFunc("POST /api/tools/quote", b.protected(b.quote))
	m.HandleFunc("POST /callback/{id}", b.callback)
	return m
}
func (b *bridge) subscribe(ctx context.Context, call, session string) (*scope, error) {
	key := call + "\x00" + session
	b.mu.Lock()
	for k, s := range b.bySession {
		if time.Now().After(s.expires) {
			delete(b.byID, s.id)
			delete(b.bySession, k)
		}
	}
	if s := b.bySession[key]; s != nil {
		b.mu.Unlock()
		select {
		case <-s.init:
			return s, s.initErr
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if len(b.bySession) >= 512 {
		b.mu.Unlock()
		return nil, errors.New("subscription capacity reached")
	}
	s := &scope{call: call, session: session, id: rand.Text(), key: newKey(), subscriptions: map[string]string{}, jobs: map[string]*job{}, expires: time.Now().Add(time.Hour), init: make(chan struct{})}
	b.bySession[key] = s
	b.byID[s.id] = s
	b.mu.Unlock()
	err := b.register(ctx, s)
	b.mu.Lock()
	s.initErr = err
	if err != nil {
		delete(b.bySession, key)
		delete(b.byID, s.id)
	}
	close(s.init)
	b.mu.Unlock()
	return s, err
}
func main() {
	addr := flag.String("addr", "127.0.0.1:18994", "private listener")
	crm := flag.String("crm", "http://127.0.0.1:8791", "pricing CRM")
	tokenFile := flag.String("token-file", "", "CRM API token file")
	traceDir := flag.String("journal-events-dir", "", "private quotation trace directory")
	flag.Parse()
	host, _, err := net.SplitHostPort(*addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("listener must be loopback")
	}
	u, err := url.Parse(*crm)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() {
		log.Fatal("CRM must be a loopback HTTP endpoint")
	}
	raw, err := os.ReadFile(*tokenFile)
	if err != nil {
		log.Fatal(err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		log.Fatal("missing token")
	}
	b := newBridge("http://"+*addr, strings.TrimRight(*crm, "/"), token)
	b.traceDir = *traceDir
	log.Print("quotation events listening on ", *addr)
	srv := &http.Server{Addr: *addr, Handler: b.routes(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
