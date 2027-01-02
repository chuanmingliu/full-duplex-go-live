package duplex

import (
	"testing"
	"time"
)

func TestReceiptUsesRemainingHeadroom(t *testing.T) {
	for _, tc := range []struct{ spent, wait time.Duration }{{0, 80}, {440, 80}, {850, 50}, {945, 20}, {2000, 20}} {
		if got := coldReceiptGrace(tc.spent * time.Millisecond); got != tc.wait*time.Millisecond {
			t.Error(tc, got)
		}
	}
}
