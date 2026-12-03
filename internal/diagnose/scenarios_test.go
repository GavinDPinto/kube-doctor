package diagnose_test

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	"github.com/GavinDPinto/kube-doctor/internal/cluster"
	"github.com/GavinDPinto/kube-doctor/internal/diagnose"
	"github.com/GavinDPinto/kube-doctor/internal/fixtures"
	"github.com/GavinDPinto/kube-doctor/internal/testutil"
)

// expectation describes one finding a scenario must produce.
type expectation struct {
	id       string
	severity diagnose.Severity
	resource string // "pod/<name>" or "deployment/<name>" (prefix match on name)
	// contains lists substrings that must appear somewhere in the finding.
	contains []string
}

var scenarioExpectations = map[string][]expectation{
	"crashloop": {
		{diagnose.IDCrashLoopBackOff, diagnose.SeverityCritical, "pod/api-7d4b9c6f5-", []string{"exit code 1", "cannot reach a service it depends on", "connection refused", "--previous"}},
		{diagnose.IDDeploymentUnavailable, diagnose.SeverityCritical, "deployment/api", []string{"0 of 2", "CrashLoopBackOff"}},
	},
	"imagepull-badtag": {
		{diagnose.IDImagePullBadTag, diagnose.SeverityCritical, "pod/worker-", []string{`tag "v2.31"`, "ghcr.io/acme/worker", "crane ls", "kubectl -n batch set image deployment/worker worker=ghcr.io/acme/worker:<existing-tag>"}},
	},
	"imagepull-private": {
		{diagnose.IDImagePullAuth, diagnose.SeverityCritical, "pod/ledger-", []string{"no imagePullSecrets", "401 Unauthorized", "create secret docker-registry regcred --docker-server=registry.acme.io", "imagePullSecrets:", "- name: regcred"}},
	},
	"imagepull-missing-secret": {
		{diagnose.IDImagePullMissingSecret, diagnose.SeverityCritical, "pod/invoicer-", []string{`"regcred-billing"`, "namespace billing", "create secret docker-registry regcred-billing"}},
	},
	"oomkilled": {
		{diagnose.IDOOMKilled, diagnose.SeverityCritical, "pod/report-generator-", []string{"256Mi memory limit", "Memory request: 128Mi, limit: 256Mi", "--limits=memory=384Mi", "memory: 384Mi"}},
		{diagnose.IDDeploymentUnavailable, diagnose.SeverityCritical, "deployment/report-generator", nil},
	},
	"pending-resources": {
		{diagnose.IDPendingResources, diagnose.SeverityCritical, "pod/trainer-", []string{"cpu 6 and memory 24Gi", "gpu-1 (nvidia.com/gpu=present:NoSchedule)", "Node worker-1: insufficient cpu: pod requests 6, node has ", "cpu: 3"}},
	},
	"pending-taints": {
		{diagnose.IDPendingTaints, diagnose.SeverityCritical, "pod/cuda-train-", []string{"nvidia.com/gpu=present:NoSchedule", "only node that matches", "key: nvidia.com/gpu", "value: present", "effect: NoSchedule"}},
	},
	"pending-nodeselector": {
		{diagnose.IDPendingNodeSelector, diagnose.SeverityCritical, "pod/redis-", []string{"disktype=sdd", `Nodes do have disktype="ssd"`, "nodeSelector:"}},
	},
	"pending-affinity": {
		{diagnose.IDPendingAffinity, diagnose.SeverityCritical, "pod/eu-reporting-", []string{"topology.kubernetes.io/zone In (eu-west-1d)", "preferredDuringScheduling", "nodeSelectorTerms"}},
	},
	"pending-pvc": {
		{diagnose.IDPendingUnboundPVC, diagnose.SeverityCritical, "pod/postgres-0", []string{`StorageClass "fast-ssd"`, "ProvisioningFailed", "storageClassName: <existing-class>", "storage: 50Gi"}},
	},
	"probe-readiness": {
		{diagnose.IDReadinessProbe, diagnose.SeverityCritical, "pod/catalog-", []string{"checks port 8080, but the container listens on 3000", "port: 3000", "readinessProbe:"}},
		{diagnose.IDDeploymentUnavailable, diagnose.SeverityCritical, "deployment/catalog", nil},
	},
	"probe-liveness": {
		{diagnose.IDLivenessProbe, diagnose.SeverityWarning, "pod/indexer-", []string{"9 restarts", "timeoutSeconds=1", "timeoutSeconds: 5", "no startupProbe", "failed liveness probe"}},
	},
	"configmap-key": {
		{diagnose.IDConfigMissingConfigMapKey, diagnose.SeverityCritical, "pod/orders-api-", []string{`no key "DATABASE_URL"`, `"DATABASE_URI"`, "env var DATABASE_URL", "key: DATABASE_URI", "patch configmap orders-config"}},
	},
	"secret-missing": {
		{diagnose.IDConfigMissingSecret, diagnose.SeverityCritical, "pod/notifier-", []string{`Secret "smtp-credentials" does not exist`, `named "smtp-credential"`, "SMTP_PASSWORD", "password: \"<value>\""}},
	},
	"rollout-stuck": {
		{diagnose.IDRolloutStuck, diagnose.SeverityCritical, "deployment/checkout", []string{"revision 8", "ProgressDeadlineExceeded", "3 available", "rollout undo deployment/checkout", "checkout-7f6d5c4b3-m4x7p [new]"}},
		{diagnose.IDReadinessProbe, diagnose.SeverityWarning, "pod/checkout-7f6d5c4b3-", []string{"statuscode: 503", "HTTP 5xx"}},
	},
	"healthy": {},
}

