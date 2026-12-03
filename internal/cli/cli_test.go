package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GavinDPinto/kube-doctor/internal/cli"
	"github.com/GavinDPinto/kube-doctor/internal/diagnose"
	"github.com/GavinDPinto/kube-doctor/internal/fixtures"
	"github.com/GavinDPinto/kube-doctor/internal/render"
	"github.com/GavinDPinto/kube-doctor/internal/testutil"
)

var update = flag.Bool("update", false, "rewrite golden files")

func run(t *testing.T, deps cli.Deps, args ...string) (string, string, int) {
	t.Helper()
	t.Setenv("KUBE_DOCTOR_NOW", fixtures.Now.Format("2006-01-02T15:04:05Z07:00"))
	var out, errb bytes.Buffer
	deps.Stdout, deps.Stderr = &out, &errb
	code := cli.Run(context.Background(), args, deps)
	return out.String(), errb.String(), code
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join(testutil.Root(), "testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run: go test ./internal/cli -update)", err)
	}
	if string(want) != got {
		t.Errorf("output differs from %s (run: go test ./internal/cli -update)\n--- got ---\n%s", name, got)
	}
}

var dump = filepath.Join(testutil.Root(), "examples", "cluster-dump.json")

func TestGoldenScan(t *testing.T) {
	for format, ext := range map[string]string{"text": "txt", "markdown": "md", "json": "json"} {
		out, stderr, code := run(t, cli.Deps{}, "scan", "--from-file", dump, "-o", format)
		if code != 0 || stderr != "" {
			t.Fatalf("%s: exit %d, stderr %q", format, code, stderr)
		}
		// Make the path in the header independent of the checkout location.
		// JSON escapes the backslashes of a Windows path, so replace that form too.
		escaped, _ := json.Marshal(dump)
		out = strings.ReplaceAll(out, string(escaped[1:len(escaped)-1]), "examples/cluster-dump.json")
		out = strings.ReplaceAll(out, dump, "examples/cluster-dump.json")
		golden(t, "scan."+ext, out)
	}
}

// TestGoldenScenarios renders every scenario on its own. These outputs are
// the sample reports shown in the README.
func TestGoldenScenarios(t *testing.T) {
	for _, s := range fixtures.Scenarios() {
		t.Run(s.Name, func(t *testing.T) {
			path := testutil.ScenarioPath(s.Name)
			out, _, code := run(t, cli.Deps{}, "scan", "--from-file", path, "-n", s.Namespace, "--color", "never")
			if code != 0 {
				t.Fatalf("exit %d", code)
			}
			out = strings.ReplaceAll(out, path, s.Name+".json")
			golden(t, filepath.Join("scenarios", s.Name+".txt"), out)
		})
	}
}

func TestGoldenExplain(t *testing.T) {
	for format, ext := range map[string]string{"text": "txt", "markdown": "md", "json": "json"} {
		out, stderr, code := run(t, cli.Deps{}, "explain", "pod", "report-generator-74c8d9f6b-9vjxd", "--from-file", dump, "-o", format)
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", format, code, stderr)
		}
		golden(t, "explain."+ext, out)
	}
}

func TestScanJSONIsValid(t *testing.T) {
	out, _, _ := run(t, cli.Deps{}, "scan", "--from-file", dump, "-o", "json")
	var r render.ScanReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.Summary.Critical == 0 || len(r.Findings) != r.Summary.Critical+r.Summary.Warning+r.Summary.Info {
		t.Fatalf("bad summary %+v for %d findings", r.Summary, len(r.Findings))
	}
	if r.Scope != "all namespaces" || r.Pods == 0 || r.Deployments == 0 {
		t.Fatalf("bad meta %+v", r.ScanMeta)
	}
}

