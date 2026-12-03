package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GavinDPinto/kube-doctor/internal/testutil"
)

// TestREADMEUpToDate fails when README.md's sample reports differ from the
// golden outputs. Fix with: go run ./hack/readmegen
func TestREADMEUpToDate(t *testing.T) {
	root := testutil.Root()
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := Generate(root, string(readme))
	if err != nil {
		t.Fatal(err)
	}
	if want != string(readme) {
		t.Error("README.md samples are stale; run: go run ./hack/readmegen")
	}
}
