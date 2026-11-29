package middle

import (
	"reflect"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

func TestPlainMemoryKeys(t *testing.T) {
	for _, c := range []struct {
		t    reflect.Type
		want bool
	}{
		{reflect.TypeFor[LayoutKey](), true},
		{reflect.TypeFor[TyInput](), true},
		{reflect.TypeFor[ty.TypingEnv](), true},
		{reflect.TypeFor[base.DefId](), true},
		{reflect.TypeFor[string](), false},
		{reflect.TypeFor[struct {
			a uint8
			b uint32
		}](), false},
		{reflect.TypeFor[struct{ a any }](), false},
	} {
		if got := plainMemory(c.t); got != c.want {
			t.Errorf("plainMemory(%v) = %v", c.t, got)
		}
	}
	if memWords[LayoutKey]() != 8 {
		t.Error("LayoutKey must use the memory hasher")
	}
}

// TestQueryNamesUnique replaces the start-up check of query names.
func TestQueryNamesUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, q := range freezeRegistry() {
		if seen[q.name] {
			t.Errorf("query %s declared twice", q.name)
		}
		seen[q.name] = true
	}
}
