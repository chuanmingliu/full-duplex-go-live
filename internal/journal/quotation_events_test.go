package journal

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/quotetrace"
)

func TestQuotationCallbacksOnRecordingClock(t *testing.T) {
	s := &Server{cfg: Config{DataDir: t.TempDir()}}
	start := time.Now()
	c := &Call{ID: "out-example", Session: "s1", StartedAt: start, Quotation: []QuoteStep{{TS: 2, Kind: "delivered"}}}
	e := quotetrace.Event{At: start.Add(1500 * time.Millisecond), Stage: "Callback accepted", Request: "request1", Detail: "quotation.ready"}
	dir := filepath.Join(s.cfg.DataDir, "quotation-events")
	for _, session := range []string{"s1", "different"} {
		if err := quotetrace.Append(dir, c.ID, session, e); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		got := s.withQuotationEvents(c)
		if len(got.Quotation) != 2 || got.Quotation[0].TS != 1.5 || got.Quotation[0].MCP.Request != "request1" || len(got.Markers) != 1 || len(c.Markers) != 0 {
			t.Fatalf("invalid event merge: %+v", got.Quotation)
		}
	}
}
