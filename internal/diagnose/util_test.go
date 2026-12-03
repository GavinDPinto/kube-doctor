package diagnose

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestParseImage(t *testing.T) {
	cases := map[string]imageRef{
		"nginx":                            {Registry: "docker.io", Repo: "library/nginx"},
		"nginx:1.27":                       {Registry: "docker.io", Repo: "library/nginx", Tag: "1.27"},
		"bitnami/redis:7":                  {Registry: "docker.io", Repo: "bitnami/redis", Tag: "7"},
		"ghcr.io/acme/api:v1":              {Registry: "ghcr.io", Repo: "acme/api", Tag: "v1"},
		"localhost:5000/app":               {Registry: "localhost:5000", Repo: "app"},
		"registry.io:443/a/b:c@sha256:abc": {Registry: "registry.io:443", Repo: "a/b", Tag: "c", Digest: "sha256:abc"},
	}
	for in, want := range cases {
		if got := parseImage(in); got != want {
			t.Errorf("parseImage(%q) = %+v, want %+v", in, got, want)
		}
	}
}

func TestExitCodeMeaning(t *testing.T) {
	for code, want := range map[int32]string{0: "exited successfully", 1: "generic error", 126: "not executable", 127: "not found", 137: "SIGKILL", 139: "segmentation fault", 143: "SIGTERM", 42: "code 42", 130: "signal 2"} {
		if got := exitCodeMeaning(code, 0); !strings.Contains(got, want) {
			t.Errorf("exitCodeMeaning(%d) = %q, want it to mention %q", code, got, want)
		}
	}
}

func TestClosest(t *testing.T) {
	cases := []struct {
		want string
		in   []string
		out  string
	}{
		{"DATABASE_URL", []string{"CACHE_TTL", "DATABASE_URI", "LOG_LEVEL"}, "DATABASE_URI"},
		{"sdd", []string{"hdd", "ssd"}, "ssd"},
		{"password", []string{"username"}, ""},
		{"x", nil, ""},
	}
	for _, c := range cases {
		if got := closest(c.want, c.in); got != c.out {
			t.Errorf("closest(%q, %v) = %q, want %q", c.want, c.in, got, c.out)
		}
	}
}

func TestMatchExpr(t *testing.T) {
	labels := map[string]string{"zone": "a", "gen": "5"}
	cases := []struct {
		req  corev1.NodeSelectorRequirement
		want bool
	}{
		{corev1.NodeSelectorRequirement{Key: "zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"a", "b"}}, true},
		{corev1.NodeSelectorRequirement{Key: "zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"c"}}, false},
		{corev1.NodeSelectorRequirement{Key: "zone", Operator: corev1.NodeSelectorOpNotIn, Values: []string{"c"}}, true},
		{corev1.NodeSelectorRequirement{Key: "zone", Operator: corev1.NodeSelectorOpExists}, true},
		{corev1.NodeSelectorRequirement{Key: "gpu", Operator: corev1.NodeSelectorOpDoesNotExist}, true},
		{corev1.NodeSelectorRequirement{Key: "gen", Operator: corev1.NodeSelectorOpGt, Values: []string{"4"}}, true},
		{corev1.NodeSelectorRequirement{Key: "gen", Operator: corev1.NodeSelectorOpLt, Values: []string{"4"}}, false},
	}
	for _, c := range cases {
		if got := matchExpr(labels, c.req); got != c.want {
			t.Errorf("matchExpr(%+v) = %v", c.req, got)
		}
	}
}

func TestFormatting(t *testing.T) {
	if got := formatBytes(256 << 20); got != "256Mi" {
		t.Errorf("formatBytes = %s", got)
	}
	if got := formatBytes(3 << 30); got != "3Gi" {
		t.Errorf("formatBytes = %s", got)
	}
	if got := formatCPU(resource.MustParse("1500m")); got != "1500m" {
		t.Errorf("formatCPU = %s", got)
	}
	if got := roundUpMemory(362 << 20); got != 384<<20 {
		t.Errorf("roundUpMemory = %d", got)
	}
	if got := roundUpMemory(1100 << 20); got != 1280<<20 {
		t.Errorf("roundUpMemory = %d", got)
	}
}

func TestPrimarySchedulerReason(t *testing.T) {
	cases := map[string]string{
		"0/3 nodes are available: 3 Insufficient memory. preemption: 0/3 nodes are available: 3 No preemption victims found for incoming pod.":                     reasonResources,
		"0/5 nodes are available: 1 node(s) had untolerated taint {nvidia.com/gpu: present}, 4 node(s) didn't match Pod's node affinity/selector.":                 reasonTaint,
		"0/5 nodes are available: 1 node(s) had untolerated taint {node-role.kubernetes.io/control-plane: }, 4 node(s) didn't match Pod's node affinity/selector.": reasonNodeSelector,
		"0/2 nodes are available: 2 node(s) had untolerated taint {dedicated: infra}.":                                                                             reasonTaint,
		"something else": "",
	}
	for msg, want := range cases {
		if got := primarySchedulerReason(msg); got != want {
			t.Errorf("primarySchedulerReason(%q) = %q, want %q", msg, got, want)
		}
	}
}

func TestPodSpecYAMLPaths(t *testing.T) {
	for kind, want := range map[string]string{
		"Pod":        "spec:\n  x: 1",
		"Deployment": "spec:\n  template:\n    spec:\n      x: 1",
		"CronJob":    "spec:\n  jobTemplate:\n    spec:\n      template:\n        spec:\n          x: 1",
	} {
		got := podSpecYAML(workload{Kind: kind, Name: "n", Namespace: "ns"}, "x: 1")
		if !strings.HasSuffix(got, want) {
			t.Errorf("%s:\n%s", kind, got)
		}
	}
}