func findingText(f diagnose.Finding) string {
	return strings.Join([]string{f.Title, f.RootCause, strings.Join(f.Evidence, "\n"), f.Logs, f.Fix.Summary, strings.Join(f.Fix.Commands, "\n"), f.Fix.YAML}, "\n")
}

func resourceKey(f diagnose.Finding) string {
	return strings.ToLower(f.Resource.Kind) + "/" + f.Resource.Name
}

func checkExpectations(t *testing.T, findings []diagnose.Finding, want []expectation) {
	t.Helper()
	var got []string
	for _, f := range findings {
		got = append(got, f.ID+" "+resourceKey(f))
	}
	if len(findings) != len(want) {
		t.Fatalf("got %d findings, want %d:\n  %s", len(findings), len(want), strings.Join(got, "\n  "))
	}
	for _, w := range want {
		var match *diagnose.Finding
		for i := range findings {
			if findings[i].ID == w.id && strings.HasPrefix(resourceKey(findings[i]), w.resource) {
				match = &findings[i]
			}
		}
		if match == nil {
			t.Errorf("missing finding %s on %s; got:\n  %s", w.id, w.resource, strings.Join(got, "\n  "))
			continue
		}
		if match.Severity != w.severity {
			t.Errorf("%s: severity %s, want %s", w.id, match.Severity, w.severity)
		}
		text := findingText(*match)
		for _, c := range w.contains {
			if !strings.Contains(text, c) {
				t.Errorf("%s: finding does not mention %q\n---\n%s", w.id, c, text)
			}
		}
	}
	for _, f := range findings {
		if f.Title == "" || f.RootCause == "" || f.Fix.Summary == "" || len(f.Evidence) == 0 {
			t.Errorf("%s on %s is incomplete: %+v", f.ID, resourceKey(f), f)
		}
	}
}

func TestEveryFixtureHasExpectations(t *testing.T) {
	names := testutil.ScenarioNames(t)
	for _, n := range names {
		if _, ok := scenarioExpectations[n]; !ok {
			t.Errorf("fixture %s has no expectations", n)
		}
	}
	for n := range scenarioExpectations {
		found := false
		for _, m := range names {
			found = found || m == n
		}
		if !found {
			t.Errorf("expectations for %s but no fixture", n)
		}
	}
}

// TestScenariosOffline diagnoses each fixture as a --from-file dump.
func TestScenariosOffline(t *testing.T) {
	for name, want := range scenarioExpectations {
		t.Run(name, func(t *testing.T) {
			snap := testutil.LoadScenario(t, name)
			findings := diagnose.Scan(context.Background(), snap, diagnose.Options{Now: fixtures.Now})
			checkExpectations(t, findings, want)
		})
	}
}

