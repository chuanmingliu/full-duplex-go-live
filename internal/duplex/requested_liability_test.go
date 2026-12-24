package duplex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/provider"
)

func TestSpokenLiabilityComparison(t *testing.T) {
	opts := []string{"200万", "300万", "400万"}
	tool := provider.ToolCall{Name: "quote_total", Arguments: `{"configs":[{"三者险":"200万"},{"三者险":"300万"},{"三者险":"400万"}]}`}
	var request liabilityRequest
	request.hear("三者险，两百万、三百万、五百万，这三个各多少钱？", opts)
	check := func(want []string) {
		c, err := request.constrain(tool, opts)
		if err != nil {
			t.Fatal(err)
		}
		var args struct{ Configs []map[string]string }
		if err = json.Unmarshal([]byte(c.Arguments), &args); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, cfg := range args.Configs {
			got = append(got, cfg["三者险"])
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("priced %v, want %v", got, want)
		}
	}
	check(opts[:2])
	request.hear("四百万是最高的吗？", opts)
	check(opts[:2])
	request.hear("那把四百万也加上", opts)
	check(opts)
	request.hear("三者险只算五百万", opts)
	if _, err := request.constrain(tool, opts); err == nil {
		t.Fatal("priced an unavailable-only request")
	}
}
func TestCallerFloorBoundToDialReceipt(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "dials.jsonl")
	if err := os.WriteFile(ledger, []byte("{\"call\":\"a\",\"run\":\"sim-test\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if floorForCall(ledger, "b") != "" {
		t.Fatal("real call inherited simulator floor")
	}
	p := floorForCall(ledger, "a")
	if p != filepath.Join(dir, "caller-floors", "sim-test") {
		t.Fatal(p)
	}
	var f simCallerFloor
	f.path.Store(&p)
	if f.active() {
		t.Fatal("held before customer speech")
	}
	if err := os.Mkdir(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("item-1"), 0600); err != nil {
		t.Fatal(err)
	}
	if !f.active() {
		t.Fatal("missing customer floor")
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if f.active() {
		t.Fatal("held after end of turn")
	}
}

func TestSimCallerFloorHoldsPlaybackUntilRelease(t *testing.T) {
	var held atomic.Bool
	held.Store(true)
	checked := make(chan struct{}, 1)
	output := make(chan string, 1)
	p := NewPlayer(PlayerConfig{Rate: 16000, ChunkMS: 20, CallerFloor: func() bool {
		select {
		case checked <- struct{}{}:
		default:
		}
		return held.Load()
	}}, func(id string, _ []byte, _ time.Time) { output <- id })
	var gen Generation
	go p.Run(&gen)
	defer p.Close()
	p.Enqueue(Segment{Kind: SegBegin, Gen: gen.Current(), TurnID: "quote", Text: "三百万"})
	p.Enqueue(Segment{Kind: SegAudio, Gen: gen.Current(), TurnID: "quote", PCM: make([]byte, 640)})
	select {
	case <-checked:
	case <-time.After(time.Second):
		t.Fatal("player did not consult the floor")
	}
	select {
	case <-output:
		t.Fatal("quote escaped across caller's pause")
	case <-time.After(25 * time.Millisecond):
	}
	held.Store(false)
	select {
	case id := <-output:
		if id != "quote" {
			t.Fatal(id)
		}
	case <-time.After(time.Second):
		t.Fatal("pending audio never resumed")
	}
}

func TestSpokenPremiumIsNotAnotherLimit(t *testing.T) {
	options := []string{"200万", "300万"}
	for _, text := range []string{"三百万整单是，一万零五百四十一。", "三者三百万保费是1万多，对吗？", "那三者险两百万和三百万，整单保费是一万吗？"} {
		var r liabilityRequest
		r.hear("三者险三百万", options)
		r.hear(text, options)
		if r.restricted || len(r.tiers) == 0 || r.tiers[len(r.tiers)-1] != "300万" {
			t.Fatalf("%s: %+v", text, r)
		}
	}
	var r liabilityRequest
	r.hear("三者险一万能买吗？", options)
	if !r.restricted {
		t.Fatal("ignored an explicit unsupported tier")
	}
}

func TestSpokenLimitExcludesPartialYuanAmount(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"小翠？那我选三百万那档，就按一万零五百四十一元。", []string{"300万"}},
		{"三者险400万，就按1万 2536 元。", []string{"400万"}},
		{"一万两千块是三者险两百万那档吗？", []string{"200万"}},
		{"三者险一万元能选吗？", []string{"1万"}},
		{"三者三百万元和五百万元各多少钱？", []string{"300万", "500万"}},
		{"比较三者险三百万、四百万。", []string{"300万", "400万"}},
	} {
		var got []string
		for _, pos := range spokenLimits(tc.text) {
			got = append(got, canonicalLiabilityAmount(tc.text[pos[0]:pos[1]]))
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestPremiumAfterComparisonDoesNotTriggerUnsupportedLimit(t *testing.T) {
	options := []string{"200万", "300万", "400万"}
	var r liabilityRequest
	r.hear("比较三者险三百万和四百万。", options)
	r.hear("小翠？那我选三百万那档，就按一万零五百四十一元。", options)
	if r.restricted || !reflect.DeepEqual(r.tiers, []string{"300万"}) {
		t.Fatalf("failed to isolate the chosen tier from its premium: %+v", r)
	}
	r.hear("三者险三百万元和五百万元，一万零五百四十一元。", options)
	if !r.restricted || !reflect.DeepEqual(r.tiers, []string{"300万", "500万"}) {
		t.Fatalf("lost a real unsupported tier or included the premium: %+v", r)
	}
}

func TestComparisonWithPremiumKeepsDecisionBoundary(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"我选四百万那档，就按1万2356元。", "400万"},
		{"我选两百万，保费是9786块钱。", "200万"},
		{"不选三百万，就按一万零五百元。", ""},
		{"选三百万吗，就按一万零五百元？", ""},
		{"选三百万，就按一万零五百元？", ""},
		{"选三百万，就按四百万元。", ""},
		{"选三百万，就按一万零五百元，其他怎么选？", ""},
	} {
		if got := spokenComparisonChoice(tc.text); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.text, got, tc.want)
		}
	}
}
