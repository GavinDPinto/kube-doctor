package fixtures_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/GavinDPinto/kube-doctor/internal/fixtures"
	"github.com/GavinDPinto/kube-doctor/internal/testutil"
)

// TestFixturesUpToDate fails when the JSON fixtures no longer match the
// builders. Regenerate them with: go run ./hack/genfixtures
func TestFixturesUpToDate(t *testing.T) {
	all := fixtures.Scenarios()
	for _, s := range all {
		want, err := fixtures.ScenarioFile(s)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(testutil.ScenarioPath(s.Name))
		if err != nil {
			t.Fatalf("%v (run: go run ./hack/genfixtures)", err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("testdata/scenarios/%s.json is stale; run: go run ./hack/genfixtures", s.Name)
		}
	}
	want, err := fixtures.CombinedFile(all)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(testutil.Root(), "examples", "cluster-dump.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("examples/cluster-dump.json is stale; run: go run ./hack/genfixtures")
	}
}

func TestScenarioNamesUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range fixtures.Scenarios() {
		if seen[s.Name] {
			t.Errorf("duplicate scenario %s", s.Name)
		}
		seen[s.Name] = true
		if s.Description == "" {
			t.Errorf("%s has no description", s.Name)
		}
	}
}
