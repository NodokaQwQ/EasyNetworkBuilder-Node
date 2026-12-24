package runtime

import (
	"fmt"
	"testing"
)

func TestPruneAppliedOpsBoundsHistory(t *testing.T) {
	st := opLog{Applied: map[string]int{}}
	for i := 1; i <= maxAppliedOps+100; i++ {
		st.LatestSeq = i
		st.Applied[fmt.Sprintf("op-%d", i)] = i
	}
	pruneAppliedOps(&st)
	if len(st.Applied) != maxAppliedOps {
		t.Fatalf("Applied length = %d, want %d", len(st.Applied), maxAppliedOps)
	}
	if _, exists := st.Applied["op-1"]; exists {
		t.Fatal("oldest op-1 should have been pruned")
	}
	if _, exists := st.Applied[fmt.Sprintf("op-%d", maxAppliedOps+100)]; !exists {
		t.Fatal("newest op should have been retained")
	}
}
