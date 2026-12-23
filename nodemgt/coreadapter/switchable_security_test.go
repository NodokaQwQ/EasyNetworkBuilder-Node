package coreadapter

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type stubCore struct{}

func (stubCore) Name() string                               { return "xray" }
func (stubCore) Version() string                            { return "test" }
func (stubCore) Linked() bool                               { return true }
func (stubCore) LiveInbounds() bool                         { return false }
func (stubCore) Start(context.Context, []InboundSpec) error { return nil }
func (stubCore) Stop() error                                { return nil }
func (stubCore) ApplyUsers([]UserSpec) error                { return nil }
func (stubCore) ClearUserIPs(string)                        {}
func (stubCore) CloseUserSessions(string) error             { return nil }
func (stubCore) Presence() []Presence                       { return nil }
func (stubCore) TakeSnapshots() []Snapshot                  { return nil }
func (stubCore) AcknowledgeUsage()                          {}

func TestSwitchableNullCarryAndZeroPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	sw, err := NewSwitchable(stubCore{}, path)
	if err != nil {
		t.Fatalf("NewSwitchable(null) error = %v", err)
	}
	// Must not panic or create zero entries for unknown users.
	if got := sw.AcknowledgeUsageItem("unknown-user", 100); got != 0 {
		t.Fatalf("AcknowledgeUsageItem(unknown) = %d, want 0", got)
	}
	if len(sw.carry) != 0 {
		t.Fatalf("carry map polluted with unknown user: %#v", sw.carry)
	}

	// Seed usage and acknowledge completely; zero entry must be deleted.
	sw.carry["u1"] = 50
	if got := sw.AcknowledgeUsageItem("u1", 50); got != 50 {
		t.Fatalf("AcknowledgeUsageItem(u1) = %d, want 50", got)
	}
	if _, exists := sw.carry["u1"]; exists {
		t.Fatalf("expected u1 to be pruned from carry map, got %#v", sw.carry)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var persisted map[string]int64
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if len(persisted) != 0 {
		t.Fatalf("expected empty persisted carry map, got %#v", persisted)
	}
}
