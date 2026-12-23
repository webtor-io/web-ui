package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A length probe starts the torrent: the web server asks for them, and no
// batch command, whose enricher comes from the same makeEnricher.
func TestOnlyTheServerProbesLengths(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var set []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(f, "_test.go") && strings.Contains(string(b), "ProbeLengths") {
			set = append(set, f)
		}
	}
	if !slices.Equal(set, []string{"serve.go"}) {
		t.Errorf("ProbeLengths is set in %q, want serve.go alone", set)
	}
}
