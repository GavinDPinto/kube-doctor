package diagnose

import (
	"context"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/GavinDPinto/kube-doctor/internal/cluster"
)

// Options controls a scan.
type Options struct {
	// Namespace limits the scan; empty means all namespaces.
	Namespace string
	// Logs fetches container logs for crash diagnosis. Nil disables logs.
	Logs cluster.LogFetcher
	// Usage fetches live resource usage (metrics-server). Nil disables it.
	Usage cluster.UsageFetcher
	// LogTail is how many log lines to include. Defaults to 20.
	LogTail int64
	// Now is the reference time for ages. Defaults to time.Now().
	Now time.Time
}

type engine struct {
	ctx  context.Context
	snap *cluster.Snapshot
	opts Options
}

func newEngine(ctx context.Context, snap *cluster.Snapshot, opts Options) *engine {
	if opts.LogTail <= 0 {
		opts.LogTail = 20
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	return &engine{ctx: ctx, snap: snap, opts: opts}
}

func (e *engine) inScope(namespace string) bool {
	return e.opts.Namespace == "" || e.opts.Namespace == namespace
}

// Scan diagnoses every pod and deployment in scope. Pods owned by the same
// workload with the same problem are folded into one finding.
func Scan(ctx context.Context, snap *cluster.Snapshot, opts Options) []Finding {
	e := newEngine(ctx, snap, opts)
	var findings []Finding

	pods := make([]*corev1.Pod, 0, len(snap.Pods))
	for i := range snap.Pods {
		if e.inScope(snap.Pods[i].Namespace) {
			pods = append(pods, &snap.Pods[i])
		}
	}
	sort.Slice(pods, func(i, j int) bool {
		if pods[i].Namespace != pods[j].Namespace {
			return pods[i].Namespace < pods[j].Namespace
		}
		return pods[i].Name < pods[j].Name
	})
	for _, p := range pods {
		findings = append(findings, e.diagnosePod(p)...)
	}
	for i := range snap.Deployments {
		d := &snap.Deployments[i]
		if e.inScope(d.Namespace) {
			findings = append(findings, e.diagnoseDeployment(d)...)
		}
	}
	findings = group(findings)
	SortFindings(findings)
	return findings
}

// DiagnosePod returns the findings for a single pod, without grouping.
func DiagnosePod(ctx context.Context, snap *cluster.Snapshot, p *corev1.Pod, opts Options) []Finding {
	e := newEngine(ctx, snap, opts)
	f := e.diagnosePod(p)
	SortFindings(f)
	return f
}

// SortFindings orders findings most severe first, then by resource.
func SortFindings(f []Finding) {
	sort.SliceStable(f, func(i, j int) bool {
		a, b := f[i], f[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.Resource.Namespace != b.Resource.Namespace {
			return a.Resource.Namespace < b.Resource.Namespace
		}
		if a.Resource.Kind != b.Resource.Kind {
			return a.Resource.Kind < b.Resource.Kind // Deployment before Pod
		}
		if a.Resource.Name != b.Resource.Name {
			return a.Resource.Name < b.Resource.Name
		}
		return a.ID < b.ID
	})
}

// Filter drops findings below min.
func Filter(f []Finding, min Severity) []Finding {
	out := f[:0:0]
	for _, x := range f {
		if x.Severity >= min {
			out = append(out, x)
		}
	}
	return out
}

// group folds identical pod findings that share an owner.
func group(in []Finding) []Finding {
	type key struct{ id, ns, owner, container string }
	index := map[key]int{}
	var out []Finding
	for _, f := range in {
		if f.Resource.Kind != "Pod" || f.Owner == "" {
			out = append(out, f)
			continue
		}
		k := key{f.ID, f.Resource.Namespace, f.Owner, f.Resource.Container}
		if i, ok := index[k]; ok {
			out[i].AlsoAffects = append(out[i].AlsoAffects, f.Resource.Name)
			continue
		}
		index[k] = len(out)
		out = append(out, f)
	}
	return out
}

func (e *engine) diagnosePod(p *corev1.Pod) []Finding {
	if p.Status.Phase == corev1.PodSucceeded {
		return nil
	}
	if p.DeletionTimestamp != nil {
		return nil
	}
	var findings []Finding
	add := func(f *Finding) {
		if f == nil {
			return
		}
		f.Resource.Namespace = p.Namespace
		if f.Resource.Kind == "" {
			f.Resource.Kind = "Pod"
			f.Resource.Name = p.Name
		}
		if f.Owner == "" {
			if w := e.workloadOf(p); w.Kind != "Pod" {
				f.Owner = w.Kind + "/" + w.Name
			}
		}
		findings = append(findings, *f)
	}

	if p.Status.Phase == corev1.PodFailed {
		add(e.podFailed(p))
		return findings
	}
	if p.Status.Phase == corev1.PodPending && p.Spec.NodeName == "" {
		add(e.pending(p))
		return findings
	}

	statuses := append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...)
	for i := range statuses {
		cs := &statuses[i]
		for _, f := range e.diagnoseContainer(p, cs) {
			f.Resource.Container = cs.Name
			add(f)
		}
	}
	if len(findings) == 0 {
		add(e.notReady(p))
	}
	return findings
}

func (e *engine) diagnoseContainer(p *corev1.Pod, cs *corev1.ContainerStatus) []*Finding {
	if w := cs.State.Waiting; w != nil {
		switch w.Reason {
		case "CrashLoopBackOff":
			if t := cs.LastTerminationState.Terminated; t != nil && t.Reason == "OOMKilled" {
				return []*Finding{e.oomKilled(p, cs)}
			}
			if f := e.liveness(p, cs); f != nil {
				return []*Finding{f}
			}
			if f := e.startup(p, cs); f != nil {
				return []*Finding{f}
			}
			return []*Finding{e.crashLoop(p, cs)}
		case "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "ErrImageNeverPull":
			return []*Finding{e.imagePull(p, cs)}
		case "CreateContainerConfigError":
			return []*Finding{e.configError(p, cs)}
		case "ContainerCreating", "PodInitializing", "":
			return nil
		default:
			return []*Finding{e.containerWaiting(p, cs)}
		}
	}
	if cs.State.Running != nil {
		var out []*Finding
		if t := cs.LastTerminationState.Terminated; t != nil && t.Reason == "OOMKilled" {
			out = append(out, e.oomKilled(p, cs))
		} else if f := e.liveness(p, cs); f != nil {
			out = append(out, f)
		}
		if f := e.readiness(p, cs); f != nil {
			out = append(out, f)
		}
		return out
	}
	return nil
}
