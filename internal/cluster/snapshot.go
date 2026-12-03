// Package cluster gathers the Kubernetes objects kube-doctor needs into a
// Snapshot, either from a live API server (or a fake clientset in tests) or
// from an offline `kubectl get ... -o json` dump.
package cluster

import (
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// Snapshot is a point-in-time view of the objects relevant to a diagnosis.
//
// Pods may include pods outside the scanned namespace: they are needed to
// work out how much capacity is already used on each node.
type Snapshot struct {
	Pods                   []corev1.Pod
	Events                 []corev1.Event
	Deployments            []appsv1.Deployment
	ReplicaSets            []appsv1.ReplicaSet
	Nodes                  []corev1.Node
	PersistentVolumeClaims []corev1.PersistentVolumeClaim
	ConfigMaps             []corev1.ConfigMap
	Secrets                []corev1.Secret

	// Complete reports whether ConfigMaps and Secrets were collected. When
	// false, a missing ConfigMap in the snapshot does not mean it is missing
	// in the cluster.
	HasConfigData bool
	// HasNodeData reports whether node and cluster-wide pod data is present,
	// so scheduling can be simulated.
	HasNodeData bool
	// HasPVCData reports whether PersistentVolumeClaims were collected.
	HasPVCData bool
	// Offline is true when the snapshot came from a file.
	Offline bool
	// Warnings lists data that could not be collected (for example because
	// RBAC forbids listing nodes). Diagnosis still runs with what is there.
	Warnings []string
}

// Pod returns the named pod, or nil.
func (s *Snapshot) Pod(namespace, name string) *corev1.Pod {
	for i := range s.Pods {
		p := &s.Pods[i]
		if p.Namespace == namespace && p.Name == name {
			return p
		}
	}
	return nil
}

// FindPods returns pods with the given name in any namespace.
func (s *Snapshot) FindPods(name string) []*corev1.Pod {
	var out []*corev1.Pod
	for i := range s.Pods {
		if s.Pods[i].Name == name {
			out = append(out, &s.Pods[i])
		}
	}
	return out
}

// Node returns the named node, or nil.
func (s *Snapshot) Node(name string) *corev1.Node {
	for i := range s.Nodes {
		if s.Nodes[i].Name == name {
			return &s.Nodes[i]
		}
	}
	return nil
}

// PVC returns the named claim, or nil.
func (s *Snapshot) PVC(namespace, name string) *corev1.PersistentVolumeClaim {
	for i := range s.PersistentVolumeClaims {
		c := &s.PersistentVolumeClaims[i]
		if c.Namespace == namespace && c.Name == name {
			return c
		}
	}
	return nil
}

// ConfigMap returns the named ConfigMap, or nil.
func (s *Snapshot) ConfigMap(namespace, name string) *corev1.ConfigMap {
	for i := range s.ConfigMaps {
		c := &s.ConfigMaps[i]
		if c.Namespace == namespace && c.Name == name {
			return c
		}
	}
	return nil
}

// Secret returns the named Secret, or nil.
func (s *Snapshot) Secret(namespace, name string) *corev1.Secret {
	for i := range s.Secrets {
		c := &s.Secrets[i]
		if c.Namespace == namespace && c.Name == name {
			return c
		}
	}
	return nil
}

// ReplicaSet returns the named ReplicaSet, or nil.
func (s *Snapshot) ReplicaSet(namespace, name string) *appsv1.ReplicaSet {
	for i := range s.ReplicaSets {
		r := &s.ReplicaSets[i]
		if r.Namespace == namespace && r.Name == name {
			return r
		}
	}
	return nil
}

// EventsFor returns the events whose involved object matches kind, namespace
// and name, oldest first.
func (s *Snapshot) EventsFor(kind, namespace, name string) []corev1.Event {
	var out []corev1.Event
	for _, e := range s.Events {
		io := e.InvolvedObject
		if io.Kind == kind && io.Namespace == namespace && io.Name == name {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return EventTime(out[i]).Time.Before(EventTime(out[j]).Time)
	})
	return out
}

// EventTime returns the most meaningful timestamp of an event.
func EventTime(e corev1.Event) metav1.Time {
	switch {
	case !e.LastTimestamp.IsZero():
		return e.LastTimestamp
	case !e.EventTime.IsZero():
		return metav1.NewTime(e.EventTime.Time)
	case !e.FirstTimestamp.IsZero():
		return e.FirstTimestamp
	default:
		return e.CreationTimestamp
	}
}

// PodsForSelector returns pods in namespace matching the label selector.
func (s *Snapshot) PodsForSelector(namespace string, sel *metav1.LabelSelector) []*corev1.Pod {
	if sel == nil {
		return nil
	}
	selector, err := metav1.LabelSelectorAsSelector(sel)
	if err != nil || selector.Empty() {
		return nil
	}
	var out []*corev1.Pod
	for i := range s.Pods {
		p := &s.Pods[i]
		if p.Namespace == namespace && selector.Matches(labels.Set(p.Labels)) {
			out = append(out, p)
		}
	}
	return out
}

// OwnerDeployment returns the name of the Deployment that owns a pod, if it
// can be worked out. It uses the ReplicaSet's owner reference when the
// ReplicaSet is in the snapshot and otherwise strips the pod-template-hash
// suffix from the ReplicaSet name.
func (s *Snapshot) OwnerDeployment(p *corev1.Pod) string {
	rsName := ""
	for _, o := range p.OwnerReferences {
		if o.Kind == "ReplicaSet" {
			rsName = o.Name
		}
	}
	if rsName == "" {
		return ""
	}
	if rs := s.ReplicaSet(p.Namespace, rsName); rs != nil {
		for _, o := range rs.OwnerReferences {
			if o.Kind == "Deployment" {
				return o.Name
			}
		}
		return ""
	}
	if hash := p.Labels["pod-template-hash"]; hash != "" && strings.HasSuffix(rsName, "-"+hash) {
		name := strings.TrimSuffix(rsName, "-"+hash)
		for _, d := range s.Deployments {
			if d.Namespace == p.Namespace && d.Name == name {
				return name
			}
		}
		return name
	}
	return ""
}

// Controller returns "Kind/name" of the pod's controlling owner, or "".
func Controller(p *corev1.Pod) (kind, name string) {
	for _, o := range p.OwnerReferences {
		if o.Controller != nil && *o.Controller {
			return o.Kind, o.Name
		}
	}
	if len(p.OwnerReferences) > 0 {
		return p.OwnerReferences[0].Kind, p.OwnerReferences[0].Name
	}
	return "", ""
}

// Namespaces returns the sorted set of namespaces that have pods or
// deployments.
func (s *Snapshot) Namespaces() []string {
	set := map[string]bool{}
	for _, p := range s.Pods {
		set[p.Namespace] = true
	}
	for _, d := range s.Deployments {
		set[d.Namespace] = true
	}
	out := make([]string, 0, len(set))
	for ns := range set {
		out = append(out, ns)
	}
	sort.Strings(out)
	return out
}
