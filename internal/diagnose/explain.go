package diagnose

import (
	"context"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/GavinDPinto/kube-doctor/internal/cluster"
)

// PodReport is the deep, single-pod report produced by `explain pod`.
type PodReport struct {
	Namespace  string            `json:"namespace"`
	Name       string            `json:"name"`
	Status     string            `json:"status"`
	Phase      string            `json:"phase"`
	Node       string            `json:"node,omitempty"`
	IP         string            `json:"ip,omitempty"`
	QoSClass   string            `json:"qosClass,omitempty"`
	Age        string            `json:"age"`
	Owner      string            `json:"owner,omitempty"`
	Conditions []ConditionReport `json:"conditions,omitempty"`
	Containers []ContainerReport `json:"containers"`
	Events     []EventReport     `json:"events,omitempty"`
	Findings   []Finding         `json:"findings"`
	Healthy    bool              `json:"healthy"`
}

// ConditionReport is one pod condition.
type ConditionReport struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// ContainerReport describes one container.
type ContainerReport struct {
	Name      string            `json:"name"`
	Init      bool              `json:"init,omitempty"`
	Image     string            `json:"image"`
	State     string            `json:"state"`
	Ready     bool              `json:"ready"`
	Restarts  int32             `json:"restarts"`
	LastState string            `json:"lastState,omitempty"`
	Requests  map[string]string `json:"requests,omitempty"`
	Limits    map[string]string `json:"limits,omitempty"`
	Probes    []string          `json:"probes,omitempty"`
}

// EventReport is one event in the pod's timeline.
type EventReport struct {
	Age     string `json:"age"`
	Type    string `json:"type"`
	Reason  string `json:"reason"`
	Count   int32  `json:"count,omitempty"`
	Object  string `json:"object,omitempty"`
	Message string `json:"message"`
}

// ErrAmbiguousPod is returned when a pod name exists in several namespaces.
type ErrAmbiguousPod struct {
	Name       string
	Namespaces []string
}

func (e *ErrAmbiguousPod) Error() string {
	return fmt.Sprintf("pod %q exists in several namespaces (%s); pick one with -n", e.Name, strings.Join(e.Namespaces, ", "))
}

// FindPod locates a pod; an empty namespace searches all namespaces.
func FindPod(snap *cluster.Snapshot, namespace, name string) (*corev1.Pod, error) {
	if namespace != "" {
		if p := snap.Pod(namespace, name); p != nil {
			return p, nil
		}
		return nil, fmt.Errorf("pod %q not found in namespace %q", name, namespace)
	}
	pods := snap.FindPods(name)
	switch len(pods) {
	case 0:
		return nil, fmt.Errorf("pod %q not found in any namespace", name)
	case 1:
		return pods[0], nil
	}
	var ns []string
	for _, p := range pods {
		ns = append(ns, p.Namespace)
	}
	sort.Strings(ns)
	return nil, &ErrAmbiguousPod{Name: name, Namespaces: ns}
}

// ExplainPod builds a deep report for one pod.
func ExplainPod(ctx context.Context, snap *cluster.Snapshot, p *corev1.Pod, opts Options) *PodReport {
	e := newEngine(ctx, snap, opts)
	r := &PodReport{
		Namespace: p.Namespace,
		Name:      p.Name,
		Status:    PodStatus(p),
		Phase:     string(p.Status.Phase),
		Node:      p.Spec.NodeName,
		IP:        p.Status.PodIP,
		QoSClass:  string(p.Status.QOSClass),
		Age:       humanDuration(e.opts.Now.Sub(p.CreationTimestamp.Time)),
	}
	if w := e.workloadOf(p); w.Kind != "Pod" {
		r.Owner = w.Kind + "/" + w.Name
	}
	for _, c := range p.Status.Conditions {
		r.Conditions = append(r.Conditions, ConditionReport{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason, Message: oneLine(c.Message)})
	}

	statuses := map[string]corev1.ContainerStatus{}
	for _, cs := range append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
		statuses[cs.Name] = cs
	}
	addContainer := func(c corev1.Container, init bool) {
		cr := ContainerReport{Name: c.Name, Init: init, Image: c.Image, State: "Not started"}
		if cs, ok := statuses[c.Name]; ok {
			cr.Ready = cs.Ready
			cr.Restarts = cs.RestartCount
			cr.State = stateString(cs.State, e)
			if cs.LastTerminationState.Terminated != nil {
				cr.LastState = stateString(cs.LastTerminationState, e)
			}
		}
		cr.Requests = resourceStrings(c.Resources.Requests)
		cr.Limits = resourceStrings(c.Resources.Limits)
		if c.StartupProbe != nil {
			cr.Probes = append(cr.Probes, "startup: "+probeDescription(c.StartupProbe))
		}
		if c.LivenessProbe != nil {
			cr.Probes = append(cr.Probes, "liveness: "+probeDescription(c.LivenessProbe))
		}
		if c.ReadinessProbe != nil {
			cr.Probes = append(cr.Probes, "readiness: "+probeDescription(c.ReadinessProbe))
		}
		r.Containers = append(r.Containers, cr)
	}
	for _, c := range p.Spec.InitContainers {
		addContainer(c, true)
	}
	for _, c := range p.Spec.Containers {
		addContainer(c, false)
	}

	for _, ev := range snap.EventsFor("Pod", p.Namespace, p.Name) {
		t := cluster.EventTime(ev)
		count := ev.Count
		if ev.Series != nil {
			count = ev.Series.Count
		}
		r.Events = append(r.Events, EventReport{
			Age:     humanDuration(e.opts.Now.Sub(t.Time)),
			Type:    ev.Type,
			Reason:  ev.Reason,
			Count:   count,
			Object:  ev.InvolvedObject.FieldPath,
			Message: oneLine(ev.Message),
		})
	}

	r.Findings = e.diagnosePod(p)
	SortFindings(r.Findings)
	if r.Findings == nil {
		r.Findings = []Finding{}
	}
	r.Healthy = len(r.Findings) == 0
	return r
}

func stateString(s corev1.ContainerState, e *engine) string {
	switch {
	case s.Running != nil:
		return fmt.Sprintf("Running (started %s ago)", humanDuration(e.opts.Now.Sub(s.Running.StartedAt.Time)))
	case s.Waiting != nil:
		if s.Waiting.Message != "" {
			return fmt.Sprintf("Waiting: %s (%s)", s.Waiting.Reason, oneLine(s.Waiting.Message))
		}
		return "Waiting: " + s.Waiting.Reason
	case s.Terminated != nil:
		t := s.Terminated
		out := fmt.Sprintf("Terminated: %s, exit code %d", t.Reason, t.ExitCode)
		if !t.FinishedAt.IsZero() {
			out += fmt.Sprintf(", %s ago", humanDuration(e.opts.Now.Sub(t.FinishedAt.Time)))
		}
		return out
	}
	return "Unknown"
}

func resourceStrings(rl corev1.ResourceList) map[string]string {
	if len(rl) == 0 {
		return nil
	}
	out := map[string]string{}
	for name, q := range rl {
		out[string(name)] = formatResource(name, q)
	}
	return out
}
