package cluster

import (
	"context"
	"fmt"
	"io"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"
)

// Load collects a Snapshot from the API server. An empty namespace means all
// namespaces. Only listing pods is mandatory; anything else that fails (for
// example because of RBAC) is recorded in Snapshot.Warnings.
func Load(ctx context.Context, c kubernetes.Interface, namespace string) (*Snapshot, error) {
	s := &Snapshot{}
	pods, err := c.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing pods: %w", err)
	}
	s.Pods = pods.Items

	optional := func(what string, err error) bool {
		if err == nil {
			return true
		}
		s.Warnings = append(s.Warnings, fmt.Sprintf("could not list %s: %s", what, shortErr(err)))
		return false
	}

	if l, err := c.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{}); optional("events", err) {
		s.Events = l.Items
	}
	if l, err := c.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{}); optional("deployments", err) {
		s.Deployments = l.Items
	}
	if l, err := c.AppsV1().ReplicaSets(namespace).List(ctx, metav1.ListOptions{}); optional("replicasets", err) {
		s.ReplicaSets = l.Items
	}
	if l, err := c.CoreV1().PersistentVolumeClaims(namespace).List(ctx, metav1.ListOptions{}); optional("persistentvolumeclaims", err) {
		s.PersistentVolumeClaims = l.Items
		s.HasPVCData = true
	}

	// ConfigMaps and Secrets are only fetched when a pod needs them, to keep
	// the scan cheap and to avoid reading Secrets without a reason.
	if needsConfigData(s.Pods) {
		cmOK := false
		if l, err := c.CoreV1().ConfigMaps(namespace).List(ctx, metav1.ListOptions{}); optional("configmaps", err) {
			s.ConfigMaps = l.Items
			cmOK = true
		}
		if l, err := c.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{}); optional("secrets", err) {
			s.Secrets = redactSecrets(l.Items)
			s.HasConfigData = cmOK
		}
	}

	if hasPending(s.Pods) {
		if l, err := c.CoreV1().Nodes().List(ctx, metav1.ListOptions{}); optional("nodes", err) {
			s.Nodes = l.Items
			s.HasNodeData = true
		}
		// Node usage needs the pods of every namespace, not just this one.
		if s.HasNodeData && namespace != "" {
			all, err := c.CoreV1().Pods("").List(ctx, metav1.ListOptions{
				FieldSelector: "status.phase!=Succeeded,status.phase!=Failed",
			})
			if optional("pods in all namespaces (needed for node capacity)", err) {
				s.Pods = mergePods(s.Pods, all.Items)
			} else {
				s.HasNodeData = false
			}
		}
	}
	return s, nil
}

func shortErr(err error) string {
	if apierrors.IsForbidden(err) {
		return "forbidden by RBAC"
	}
	return err.Error()
}

func needsConfigData(pods []corev1.Pod) bool {
	for _, p := range pods {
		if len(p.Spec.ImagePullSecrets) > 0 && !podReady(p) {
			return true
		}
		for _, cs := range append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
			if w := cs.State.Waiting; w != nil && w.Reason == "CreateContainerConfigError" {
				return true
			}
		}
	}
	return false
}

func podReady(p corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

func hasPending(pods []corev1.Pod) bool {
	for _, p := range pods {
		if p.Status.Phase == corev1.PodPending && p.Spec.NodeName == "" {
			return true
		}
	}
	return false
}

// redactSecrets keeps Secret keys but drops values; kube-doctor only needs
// to know which keys exist.
func redactSecrets(in []corev1.Secret) []corev1.Secret {
	out := make([]corev1.Secret, len(in))
	for i, s := range in {
		r := corev1.Secret{TypeMeta: s.TypeMeta, ObjectMeta: s.ObjectMeta, Type: s.Type, Data: map[string][]byte{}}
		r.ObjectMeta.ManagedFields = nil
		r.ObjectMeta.Annotations = nil // may hold last-applied-configuration with values
		for k := range s.Data {
			r.Data[k] = nil
		}
		for k := range s.StringData {
			r.Data[k] = nil
		}
		out[i] = r
	}
	return out
}

func mergePods(scoped, all []corev1.Pod) []corev1.Pod {
	seen := map[string]bool{}
	for _, p := range scoped {
		seen[p.Namespace+"/"+p.Name] = true
	}
	for _, p := range all {
		if !seen[p.Namespace+"/"+p.Name] {
			scoped = append(scoped, p)
		}
	}
	return scoped
}

// LogFetcher returns the tail of a container's log.
type LogFetcher interface {
	Logs(ctx context.Context, namespace, pod, container string, previous bool, tailLines int64) (string, error)
}

// ClientLogs fetches logs through a clientset.
type ClientLogs struct{ Client kubernetes.Interface }

// Logs implements LogFetcher.
func (c ClientLogs) Logs(ctx context.Context, namespace, pod, container string, previous bool, tailLines int64) (string, error) {
	req := c.Client.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{
		Container: container,
		Previous:  previous,
		TailLines: &tailLines,
	})
	rc, err := req.Stream(ctx)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, 64*1024))
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\n"), nil
}

// UsageFetcher returns current resource usage per container of a pod.
type UsageFetcher interface {
	PodUsage(ctx context.Context, namespace, pod string) (map[string]corev1.ResourceList, error)
}

// MetricsUsage reads usage from the metrics.k8s.io API (metrics-server).
type MetricsUsage struct{ Client metricsclient.Interface }

// PodUsage implements UsageFetcher.
func (m MetricsUsage) PodUsage(ctx context.Context, namespace, pod string) (map[string]corev1.ResourceList, error) {
	pm, err := m.Client.MetricsV1beta1().PodMetricses(namespace).Get(ctx, pod, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	out := map[string]corev1.ResourceList{}
	for _, c := range pm.Containers {
		out[c.Name] = c.Usage
	}
	return out, nil
}