func TestScanAgainstFakeClientset(t *testing.T) {
	deps := cli.Deps{Client: testutil.FakeClient(t, "crashloop"), Namespace: "shop"}
	out, stderr, code := run(t, deps, "scan", "-o", "json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var r render.ScanReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.Scope != "namespace shop" || r.Source != "fake clientset" || len(r.Findings) != 2 {
		t.Fatalf("unexpected report: %s", out)
	}
	ids := r.Findings[0].ID + "," + r.Findings[1].ID
	if ids != diagnose.IDDeploymentUnavailable+","+diagnose.IDCrashLoopBackOff {
		t.Fatalf("ids = %s", ids)
	}
	if r.Findings[1].Logs != "fake logs" {
		t.Errorf("logs not fetched through the clientset: %q", r.Findings[1].Logs)
	}

	// --no-logs skips fetching; the termination message is used instead.
	out, _, _ = run(t, deps, "scan", "-o", "json", "--no-logs")
	if strings.Contains(out, "fake logs") {
		t.Error("--no-logs still fetched logs")
	}

	// -A widens the scope to every namespace.
	out, _, _ = run(t, deps, "scan", "-A", "-o", "json")
	if !strings.Contains(out, `"scope": "all namespaces"`) {
		t.Error("-A did not scan all namespaces")
	}

	// -n overrides the default namespace; "default" is healthy.
	out, _, code = run(t, deps, "scan", "-n", "default", "--color", "never")
	if code != 0 || !strings.Contains(out, "no problems found") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestExplainAgainstFakeClientset(t *testing.T) {
	deps := cli.Deps{Client: testutil.FakeClient(t, "probe-liveness"), Namespace: "search"}
	out, stderr, code := run(t, deps, "explain", "pod/indexer-9f8e7d6c5-k8s2j", "-o", "markdown")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"# Pod search/indexer-9f8e7d6c5-k8s2j", "## Events", "Liveness probe keeps failing", "timeoutSeconds: 5"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestFailOn(t *testing.T) {
	healthy := testutil.ScenarioPath("healthy")
	liveness := testutil.ScenarioPath("probe-liveness")
	cases := []struct {
		file, failOn string
		want         int
	}{
		{dump, "critical", cli.ExitFindings},
		{dump, "none", 0},
		{healthy, "info", 0},
		{liveness, "warning", cli.ExitFindings},
		{liveness, "critical", 0},
	}
	for _, c := range cases {
		if _, _, code := run(t, cli.Deps{}, "scan", "--from-file", c.file, "--fail-on", c.failOn, "-o", "json"); code != c.want {
			t.Errorf("%s --fail-on %s: exit %d, want %d", filepath.Base(c.file), c.failOn, code, c.want)
		}
	}
}

func TestSeverityFilter(t *testing.T) {
	out, _, _ := run(t, cli.Deps{}, "scan", "--from-file", dump, "--severity", "warning", "-o", "json")
	var r render.ScanReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	for _, f := range r.Findings {
		if f.Severity < diagnose.SeverityWarning {
			t.Errorf("finding below threshold: %s", f.ID)
		}
	}
}

func TestErrors(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"scan", "--from-file", dump, "-o", "yaml"}, "unknown output format"},
		{[]string{"scan", "--from-file", dump, "--severity", "loud"}, "unknown severity"},
		{[]string{"scan", "--from-file", dump, "--color", "sometimes"}, "invalid --color"},
		{[]string{"scan", "--from-file", "/does/not/exist.json"}, "file not found: /does/not/exist.json"},
		{[]string{"explain", "pod", "nope", "--from-file", dump}, `pod "nope" not found`},
		{[]string{"explain", "deploy/api", "--from-file", dump}, "supports pods only"},
		{[]string{"explain", "--from-file", dump}, "usage: explain pod NAME"},
	}
	for _, c := range cases {
		_, stderr, code := run(t, cli.Deps{}, c.args...)
		if code != 1 || !strings.Contains(stderr, c.want) {
			t.Errorf("%v: exit %d, stderr %q, want %q", c.args, code, stderr, c.want)
		}
	}
}

func TestExplainPodForms(t *testing.T) {
	a, _, _ := run(t, cli.Deps{}, "explain", "pod", "postgres-0", "--from-file", dump, "--color", "never")
	b, _, _ := run(t, cli.Deps{}, "explain", "po/postgres-0", "-n", "data", "--from-file", dump, "--color", "never")
	if a == "" || a != b {
		t.Fatalf("forms differ:\n%s\n---\n%s", a, b)
	}
}

func TestColor(t *testing.T) {
	out, _, _ := run(t, cli.Deps{}, "scan", "--from-file", dump, "--color", "always")
	if !strings.Contains(out, "\x1b[") {
		t.Error("--color always produced no escape codes")
	}
	out, _, _ = run(t, cli.Deps{}, "scan", "--from-file", dump, "--color", "always", "--no-color")
	if strings.Contains(out, "\x1b[") {
		t.Error("--no-color still produced escape codes")
	}
	out, _, _ = run(t, cli.Deps{}, "scan", "--from-file", dump, "--color", "always", "-o", "markdown")
	if strings.Contains(out, "\x1b[") {
		t.Error("markdown must never be colored")
	}
}

func TestVersion(t *testing.T) {
	out, _, code := run(t, cli.Deps{}, "version")
	if code != 0 || !strings.HasPrefix(out, "kube-doctor dev") {
		t.Fatalf("exit %d: %q", code, out)
	}
}
