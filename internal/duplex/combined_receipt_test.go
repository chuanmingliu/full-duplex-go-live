package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
)

func TestCompletedComparisonHandlesUnpunctuatedLastClause(t *testing.T) {
	for _, tc := range []struct {
		spoken  string
		missing bool
	}{
		{"车损险保自己车，三者险保别人", false},
		{"车损险保自己车，三者险保别人。", false},
		{"车损险保自己车，三者险", true},
		{"车损险保自己车。", true},
	} {
		o := &speechObligation{checkpoint: live.InterruptionContext{Request: "车损险和三者险有什么区别？"}, comparison: [2]string{"车损险管自己车，", "三者险管别人。"}}
		if got := o.missingSide(tc.spoken); got != tc.missing {
			t.Errorf("%q: missing=%v", tc.spoken, got)
		}
	}
}
