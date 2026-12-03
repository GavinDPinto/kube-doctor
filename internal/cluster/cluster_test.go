package cluster_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/GavinDPinto/kube-doctor/internal/cluster"
	"github.com/GavinDPinto/kube-doctor/internal/testutil"
)

func TestLoadFileList(t *testing.T) {
	s := testutil.LoadScenario(t, "rollout-stuck")
	if !s.Offline || !s.HasNodeData || !s.HasPVCData {
		t.Fatalf("flags: offline=%v nodes=%v pvc=%v", s.Offline, s.HasNodeData, s.HasPVCData)
	}
	if len(s.Nodes) != 5 || len(s.Deployments) != 4 || len(s.ReplicaSets) != 2 || len(s.Events) != 2 {
		t.Fatalf("unexpected counts: nodes=%d deploys=%d rs=%d events=%d", len(s.Nodes), len(s.Deployments), len(s.ReplicaSets), len(s.Events))
	}
	if p := s.Pod("web", "checkout-7f6d5c4b3-m4x7p"); p == nil || p.Spec.Containers[0].ReadinessProbe == nil {
		t.Fatal("pod not decoded")
	}
	if d := s.OwnerDeployment(s.Pod("web", "checkout-7f6d5c4b3-m4x7p")); d != "checkout" {
		t.Fatalf("OwnerDeployment = %q", d)
	}
	if got := s.Namespaces(); strings.Join(got, ",") != "default,kube-system,web" {
		t.Fatalf("Namespaces = %v", got)
	}
}

const podYAML = `apiVersion: v1
kind: Pod
metadata:
  name: a
  namespace: ns1
spec:
  containers:
  - name: c
    image: nginx
---
apiVersion: v1
kind: Node
metadata:
  name: n1
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: cm
  namespace: ns1
data:
  k: v
`

func TestLoadBytesFormats(t *testing.T) {
	cases := map[string]string{
		"yaml multi-doc": podYAML,
		"concatenated json": `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"a","namespace":"ns1"}}
{"apiVersion":"v1","kind":"List","items":[{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1"}},{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"cm","namespace":"ns1"}}]}`,
		"json array": `[{"apiVersion":"v1","kind":"Pod","metadata":{"name":"a","namespace":"ns1"}},{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1"}},{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"cm","namespace":"ns1"}}]`,
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			s, err := cluster.LoadBytes([]byte(in))
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Pods) != 1 || len(s.Nodes) != 1 || len(s.ConfigMaps) != 1 || !s.HasConfigData {
				t.Fatalf("pods=%d nodes=%d cms=%d config=%v", len(s.Pods), len(s.Nodes), len(s.ConfigMaps), s.HasConfigData)
			}
		})
	}
}

func TestLoadBytesIgnoresUnknownKinds(t *testing.T) {
	in := `{"apiVersion":"v1","kind":"List","items":[{"apiVersion":"example.com/v1","kind":"Widget","metadata":{"name":"w"}},{"apiVersion":"v1","kind":"Service","metadata":{"name":"s"}},{"apiVersion":"v1","kind":"Pod","metadata":{"name":"a","namespace":"x"}}]}`
	s, err := cluster.LoadBytes([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Pods) != 1 {
		t.Fatalf("pods = %d", len(s.Pods))
	}
}

func TestLoadBytesErrors(t *testing.T) {
	for _, in := range []string{"", "   ", "{not json", "a: [unterminated"} {
		if _, err := cluster.LoadBytes([]byte(in)); err == nil {
			t.Errorf("expected an error for %q", in)
		}
	}
	if _, err := cluster.LoadFile(filepath.Join(t.TempDir(), "missing.json")); err == nil || !strings.Contains(err.Error(), "file not found") {
		t.Errorf("want a file-not-found error, got %v", err)
	}
}

func TestLoadFileStdin(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	go func() {
		w.WriteString(podYAML)
		w.Close()
	}()
	s, err := cluster.LoadFile("-")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Pods) != 1 {
		t.Fatalf("pods = %d", len(s.Pods))
	}
}

func TestLoadLiveOnlyFetchesWhatItNeeds(t *testing.T) {
	// A healthy namespace needs neither nodes, ConfigMaps nor Secrets.
	client := testutil.FakeClient(t, "healthy")
	s, err := cluster.Load(context.Background(), client, "default")
	if err != nil {
		t.Fatal(err)
	}
	if s.HasNodeData || s.HasConfigData || len(s.Warnings) != 0 {
		t.Fatalf("nodes=%v config=%v warnings=%v", s.HasNodeData, s.HasConfigData, s.Warnings)
	}
	for _, a := range client.Actions() {
		if r := a.GetResource().Resource; r == "secrets" || r == "nodes" || r == "configmaps" {
			t.Errorf("unexpected %s %s", a.GetVerb(), r)
		}
	}
}

func TestLoadLiveRedactsSecrets(t *testing.T) {
	client := testutil.FakeClient(t, "secret-missing")
	s, err := cluster.Load(context.Background(), client, "orders")
	if err != nil {
		t.Fatal(err)
	}
	if !s.HasConfigData || len(s.Secrets) != 1 {
		t.Fatalf("config=%v secrets=%d", s.HasConfigData, len(s.Secrets))
	}
	for k, v := range s.Secrets[0].Data {
		if len(v) != 0 {
			t.Errorf("secret value for %s was kept", k)
		}
	}
	if _, ok := s.Secrets[0].Data["password"]; !ok {
		t.Error("secret keys must be kept")
	}
}

func TestLoadLiveToleratesForbidden(t *testing.T) {
	client := testutil.FakeClient(t, "pending-resources")
	forbid := func(resource string) {
		client.PrependReactor("list", resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: resource}, "", nil)
		})
	}
	forbid("nodes")
	forbid("events")
	s, err := cluster.Load(context.Background(), client, "ml")
	if err != nil {
		t.Fatal(err)
	}
	if s.HasNodeData || len(s.Warnings) != 2 || !strings.Contains(strings.Join(s.Warnings, "\n"), "forbidden by RBAC") {
		t.Fatalf("nodes=%v warnings=%v", s.HasNodeData, s.Warnings)
	}
}

func TestLoadLivePodsForbiddenIsFatal(t *testing.T) {
	client := fake.NewClientset()
	client.PrependReactor("list", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", nil)
	})
	if _, err := cluster.Load(context.Background(), client, "x"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestClientLogs(t *testing.T) {
	client := fake.NewClientset(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "n"}})
	got, err := cluster.ClientLogs{Client: client}.Logs(context.Background(), "n", "p", "c", true, 10)
	if err != nil || got != "fake logs" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestEventsForSortsByTime(t *testing.T) {
	s := testutil.LoadScenario(t, "imagepull-badtag")
	evs := s.EventsFor("Pod", "batch", "worker-5f7b8c9d6-tz4lq")
	if len(evs) != 5 {
		t.Fatalf("events = %d", len(evs))
	}
	for i := 1; i < len(evs); i++ {
		if cluster.EventTime(evs[i]).Time.Before(cluster.EventTime(evs[i-1]).Time) {
			t.Fatal("events not sorted")
		}
	}
}
