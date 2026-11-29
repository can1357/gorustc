package mirxform

import (
	"testing"

	"cmd/compile/internal/rust/consteval"
)

// GVN folds constants with the const-eval interpreter, whose queries
// (valtree_to_const_val, …) need the real providers.
func init() { consteval.Provide() }

func TestGVNGolden(t *testing.T) { runSsaGoldens(t, passGVN) }