// TestScenariosFakeClientset loads each fixture into client-go's fake
// clientset and diagnoses it through the live code path.
func TestScenariosFakeClientset(t *testing.T) {
	for name, want := range scenarioExpectations {
		t.Run(name, func(t *testing.T) {
			client := testutil.FakeClient(t, name)
			snap, err := cluster.Load(context.Background(), client, "")
			if err != nil {
				t.Fatal(err)
			}
			if snap.Offline {
				t.Fatal("live snapshot marked offline")
			}
			findings := diagnose.Scan(context.Background(), snap, diagnose.Options{
				Now:  fixtures.Now,
				Logs: cluster.ClientLogs{Client: client},
			})
			checkExpectations(t, findings, want)
		})
	}
}

// TestScenariosNamespaced checks that a namespaced live scan still sees node
// usage from other namespaces.
func TestScenariosNamespaced(t *testing.T) {
	client := testutil.FakeClient(t, "pending-resources")
	snap, err := cluster.Load(context.Background(), client, "ml")
	if err != nil {
		t.Fatal(err)
	}
	findings := diagnose.Scan(context.Background(), snap, diagnose.Options{Namespace: "ml", Now: fixtures.Now})
	checkExpectations(t, findings, scenarioExpectations["pending-resources"])

	// The "default" namespace has no problems.
	snap, err = cluster.Load(context.Background(), client, "default")
	if err != nil {
		t.Fatal(err)
	}
	if f := diagnose.Scan(context.Background(), snap, diagnose.Options{Namespace: "default", Now: fixtures.Now}); len(f) != 0 {
		t.Fatalf("expected no findings in default, got %v", f)
	}
}

func TestCombinedDump(t *testing.T) {
	snap, err := cluster.LoadFile(testutil.Root() + "/examples/cluster-dump.json")
	if err != nil {
		t.Fatal(err)
	}
	findings := diagnose.Scan(context.Background(), snap, diagnose.Options{Now: fixtures.Now})
	var want []expectation
	for _, e := range scenarioExpectations {
		want = append(want, e...)
	}
	checkExpectations(t, findings, want)
	// Most severe first.
	if !sort.SliceIsSorted(findings, func(i, j int) bool { return findings[i].Severity > findings[j].Severity }) {
		t.Error("findings are not sorted by severity")
	}
}

func TestCrashLoopGroupsReplicas(t *testing.T) {
	snap := testutil.LoadScenario(t, "crashloop")
	for _, f := range diagnose.Scan(context.Background(), snap, diagnose.Options{Now: fixtures.Now}) {
		if f.ID == diagnose.IDCrashLoopBackOff {
			if len(f.AlsoAffects) != 1 || f.Owner != "Deployment/api" {
				t.Fatalf("want one grouped replica owned by Deployment/api, got %v owner %q", f.AlsoAffects, f.Owner)
			}
			if !strings.Contains(f.Logs, "FATAL exiting: database unavailable") {
				t.Errorf("offline logs should come from the termination message, got %q", f.Logs)
			}
			return
		}
	}
	t.Fatal("no CrashLoopBackOff finding")
}

func TestCrashLoopFetchesLogsFromFakeClientset(t *testing.T) {
	client := testutil.FakeClient(t, "crashloop")
	snap, err := cluster.Load(context.Background(), client, "shop")
	if err != nil {
		t.Fatal(err)
	}
	findings := diagnose.Scan(context.Background(), snap, diagnose.Options{Namespace: "shop", Now: fixtures.Now, Logs: cluster.ClientLogs{Client: client}})
	for _, f := range findings {
		if f.ID == diagnose.IDCrashLoopBackOff {
			// The fake clientset's log endpoint always returns "fake logs".
			if f.Logs != "fake logs" {
				t.Fatalf("Logs = %q, want the fake clientset's log body", f.Logs)
			}
			return
		}
	}
	t.Fatal("no CrashLoopBackOff finding")
}

type stubLogs struct {
	logs string
	err  error
	// calls records "container/previous" for each call.
	calls []string
}

