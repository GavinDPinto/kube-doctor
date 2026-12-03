// Command genfixtures writes the JSON fixtures used by tests and examples:
//
//	go run ./hack/genfixtures
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/GavinDPinto/kube-doctor/internal/fixtures"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	dir := filepath.Join("testdata", "scenarios")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	all := fixtures.Scenarios()
	for _, s := range all {
		b, err := fixtures.ScenarioFile(s)
		if err != nil {
			return fmt.Errorf("%s: %w", s.Name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, s.Name+".json"), b, 0o644); err != nil {
			return err
		}
	}
	b, err := fixtures.CombinedFile(all)
	if err != nil {
		return err
	}
	if err := os.MkdirAll("examples", 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join("examples", "cluster-dump.json"), b, 0o644)
}
