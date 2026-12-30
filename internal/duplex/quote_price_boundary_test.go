package duplex

import "testing"

// A completed total and a cut line item have different recovery obligations.
// The estimate from inside a truncated segment never retires the price.
func TestQuotePriceAndDetailsHaveDistinctReceipts(t *testing.T) {
	const price = "总保费是4543元。"
	const detail = "其中车损险是3000元，其余是其他险种。"
	for _, partial := range []bool{false, true} {
		e, turn := freeQuote(t)
		p := speechPipe{turn: turn, e: e}
		n := p.priceBoundary(price + detail)
		if n != len(price) {
			t.Fatalf("total and breakdown grouped at byte %d", n)
		}
		completed := (price + detail)[:n]
		if partial {
			completed = ""
		}
		e.noteQuotePlayback(turn, PlaybackReport{SpokenText: price + "其中", completedText: completed}, true)
		if turn.quoteDelivery.total.pending != partial {
			t.Fatalf("cut in price=%v: %+v", partial, turn.quoteDelivery.total)
		}
		for _, s := range []string{price, "保额是4543元。保费另算。", "总价是4543.2元。另有其他费用。", "这是项目。总价4543元。", "总价是4543元，另外。"} {
			if p.priceBoundary(s) != 0 {
				t.Fatalf("split %q", s)
			}
		}
		p.readout = true
		if p.priceBoundary(price+detail) != 0 {
			t.Fatal("changed deterministic readout")
		}
		p.readout = false
		turn.Scripted = true
		if p.priceBoundary(price+detail) != 0 {
			t.Fatal("changed scripted speech")
		}
	}
}
