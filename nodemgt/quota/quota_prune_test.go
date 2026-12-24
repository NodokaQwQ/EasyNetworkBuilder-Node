package quota

import "testing"

func TestLedgerPruneRemovesDeletedUsers(t *testing.T) {
	l := New()
	l.Configure("u1", 1000, 100)
	l.Configure("u2", 2000, 200)
	l.Prune(map[string]struct{}{"u1": {}})

	if l.Used("u1") != 100 || l.Room("u1") != 900 {
		t.Fatalf("active user u1 should be preserved: used=%d room=%d", l.Used("u1"), l.Room("u1"))
	}
	if snap := l.Snapshot(); len(snap) != 1 {
		t.Fatalf("deleted user u2 should be pruned from ledger, got %+v", snap)
	}
}
