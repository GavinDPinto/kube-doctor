package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestRenderKrewManifest(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	src, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", ".krew.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sums := map[string]string{}
	for _, osArch := range []string{"linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64"} {
		sums["kubectl-doctor_v1.2.3_"+osArch+".tar.gz"] = fmt.Sprintf("%064d", len(sums))
	}
	for _, osArch := range []string{"windows_amd64", "windows_arm64"} {
		sums["kubectl-doctor_v1.2.3_"+osArch+".zip"] = fmt.Sprintf("%064d", len(sums))
	}
	out, err := Render(string(src), "v1.2.3", sums)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Kind     string
		Metadata struct{ Name string }
		Spec     struct {
			Version   string
			Platforms []struct {
				URI    string
				Sha256 string
				Bin    string
			}
		}
	}
	if err := yaml.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("rendered manifest is not valid YAML: %v\n%s", err, out)
	}
	if m.Kind != "Plugin" || m.Metadata.Name != "doctor" || m.Spec.Version != "v1.2.3" || len(m.Spec.Platforms) != 6 {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	for _, p := range m.Spec.Platforms {
		base := filepath.Base(p.URI)
		if !strings.HasPrefix(p.URI, "https://github.com/GavinDPinto/kube-doctor/releases/download/v1.2.3/") || p.Sha256 != sums[base] || p.Bin == "" {
			t.Errorf("bad platform %+v", p)
		}
	}

	delete(sums, "kubectl-doctor_v1.2.3_linux_amd64.tar.gz")
	if _, err := Render(string(src), "v1.2.3", sums); err == nil {
		t.Error("expected an error for a missing checksum")
	}
}
