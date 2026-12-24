package monitoring

import (
	"math"
	"testing"
)

func TestSanitizeCPUUsageAndLoad(t *testing.T) {
	if got := sanitizeCPUUsage(100.0004); got != 100 {
		t.Fatalf("sanitizeCPUUsage(100.0004) = %v, want 100", got)
	}
	if got := sanitizeCPUUsage(math.NaN()); got != 0.001 {
		t.Fatalf("sanitizeCPUUsage(NaN) = %v, want 0.001", got)
	}
	if got := sanitizeCPUUsage(math.Inf(1)); got != 0.001 {
		t.Fatalf("sanitizeCPUUsage(+Inf) = %v, want 0.001", got)
	}
	if got := sanitizeCPUUsage(-5); got != 0.001 {
		t.Fatalf("sanitizeCPUUsage(-5) = %v, want 0.001", got)
	}
	if got := sanitizeCPUUsage(42.5); got != 42.5 {
		t.Fatalf("sanitizeCPUUsage(42.5) = %v, want 42.5", got)
	}

	if got := sanitizeNonNegativeFloat(math.NaN()); got != 0 {
		t.Fatalf("sanitizeNonNegativeFloat(NaN) = %v, want 0", got)
	}
	if got := sanitizeNonNegativeFloat(math.Inf(-1)); got != 0 {
		t.Fatalf("sanitizeNonNegativeFloat(-Inf) = %v, want 0", got)
	}
	if got := sanitizeNonNegativeFloat(-1.2); got != 0 {
		t.Fatalf("sanitizeNonNegativeFloat(-1.2) = %v, want 0", got)
	}
	if got := sanitizeNonNegativeFloat(3.5); got != 3.5 {
		t.Fatalf("sanitizeNonNegativeFloat(3.5) = %v, want 3.5", got)
	}
}