func (s *stubLogs) Logs(_ context.Context, _, _, container string, previous bool, tail int64) (string, error) {
	s.calls = append(s.calls, container+"/"+map[bool]string{true: "previous", false: "current"}[previous])
	return s.logs, s.err
}

func TestCrashLoopLogHints(t *testing.T) {
	cases := []struct {
		logs, want, fix string
	}{
		{"panic: runtime error: invalid memory address or nil pointer dereference\ngoroutine 1 [running]:", "unhandled error", "stack trace"},
		{"exec /app/server: exec format error", "different CPU architecture", "buildx"},
		{"Error: EACCES: permission denied, open '/data/cache.db'", "not allowed to read, write or execute", "fsGroup"},
		{"listen tcp :8080: bind: address already in use", "already taken", "different port"},
		{"KeyError: 'DATABASE_URL'", "required setting", "env"},
		{"java.lang.OutOfMemoryError: Java heap space", "ran out of memory", "MaxRAMPercentage"},
	}
	snap := testutil.LoadScenario(t, "crashloop")
	// Remove the termination message so only fetched logs are used.
	for i := range snap.Pods {
		for j := range snap.Pods[i].Status.ContainerStatuses {
			if t := snap.Pods[i].Status.ContainerStatuses[j].LastTerminationState.Terminated; t != nil {
				t.Message = ""
			}
		}
	}
	snap.Offline = false
	for _, c := range cases {
		stub := &stubLogs{logs: c.logs}
		findings := diagnose.Scan(context.Background(), snap, diagnose.Options{Namespace: "shop", Now: fixtures.Now, Logs: stub})
		var f *diagnose.Finding
		for i := range findings {
			if findings[i].ID == diagnose.IDCrashLoopBackOff {
				f = &findings[i]
			}
		}
		if f == nil {
			t.Fatal("no CrashLoopBackOff finding")
		}
		if !strings.Contains(f.RootCause, c.want) || !strings.Contains(f.Fix.Summary, c.fix) {
			t.Errorf("logs %q: cause %q / fix %q, want %q / %q", c.logs, f.RootCause, f.Fix.Summary, c.want, c.fix)
		}
		if f.Logs != c.logs {
			t.Errorf("Logs = %q", f.Logs)
		}
		if len(stub.calls) == 0 || stub.calls[0] != "api/previous" {
			t.Errorf("expected logs of the previous (crashed) run first, got %v", stub.calls)
		}
	}
}

func TestCrashLoopLogFetchFailureFallsBack(t *testing.T) {
	snap := testutil.LoadScenario(t, "crashloop")
	snap.Offline = false
	stub := &stubLogs{err: errors.New("forbidden")}
	findings := diagnose.Scan(context.Background(), snap, diagnose.Options{Namespace: "shop", Now: fixtures.Now, Logs: stub})
	for _, f := range findings {
		if f.ID == diagnose.IDCrashLoopBackOff {
			if !strings.Contains(strings.Join(f.Evidence, "\n"), "Could not fetch logs: forbidden") {
				t.Errorf("evidence should mention the log error: %v", f.Evidence)
			}
			if len(stub.calls) < 2 || stub.calls[1] != "api/current" {
				t.Errorf("expected a retry with current logs, got %v", stub.calls)
			}
			return
		}
	}
	t.Fatal("no CrashLoopBackOff finding")
}

func TestOOMKilledUsesMetrics(t *testing.T) {
	client := testutil.FakeClient(t, "oomkilled")
	pm := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{Name: "report-generator-74c8d9f6b-9vjxd", Namespace: "analytics"},
		Containers: []metricsv1beta1.ContainerMetrics{{Name: "generator", Usage: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("241Mi"), corev1.ResourceCPU: resource.MustParse("180m"),
		}}},
	}
	usage := cluster.MetricsUsage{Client: testutil.FakeMetrics(t, pm)}
	snap, err := cluster.Load(context.Background(), client, "analytics")
	if err != nil {
		t.Fatal(err)
	}
	findings := diagnose.Scan(context.Background(), snap, diagnose.Options{Namespace: "analytics", Now: fixtures.Now, Usage: usage})
	for _, f := range findings {
		if f.ID == diagnose.IDOOMKilled {
			ev := strings.Join(f.Evidence, "\n")
			if !strings.Contains(ev, "Current usage (since restart): 241Mi = 94% of the limit") {
				t.Errorf("evidence lacks usage vs limit:\n%s", ev)
			}
			// 1.5 x 256Mi = 384Mi beats 1.5 x 241Mi = 362Mi.
			if !strings.Contains(f.Fix.YAML, "memory: 384Mi") {
				t.Errorf("unexpected suggestion:\n%s", f.Fix.YAML)
			}
			return
		}
	}
	t.Fatal("no OOMKilled finding")
}

