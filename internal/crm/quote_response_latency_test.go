package crm

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSimulatedQuoteLatencyRangeAndOptIn(t *testing.T) {
	s, err := Open(Config{Dir: t.TempDir(), SimulateQuoteLatency: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.quoteReplyDelay == nil {
		t.Fatal("latency simulation was not enabled")
	}
	for range 1000 {
		d := s.quoteReplyDelay()
		if d < 3*time.Second || d > 10*time.Second || d%time.Millisecond != 0 {
			t.Fatalf("unexpected simulated delay %v", d)
		}
	}
}

func TestSimulatedQuoteLatencyAppliesOnceToForegroundResults(t *testing.T) {
	fx, plan := readyFixture(t)
	if fx.svc.quoteReplyDelay != nil {
		t.Fatal("latency simulation enabled by default")
	}
	samples := 0
	fx.svc.quoteReplyDelay = func() time.Duration { samples++; return 0 }
	call := "out-quote-latency"
	revision := followRequest(call, plan)
	revision.Config["三者险"] = "300万"

	// Background prefetch and ready lookup must finish without sampling.
	fx.svc.Prefetch(call, revision.Vars)
	if _, err := fx.svc.DefaultQuote(context.Background(), call, nil, time.Second); err != nil {
		t.Fatal(err)
	}
	fetchReady(t, fx, call)
	if samples != 0 {
		t.Fatalf("background work sampled %d delays", samples)
	}
	post := func(request any, wantCode, wantSamples int) map[string]any {
		t.Helper()
		var result map[string]any
		before := samples
		code, body := fx.do("POST", "/api/tools/quote", request, &result)
		if code != wantCode || samples-before != wantSamples {
			t.Fatalf("code=%d delays=%d want code=%d delays=%d: %s", code, samples-before, wantCode, wantSamples, body)
		}
		return result
	}
	if defaultReply := post(QuoteRequest{Call: call}, 200, 0); defaultReply["default"] != true {
		t.Fatal(defaultReply)
	}
	if defaultReply := post(QuoteRequest{Call: call, Vars: map[string]any{"quote_plan": "standard"}}, 200, 0); defaultReply["default"] != true {
		t.Fatal(defaultReply)
	}
	fresh := post(revision, 200, 1)
	cached := post(revision, 200, 1)
	if cached["cached"] != true || cached["total"] != fresh["total"] {
		t.Fatalf("unexpected cached quote: %v", cached)
	}
	memory := copyVars(revision.Vars)
	memory["quote"] = revision.Config
	compared := post(map[string]any{"tool": "quote_total", "call": call, "memory": memory,
		"arguments": map[string]any{"configs": []map[string]any{{"三者险": "200万"}, {"三者险": "300万"}}}}, 200, 1)
	if compared["compare"] != true || len(compared["variants"].([]any)) != 2 {
		t.Fatal(compared)
	}
	need := post(map[string]any{"tool": "quote_total", "session": "no-lead", "memory": map[string]any{
		"quote_plan": "standard", "carNum": "TEST", "quote": map[string]any{"车损险": true, "座位险": true}}}, 200, 0)
	if need["status"] != "need" {
		t.Fatal(need)
	}
	post(QuoteRequest{Call: call, Vars: map[string]any{"quote_plan": "missing"}}, 400, 0)
}

func TestSimulatedQuoteLatencyEndsOnRequestCancellation(t *testing.T) {
	fx, plan := readyFixture(t)
	started := make(chan struct{})
	fx.svc.quoteReplyDelay = func() time.Duration { close(started); return time.Hour }
	body, err := json.Marshal(followRequest("cancel-latency", plan))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/tools/quote", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+fx.token())
	out := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		fx.svc.Handler().ServeHTTP(out, request)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not begin the simulated wait")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler still waiting after cancellation")
	}
	if out.Code != http.StatusRequestTimeout {
		t.Fatalf("canceled response: %d %s", out.Code, out.Body.String())
	}
}
