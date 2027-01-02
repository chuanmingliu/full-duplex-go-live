package minimax

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/gorilla/websocket"
)

func TestReconnectHandshakeRefusal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		wait   time.Duration
	}{
		{"rate", 1002, 15 * time.Second},
		{"account", 1008, 10 * time.Minute},
		{"transport", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dials atomic.Int32
			normal := (&fakeT2A{}).handler()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// Only the first reconnect fails. A transport drop has no refusal frame.
				if dials.Add(1) != 2 {
					normal(w, r)
					return
				}
				var up websocket.Upgrader
				conn, err := up.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				if tc.status != 0 {
					_ = conn.WriteJSON(map[string]any{"event": "task_failed", "base_resp": map[string]int{"status_code": tc.status}})
				}
			}))
			defer srv.Close()
			c := poolClient("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/v1/t2a_v2", "key-a", "key-b")
			ctx := provider.WithLane(context.Background(), 1)
			s, err := c.Open(ctx, provider.TTSOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			st := s.(*stream)
			st.dropConn()
			before := time.Now()
			err = st.Prewarm(ctx)
			if err == nil {
				t.Fatal("expected a failed reconnect")
			}
			if c.AccountResting(0) {
				t.Fatal("unrelated account was rested")
			}
			if tc.status != 0 {
				var refusalErr *refusal
				if !errors.As(err, &refusalErr) || refusalErr.status != tc.status {
					t.Fatalf("lost refusal: %v", err)
				}
				if !c.rests.resting(1, before.Add(tc.wait-time.Second)) || c.rests.resting(1, time.Now().Add(tc.wait)) {
					t.Fatalf("wrong cooldown for %d", tc.status)
				}
				if _, err := st.Synthesize(ctx, "下一句。"); err == nil || dials.Load() != 2 {
					t.Fatalf("synthesis redialled during cooldown: err=%v dials=%d", err, dials.Load())
				}
				c.rests.set(1, time.Now().Add(-time.Second))
			} else if c.AccountResting(1) {
				t.Fatal("transport error blocked the account")
			}
			if err := st.Prewarm(ctx); err != nil || dials.Load() != 3 {
				t.Fatalf("eligible account did not recover: err=%v dials=%d", err, dials.Load())
			}
		})
	}
}
