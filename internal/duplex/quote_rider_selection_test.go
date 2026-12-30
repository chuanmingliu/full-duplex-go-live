package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
)

func TestRetireStagedRiderSelection(t *testing.T) {
	for _, mode := range []string{
		"selected", "choice in draft", "earlier unrelated", "unfinished definition", "missing playback",
		"compound question", "independent question", "other topic", "owned", "stale", "other edit", "other revision", "intervening work",
	} {
		t.Run(mode, func(t *testing.T) {
			e, p := newLateContinuationTest(t)
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			e.tools = comparisonChoiceEngine().tools
			options := e.quoteSchema().Options
			options[driverMedical], options[passengerMedical] = []string{"共享保额"}, []string{"共享保额"}
			offer := &live.InterruptionContext{
				ItemID: "options", Request: "医保外用药这块怎么选？",
				Completed: "医保外用药分三类，三者、司机和乘客都可以选共享保额。共享保额就是共用主险的额度，不额外增加独立保额。",
				Segment:   "您想加哪一类，选哪个档位呢？",
			}
			independent := live.InterruptionContext{ItemID: "different", Request: "免赔额是什么？"}
			switch mode {
			case "choice in draft":
				offer.Request = "那医保外用药有哪些档位？"
				offer.Segment, offer.Draft = "您想给哪一类加，", "选哪个档位呢？"
			case "earlier unrelated":
				e.enqueueSpeech(independent)
			case "unfinished definition":
				offer.Completed = "医保外用药分三类，三者、司机和乘客都可以选共享保额。"
				offer.Draft, offer.Segment = offer.Segment, "共享保额就是共用主险的额度。"
			case "missing playback":
				offer.Completed = "医保外用药分三类。"
			case "compound question":
				offer.Request += "另外怎么理赔？"
			case "independent question":
				offer.Draft = "另外还需要调整座位险吗？"
			case "other topic":
				offer.Request = "司机责任险怎么选？"
			}
			choice := e.tracker.Begin("三项，都按共享保额加上。", false)
			choice.interruption = offer
			e.commitTurn(choice)
			original := e.obligations.next()
			if original == nil || original.checkpoint != *offer {
				t.Fatal("missing interrupted offer")
			}
			edit := &live.InterruptionContext{ItemID: choice.ID, Revision: choice.Revision, Request: choice.Transcript, Segment: "三项医保外用药都按共享保额加上，"}
			switch mode {
			case "owned":
				original.owner = &Turn{ID: "retry"}
			case "other edit":
				edit.ItemID = "other"
			case "other revision":
				edit.Revision++
			case "intervening work":
				e.enqueueSpeech(independent)
			}
			p.turn = e.tracker.Begin("然后重新报个总价。", false)
			p.turn.interruption = edit
			e.commitTurn(p.turn)
			call := revisionCall(splitSharedArgs)
			call.ID = "stage"
			p.calls = []provider.ToolCall{call}
			before, v := e.memorySnapshot()
			_, out := e.prepareQuoteRevision(p.turn, call)
			rev := e.tools.quoteRevision
			if rev == nil || !strings.Contains(out, quoteRevisionSaved) || len(e.obligations.stack) < 2 {
				t.Fatal(out)
			}
			if mode == "stale" {
				out = revisionReply("awaiting_confirmation", clarifyQuoteReply, rev)
			}
			p.outputs = map[string]string{call.ID: out}
			e.retireCoveredEdit(p)
			want := ""
			switch mode {
			case "selected", "choice in draft":
				if e.obligations.pending() {
					t.Fatal("already answered selection would be asked again")
				}
				want = "三者、司机和乘客的医保外用药都按共享保额。还有其他保障要调整吗？"
			case "earlier unrelated":
				if len(e.obligations.stack) != 1 || e.obligations.stack[0].checkpoint != independent {
					t.Fatal("wrong obligation retired")
				}
			default:
				if len(e.obligations.stack) == 0 || e.obligations.stack[0] != original {
					t.Fatal("unfinished answer discarded")
				}
			}
			if got := e.quotePromptReply(p); got != want {
				t.Fatalf("prompt %q want %q", got, want)
			}
			if after, w := e.memorySnapshot(); v != w || string(before) != string(after) || e.tools.quoteRevision != rev || e.tools.confirmedRevision != "" || len(e.tools.tasks) != 0 {
				t.Fatal("changed or submitted the quote")
			}
			if mode == "selected" {
				confirm := revisionCall(confirmationArgs(rev.ID, "confirm"))
				if _, msg := e.prepareQuoteRevision(p.turn, confirm); !strings.Contains(msg, "awaiting_confirmation") {
					t.Fatal("same-turn consent")
				}
				if _, msg := e.prepareQuoteRevision(&Turn{ID: "later", Transcript: "不用了，就按这个算。"}, confirm); msg != "" || e.tools.confirmedRevision != rev.ID {
					t.Fatal("lost later confirmation")
				}
			}
		})
	}
}
