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

func TestRiderOptionOverview(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		ok          bool
	}{
		{"options", "医保外用药这块怎么选？", true},
		{"variants", "请问医保外用药责任险有哪些档位呢？", true},
		{"mixed", "医保外用药怎么选？再帮我算个价。", false},
		{"recommendation", "医保外用药怎么选比较好？", false},
		{"changed catalog", "医保外用药怎么选？", false},
		{"no fixed tier", "医保外用药怎么选？", false},
		{"no shared tier", "医保外用药怎么选？", false},
		{"pending", "医保外用药怎么选？", false},
		{"callback", "医保外用药怎么选？", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := comparisonChoiceEngine()
			setUpRiderBase(e)
			turn := &Turn{Transcript: tc.input}
			options := e.quoteSchema().Options
			options[thirdPartyMedical] = []string{"共享保额", "40万"}
			switch tc.name {
			case "changed catalog":
				delete(options, driverMedical)
			case "no fixed tier":
				options[passengerMedical] = []string{"共享保额", "不投保"}
			case "no shared tier":
				options[thirdPartyMedical] = []string{"20万"}
			case "pending":
				e.tools.quoteRevision = &pendingQuoteRevision{}
			case "callback":
				turn.QuoteResult = true
			}
			before, version := e.memorySnapshot()
			got := e.directQuoteReply(turn)
			if (got != "") != tc.ok || turn.ackOnly {
				t.Fatalf("reply %q", got)
			}
			if tc.ok && (!strings.Contains(got, "共享保额") || !strings.Contains(got, "单独") || strings.Contains(got, "？")) {
				t.Fatal(got)
			}
			if after, v := e.memorySnapshot(); v != version || string(after) != string(before) || e.tools.async != 0 {
				t.Fatal("informational reply changed plan")
			}
		})
	}
}

func TestRiderOptionsWhileComparisonParked(t *testing.T) {
	for _, mode := range []string{"valid", "paused", "other plan", "stale", "unprepared", "pending total"} {
		t.Run(mode, func(t *testing.T) {
			e, _ := cutPreparedComparison(t)
			for _, name := range []string{thirdPartyMedical, driverMedical, passengerMedical} {
				e.quoteSchema().Options[name] = []string{"共享保额", "10万"}
			}
			d := e.tools.quoteDelivery
			switch mode {
			case "paused":
				d.status = "paused"
			case "other plan":
				d.task.Request.QuotePlanVersion++
			case "stale":
				e.tools.quoteRevisionSerial++
			case "unprepared":
				d.preparedComparison = false
			case "pending total":
				d.total.pending = true
			}
			status := d.status
			got := e.directQuoteReply(&Turn{Transcript: "医保外用药如何选？"})
			if strings.Contains(got, "共享保额") != (mode == "valid") {
				t.Fatalf("reply %q", got)
			}
			if e.tools.lastResultComplete || !e.tools.lastResultCut || d.status != status || d.sections[0].Complete {
				t.Fatal("changed playback state")
			}
			if got := e.directQuoteReply(&Turn{Transcript: "三百万那个方案总价是多少？"}); got != "" {
				t.Fatal("unverified price", got)
			}
		})
	}
}