func TestOOMKilledSuggestionFollowsHighUsage(t *testing.T) {
	client := testutil.FakeClient(t, "oomkilled")
	pm := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{Name: "report-generator-74c8d9f6b-9vjxd", Namespace: "analytics"},
		Containers: []metricsv1beta1.ContainerMetrics{{Name: "generator", Usage: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("300Mi")}}},
	}
	snap, _ := cluster.Load(context.Background(), client, "analytics")
	findings := diagnose.Scan(context.Background(), snap, diagnose.Options{Namespace: "analytics", Now: fixtures.Now, Usage: cluster.MetricsUsage{Client: testutil.FakeMetrics(t, pm)}})
	for _, f := range findings {
		if f.ID == diagnose.IDOOMKilled {
			// 1.5 x 300Mi = 450Mi, rounded up to 512Mi.
			if !strings.Contains(f.Fix.YAML, "memory: 512Mi") {
				t.Errorf("unexpected suggestion:\n%s", f.Fix.YAML)
			}
			return
		}
	}
	t.Fatal("no OOMKilled finding")
}

func TestOOMKilledMetricsUnavailable(t *testing.T) {
	client := testutil.FakeClient(t, "oomkilled")
	snap, _ := cluster.Load(context.Background(), client, "analytics")
	findings := diagnose.Scan(context.Background(), snap, diagnose.Options{Namespace: "analytics", Now: fixtures.Now, Usage: cluster.MetricsUsage{Client: testutil.FakeMetrics(t)}})
	for _, f := range findings {
		if f.ID == diagnose.IDOOMKilled {
			if !strings.Contains(strings.Join(f.Evidence, "\n"), "Current usage: unavailable") {
				t.Errorf("evidence should say usage is unavailable: %v", f.Evidence)
			}
			return
		}
	}
	t.Fatal("no OOMKilled finding")
}

func TestMissingSecretKeyAndConfigMap(t *testing.T) {
	snap := testutil.LoadScenario(t, "configmap-key")
	p := snap.Pod("orders", "orders-api-6f5e4d3c2-b7n4m")
	cs := &p.Status.ContainerStatuses[0]

	cs.State.Waiting.Message = `configmap "orders-config" not found`
	snap.ConfigMaps = nil
	f := diagnose.DiagnosePod(context.Background(), snap, p, diagnose.Options{Now: fixtures.Now})
	if len(f) != 1 || f[0].ID != diagnose.IDConfigMissingConfigMap || !strings.Contains(f[0].Fix.YAML, "kind: ConfigMap") || !strings.Contains(f[0].Fix.YAML, "DATABASE_URL") {
		t.Fatalf("unexpected findings for missing ConfigMap: %+v", f)
	}

	p.Spec.Containers[0].Env = append(p.Spec.Containers[0].Env, corev1.EnvVar{Name: "API_TOKEN", ValueFrom: &corev1.EnvVarSource{
		SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "orders-secrets"}, Key: "token"}}})
	cs.State.Waiting.Message = "couldn't find key token in Secret orders/orders-secrets"
	f = diagnose.DiagnosePod(context.Background(), snap, p, diagnose.Options{Now: fixtures.Now})
	if len(f) != 1 || f[0].ID != diagnose.IDConfigMissingSecretKey || !strings.Contains(f[0].Fix.YAML, "secretKeyRef") {
		t.Fatalf("unexpected findings for missing Secret key: %+v", f)
	}
}

