package metrics

import (
	"testing"

	"cosmossdk.io/math"
)

// TestFloatNil checks that a nil amount from the node gives 0, and not a
// panic in BigInt. The node can leave an amount field out.
func TestFloatNil(t *testing.T) {
	if got := Float(math.Int{}); got != 0 {
		t.Fatalf("Float(nil) = %v, want 0", got)
	}
	if got := Float(math.NewInt(7)); got != 7 {
		t.Fatalf("Float(7) = %v, want 7", got)
	}
}
