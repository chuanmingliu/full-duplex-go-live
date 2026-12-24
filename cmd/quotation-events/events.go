package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"
)

func newKey() []byte { key := make([]byte, 32); _, _ = rand.Read(key); return key }
func signature(key []byte, id, stamp string, raw []byte) string {
	h := hmac.New(sha256.New, key)
	fmt.Fprintf(h, "%s.%s.", id, stamp)
	h.Write(raw)
	return "v1," + base64.StdEncoding.EncodeToString(h.Sum(nil))
}

type subscription struct {
	Name      string `json:"name"`
	ID        string `json:"id"`
	Arguments struct {
		Call string `json:"call_id"`
	} `json:"arguments"`
	Delivery struct{ Mode, URL, Secret string } `json:"delivery"`
}

func (b *bridge) register(ctx context.Context, s *scope) error {
	for _, name := range []string{ready, failed} {
		p := map[string]any{"name": name, "arguments": map[string]string{"call_id": s.id}, "delivery": map[string]string{"mode": "webhook", "url": b.local + "/callback/" + s.id, "secret": "whsec_" + base64.StdEncoding.EncodeToString(s.key)}}
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "events/subscribe", "params": p})
		code, out, err := b.post(ctx, b.local+"/mcp", raw, map[string]string{"Authorization": "Bearer " + b.token})
		var rpc struct{ Result struct{ ID string } }
		if err != nil || code != 200 || json.Unmarshal(out, &rpc) != nil || rpc.Result.ID == "" {
			return errors.New("subscription verification failed")
		}
	}
	return nil
}
func schema(names ...string) map[string]any {
	props := map[string]any{}
	for _, n := range names {
		props[n] = map[string]string{"type": "string"}
	}
	return map[string]any{"type": "object", "properties": props, "required": names, "additionalProperties": false}
}
func (b *bridge) rpc(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JSONRPC, Method string
		ID              json.RawMessage
		Params          subscription
	}
	raw, err := read(w, r)
	if err != nil || json.Unmarshal(raw, &req) != nil || req.JSONRPC != "2.0" {
		http.Error(w, "invalid RPC", 400)
		return
	}
	var result any
	switch req.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"events": map[string]any{}}, "serverInfo": map[string]string{"name": "golive-quotation-events", "version": "1"}}
	case "events/list":
		defs := []any{}
		for _, name := range []string{ready, failed} {
			defs = append(defs, map[string]any{"name": name, "description": "CRM quotation outcome", "delivery": []string{"webhook"}, "inputSchema": schema("call_id"), "payloadSchema": schema("call_id", "request_id")})
		}
		result = map[string]any{"events": defs}
	case "events/subscribe":
		p := req.Params
		b.mu.Lock()
		s := b.byID[p.Arguments.Call]
		b.mu.Unlock()
		if s == nil || (p.Name != ready && p.Name != failed) || p.Delivery.Mode != "webhook" || p.Delivery.URL != b.local+"/callback/"+s.id || p.Delivery.Secret != "whsec_"+base64.StdEncoding.EncodeToString(s.key) {
			err = errors.New("invalid call subscription")
			break
		}
		id := s.id + "/" + p.Name
		challenge := rand.Text()
		var echo struct{ Challenge string }
		var data []byte
		data, err = b.signed(r.Context(), s, id, rand.Text(), map[string]string{"type": "verification", "challenge": challenge})
		if err != nil || json.Unmarshal(data, &echo) != nil || echo.Challenge != challenge {
			err = errors.New("challenge failed")
			break
		}
		b.mu.Lock()
		s.subscriptions[p.Name] = id
		b.trace(s, "", "Subscription verified", p.Name)
		b.mu.Unlock()
		result = map[string]any{"id": id, "refreshBefore": s.expires, "cursor": nil, "truncated": false}
	case "events/unsubscribe":
		b.mu.Lock()
		for _, s := range b.byID {
			for n, id := range s.subscriptions {
				if id == req.Params.ID {
					delete(s.subscriptions, n)
				}
			}
		}
		b.mu.Unlock()
		result = map[string]any{}
	default:
		err = errors.New("unknown method")
	}
	out := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	if err != nil {
		out["error"] = map[string]any{"code": -32602, "message": err.Error()}
	} else {
		out["result"] = result
	}
	reply(w, 200, out)
}
func (b *bridge) signed(ctx context.Context, s *scope, sub, id string, event any) ([]byte, error) {
	raw, _ := json.Marshal(event)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	code, out, err := b.post(ctx, b.local+"/callback/"+s.id, raw, map[string]string{"webhook-id": id, "webhook-timestamp": ts, "webhook-signature": signature(s.key, id, ts, raw), "X-MCP-Subscription-Id": sub})
	if err != nil || code/100 != 2 {
		return nil, errors.New("signed delivery failed")
	}
	return out, nil
}

type occurrence struct {
	ID        string    `json:"eventId"`
	Name      string    `json:"name"`
	Timestamp time.Time `json:"timestamp"`
	Data      struct {
		Call    string `json:"call_id"`
		Request string `json:"request_id"`
	} `json:"data"`
}

func (b *bridge) callback(w http.ResponseWriter, r *http.Request) {
	raw, err := read(w, r)
	if err != nil {
		http.Error(w, "invalid body", 400)
		return
	}
	id, ts := r.Header.Get("webhook-id"), r.Header.Get("webhook-timestamp")
	stamp, err := strconv.ParseInt(ts, 10, 64)
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.byID[r.PathValue("id")]
	if err != nil || s == nil || time.Now().After(s.expires) || id == "" || stamp < time.Now().Unix()-300 || stamp > time.Now().Unix()+300 || !hmac.Equal([]byte(signature(s.key, id, ts, raw)), []byte(r.Header.Get("webhook-signature"))) {
		http.Error(w, "invalid signature", 401)
		return
	}
	var v struct{ Type, Challenge string }
	if json.Unmarshal(raw, &v) == nil && v.Type == "verification" && v.Challenge != "" {
		reply(w, 200, map[string]string{"challenge": v.Challenge})
		return
	}
	var e occurrence
	if json.Unmarshal(raw, &e) != nil || e.ID != id || e.Data.Call != s.id || s.subscriptions[e.Name] == "" || s.subscriptions[e.Name] != r.Header.Get("X-MCP-Subscription-Id") {
		http.Error(w, "invalid occurrence", 400)
		return
	}
	j := s.jobs[e.Data.Request]
	if j == nil || j.event != id || j.name != e.Name {
		http.Error(w, "unknown job", 404)
		return
	}
	if !j.delivered {
		b.trace(s, j.id, "Callback accepted", e.Name)
		j.delivered = true
		close(j.done)
		log.Printf("callback accepted subscription=%s request=%s name=%s", s.id, j.id, e.Name)
	}
	w.WriteHeader(204)
}