func TestPodFailedEvicted(t *testing.T) {
	snap := testutil.LoadScenario(t, "healthy")
	p := &snap.Pods[len(snap.Pods)-1]
	p.Status.Phase = corev1.PodFailed
	p.Status.Reason = "Evicted"
	p.Status.Message = "The node was low on resource: memory."
	f := diagnose.DiagnosePod(context.Background(), snap, p, diagnose.Options{Now: fixtures.Now})
	if len(f) != 1 || f[0].ID != diagnose.IDPodFailed || !strings.Contains(f[0].Title, "evicted") {
		t.Fatalf("unexpected findings: %+v", f)
	}
}

func TestPendingWithoutNodeData(t *testing.T) {
	// Without node data, the diagnosis falls back on the scheduler message.
	cases := map[string]string{
		"pending-resources":    diagnose.IDPendingResources,
		"pending-taints":       diagnose.IDPendingTaints,
		"pending-nodeselector": diagnose.IDPendingNodeSelector,
		"pending-affinity":     diagnose.IDPendingAffinity,
	}
	for name, id := range cases {
		snap := testutil.LoadScenario(t, name)
		snap.Nodes, snap.HasNodeData = nil, false
		findings := diagnose.Scan(context.Background(), snap, diagnose.Options{Now: fixtures.Now})
		if len(findings) != 1 || findings[0].ID != id {
			t.Errorf("%s: got %+v, want %s", name, findings, id)
		}
	}
}

func TestFilterAndParseSeverity(t *testing.T) {
	snap := testutil.LoadScenario(t, "rollout-stuck")
	all := diagnose.Scan(context.Background(), snap, diagnose.Options{Now: fixtures.Now})
	crit := diagnose.Filter(all, diagnose.SeverityCritical)
	if len(all) != 2 || len(crit) != 1 || crit[0].ID != diagnose.IDRolloutStuck {
		t.Fatalf("filter: all=%d crit=%v", len(all), crit)
	}
	for in, want := range map[string]diagnose.Severity{"warn": diagnose.SeverityWarning, "CRITICAL": diagnose.SeverityCritical, "": diagnose.SeverityInfo} {
		if got, err := diagnose.ParseSeverity(in); err != nil || got != want {
			t.Errorf("ParseSeverity(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := diagnose.ParseSeverity("bogus"); err == nil {
		t.Error("expected error")
	}
}

func TestExplainPod(t *testing.T) {
	snap := testutil.LoadScenario(t, "probe-liveness")
	p, err := diagnose.FindPod(snap, "", "indexer-9f8e7d6c5-k8s2j")
	if err != nil {
		t.Fatal(err)
	}
	r := diagnose.ExplainPod(context.Background(), snap, p, diagnose.Options{Now: fixtures.Now})
	if r.Healthy || len(r.Findings) != 1 || r.Owner != "Deployment/indexer" || r.Node != "worker-1" {
		t.Fatalf("unexpected report: %+v", r)
	}
	if len(r.Containers) != 1 || r.Containers[0].Restarts != 9 || len(r.Containers[0].Probes) != 1 {
		t.Fatalf("unexpected containers: %+v", r.Containers)
	}
	if len(r.Events) != 2 || r.Events[0].Reason != "Unhealthy" {
		t.Fatalf("unexpected events: %+v", r.Events)
	}

	healthy, _ := diagnose.FindPod(snap, "default", "hello-7b9f6c5d4-k3m8v")
	if r := diagnose.ExplainPod(context.Background(), snap, healthy, diagnose.Options{Now: fixtures.Now}); !r.Healthy || r.Status != "Running" {
		t.Fatalf("healthy pod reported unhealthy: %+v", r)
	}

	if _, err := diagnose.FindPod(snap, "default", "nope"); err == nil {
		t.Error("expected not-found error")
	}
}

func TestFindPodAmbiguous(t *testing.T) {
	snap := testutil.LoadScenario(t, "healthy")
	dup := snap.Pods[0].DeepCopy()
	dup.Namespace = "other"
	snap.Pods = append(snap.Pods, *dup)
	_, err := diagnose.FindPod(snap, "", dup.Name)
	var amb *diagnose.ErrAmbiguousPod
	if !errors.As(err, &amb) || len(amb.Namespaces) != 2 {
		t.Fatalf("want ambiguity error, got %v", err)
	}
}
