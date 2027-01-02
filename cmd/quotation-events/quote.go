package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/chuanmingliu/golive/internal/quotetrace"
	"github.com/chuanmingliu/golive/internal/tools"
)

// The CRM owns normalization, coverage limits, premium lines and comparison
// formatting. Expand an incremental comparison into its native batch shape.
func (b *bridge) quote(w http.ResponseWriter, r *http.Request) {
	raw, err := read(w, r)
	var req tools.Request
	var args map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &req) != nil || json.Unmarshal(req.Arguments, &args) != nil || args == nil || req.Session == "" {
		http.Error(w, "invalid quotation envelope", 400)
		return
	}
	s, err := b.subscribe(r.Context(), req.Call, req.Session)
	if err != nil {
		http.Error(w, "quotation subscription unavailable", 503)
		return
	}
	var cfg map[string]any
	var options []map[string]any
	_ = json.Unmarshal(args["config"], &cfg)
	_ = json.Unmarshal(args["configs"], &options)
	identity, _ := json.Marshal([]any{req.MemoryVersion, req.Memory, req.QuotePlanVersion, req.QuoteBaseDefault, args["vars"]})
	digest := sha256.Sum256(identity)
	b.mu.Lock()
	var dependency *job
	if len(options) == 1 && len(cfg) == 0 && s.last != nil && s.identity == string(digest[:]) {
		dependency = s.last
		args["configs"], _ = json.Marshal([]map[string]any{s.lastConfig, options[0]})
		req.Arguments, _ = json.Marshal(args)
		raw, _ = json.Marshal(req)
	}
	for id, old := range s.jobs {
		if old.delivered && old != s.last {
			delete(s.jobs, id)
		}
	}
	if len(s.jobs) >= 64 {
		b.mu.Unlock()
		http.Error(w, "quotation capacity reached", 503)
		return
	}
	j := &job{id: rand.Text(), event: rand.Text(), done: make(chan struct{})}
	if s.superseded != nil {
		close(s.superseded)
	}
	superseded := make(chan struct{})
	s.superseded = superseded
	s.jobs[j.id] = j
	if len(options) == 0 && len(cfg) > 0 {
		s.last = j
		s.lastConfig = cfg
		s.identity = string(digest[:])
	} else {
		s.last = nil
		s.lastConfig = nil
	}
	b.mu.Unlock()
	mode := "single"
	if len(options) > 0 {
		mode = "comparison"
	}
	b.trace(s, j.id, "Pricing requested", mode)
	if dependency != nil {
		b.trace(s, j.id, "Waiting for both callbacks", dependency.id)
	}
	go b.price(s, j, raw)
	for _, pending := range []*job{dependency, j} {
		if pending == nil {
			continue
		}
		select {
		case <-superseded:
			b.trace(s, j.id, "Request superseded", "")
			http.Error(w, "quotation superseded", http.StatusConflict)
			return
		case <-r.Context().Done():
			return
		case <-pending.done:
		}
		if pending.status/100 != 2 {
			j = pending
			break
		}
	}
	w.Header().Set("Content-Type", "application/json")
	b.trace(s, j.id, "Tool result released", http.StatusText(j.status))
	w.WriteHeader(j.status)
	_, _ = w.Write(j.result)
}

func (b *bridge) price(s *scope, j *job, raw []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 105*time.Second)
	defer cancel()
	code, result, err := b.post(ctx, b.crm+"/api/tools/quote", raw, map[string]string{"Authorization": "Bearer " + b.token})
	if err != nil || !json.Valid(result) {
		code = 502
		result = []byte(`{"error":"pricing service unavailable"}`)
	}
	name := ready
	if code/100 != 2 {
		name = failed
	}
	b.mu.Lock()
	j.status = code
	j.result = result
	j.name = name
	sub := s.subscriptions[name]
	b.mu.Unlock()
	e := occurrence{ID: j.event, Name: name, Timestamp: time.Now().UTC()}
	e.Data.Call = s.id
	e.Data.Request = j.id
	b.trace(s, j.id, "Event published", name)
	for attempt := 0; attempt < 3; attempt++ {
		delivery, stop := context.WithTimeout(context.Background(), 2*time.Second)
		_, err = b.signed(delivery, s, sub, j.event, e)
		stop()
		if err == nil {
			return
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !j.delivered {
		j.status = 502
		j.result = []byte(`{"error":"quotation callback unavailable"}`)
		j.delivered = true
		close(j.done)
		b.trace(s, j.id, "Callback delivery failed", name)
		log.Printf("callback failed request=%s", j.id)
	}
}

func (b *bridge) trace(s *scope, request, stage, detail string) {
	err := quotetrace.Append(b.traceDir, s.call, s.session, quotetrace.Event{At: time.Now().UTC(), Stage: stage, Scope: s.id, Request: request, Detail: detail})
	if err != nil {
		log.Printf("quotation journal write failed: %v", err)
	}
}
