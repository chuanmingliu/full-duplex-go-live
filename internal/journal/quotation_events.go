package journal

import (
	"path/filepath"
	"sort"

	"github.com/chuanmingliu/golive/internal/quotetrace"
)

func (s *Server) withQuotationEvents(c *Call) *Call {
	if s.cfg.DataDir == "" {
		return c
	}
	events, err := quotetrace.Read(filepath.Join(s.cfg.DataDir, "quotation-events"), c.ID, c.Session)
	if err != nil {
		s.log.Warn("reading quotation events", "err", err)
	}
	if len(events) == 0 {
		return c
	}
	out := *c
	out.Quotation = append([]QuoteStep(nil), c.Quotation...)
	out.Markers = append([]Marker(nil), c.Markers...)
	for _, e := range events {
		ts := e.At.Sub(c.StartedAt).Seconds()
		out.Quotation = append(out.Quotation, QuoteStep{TS: ts, Kind: "mcp", MCP: &e})
		out.Markers = append(out.Markers, Marker{TS: ts, Kind: "mcp", Label: "MCP · " + e.Stage + " " + e.Detail})
	}
	sort.SliceStable(out.Quotation, func(i, j int) bool { return out.Quotation[i].TS < out.Quotation[j].TS })
	sort.SliceStable(out.Markers, func(i, j int) bool { return out.Markers[i].TS < out.Markers[j].TS })
	return &out
}
