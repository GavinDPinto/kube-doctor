// Package testutil loads the JSON scenario fixtures for tests, either as an
// offline Snapshot or as a client-go fake clientset.
package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/GavinDPinto/kube-doctor/internal/cluster"
)

// Root returns the repository root.
func Root() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// ScenarioPath returns the path of a scenario fixture.
func ScenarioPath(name string) string {
	return filepath.Join(Root(), "testdata", "scenarios", name+".json")
}

// ScenarioNames lists the scenario fixtures on disk.
func ScenarioNames(t testing.TB) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(Root(), "testdata", "scenarios"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			out = append(out, e.Name()[:len(e.Name())-5])
		}
	}
	return out
}

// LoadScenario reads a scenario fixture as an offline snapshot.
func LoadScenario(t testing.TB, name string) *cluster.Snapshot {
	t.Helper()
	s, err := cluster.LoadFile(ScenarioPath(name))
	if err != nil {
		t.Fatalf("loading %s: %v", name, err)
	}
	return s
}

// Objects flattens a snapshot into API objects.
func Objects(s *cluster.Snapshot) []k8sruntime.Object {
	var out []k8sruntime.Object
	for i := range s.Pods {
		out = append(out, &s.Pods[i])
	}
	for i := range s.Events {
		out = append(out, &s.Events[i])
	}
	for i := range s.Deployments {
		out = append(out, &s.Deployments[i])
	}
	for i := range s.ReplicaSets {
		out = append(out, &s.ReplicaSets[i])
	}
	for i := range s.Nodes {
		out = append(out, &s.Nodes[i])
	}
	for i := range s.PersistentVolumeClaims {
		out = append(out, &s.PersistentVolumeClaims[i])
	}
	for i := range s.ConfigMaps {
		out = append(out, &s.ConfigMaps[i])
	}
	for i := range s.Secrets {
		out = append(out, &s.Secrets[i])
	}
	return out
}

// FakeClient returns a fake clientset seeded with a scenario's objects.
func FakeClient(t testing.TB, name string) *fake.Clientset {
	t.Helper()
	return fake.NewClientset(Objects(LoadScenario(t, name))...)
}

// FakeMetrics returns a fake metrics clientset holding the given pod
// metrics. Objects are added to the tracker directly because the generated
// fake maps PodMetrics to the wrong resource name.
func FakeMetrics(t testing.TB, pms ...*metricsv1beta1.PodMetrics) *metricsfake.Clientset {
	t.Helper()
	c := metricsfake.NewSimpleClientset()
	gvr := schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "pods"}
	for _, pm := range pms {
		if err := c.Tracker().Create(gvr, pm, pm.Namespace); err != nil {
			t.Fatal(err)
		}
	}
	return c
}
