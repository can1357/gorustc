package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGeneratedFileIsCurrent regenerates the codec of package hir and
// fails if the checked-in codec_gen.go differs.
func TestGeneratedFileIsCurrent(t *testing.T) {
	dir := filepath.Join("..", "..")
	want, err := Generate(dir)
	if err != nil {
		t.Fatal(err)
	}
	have, err := os.ReadFile(filepath.Join(dir, OutputName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, have) {
		t.Fatalf("%s is stale: run `go generate` in package hir", OutputName)
	}
}

// TestUnknownFieldTypeFails checks that a field of a type the generator
// does not know is an error rather than being skipped.
func TestUnknownFieldTypeFails(t *testing.T) {
	dir := t.TempDir()
	src := `package hir

type OwnerNode interface{ isOwnerNode() }
type Item struct {
	F map[string]int
}
func (*Item) isOwnerNode() {}
type Body struct{}
type TraitCandidate struct{}
type DefinedOpaque struct{}
`
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Generate(dir)
	if err == nil || !strings.Contains(err.Error(), "unsupported field type map[string]int") {
		t.Fatalf("want an unsupported-type error, got %v", err)
	}
}
