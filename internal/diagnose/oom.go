package diagnose

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func (e *engine) oomKilled(p *corev1.Pod, cs *corev1.ContainerStatus) *Finding {
	w := e.workloadOf(p)
	c := findContainer(p, cs.Name)
	t := cs.LastTerminationState.Terminated

	f := &Finding{ID: IDOOMKilled, Severity: SeverityWarning}
	if cs.State.Waiting != nil {
		f.Severity = SeverityCritical
		f.Evidence = append(f.Evidence, waitingLine(cs.State.Waiting))
	} else {
		f.Evidence = append(f.Evidence, "State: Running (it was OOMKilled before and restarted)")
	}
	f.Evidence = append(f.Evidence, terminatedLine(t), fmt.Sprintf("Restart count: %d", cs.RestartCount))

	var limit, request *resource.Quantity
	if c != nil {
		if q, ok := c.Resources.Limits[corev1.ResourceMemory]; ok {
			limit = &q
		}
		if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
			request = &q
		}
	}
	reqStr, limStr := "not set", "not set"
	if request != nil {
		reqStr = formatMemory(*request)
	}
	if limit != nil {
		limStr = formatMemory(*limit)
	}
	f.Evidence = append(f.Evidence, fmt.Sprintf("Memory request: %s, limit: %s", reqStr, limStr))

	// Live usage from metrics-server, when available.
	var usage *resource.Quantity
	if e.opts.Usage != nil {
		if u, err := e.opts.Usage.PodUsage(e.ctx, p.Namespace, p.Name); err == nil {
			if q, ok := u[cs.Name][corev1.ResourceMemory]; ok {
				usage = &q
			}
		} else {
			f.Evidence = append(f.Evidence, "Current usage: unavailable (metrics-server: "+oneLine(err.Error())+")")
		}
	}
	if usage != nil {
		line := "Current usage (since restart): " + formatMemory(*usage)
		if limit != nil && limit.Value() > 0 {
			line += fmt.Sprintf(" = %d%% of the limit", usage.Value()*100/limit.Value())
		}
		f.Evidence = append(f.Evidence, line)
	} else if limit != nil && e.opts.Usage == nil {
		f.Evidence = append(f.Evidence, fmt.Sprintf("Usage at the time of the kill: at least %s (the kernel kills the container when it reaches its limit)", limStr))
	}
	f.Evidence = append(f.Evidence, eventLines(lastN(matchEvents(e.containerEvents(p, cs.Name, false), "BackOff"), 1))...)

	// Suggest a new limit: 1.5x the old limit, or 1.5x observed usage if that
	// is higher, rounded to a friendly number.
	var suggested int64
	if limit != nil {
		suggested = limit.Value() * 3 / 2
	}
	if usage != nil && usage.Value()*3/2 > suggested {
		suggested = usage.Value() * 3 / 2
	}
	if suggested == 0 {
		suggested = 512 << 20
	}
	suggested = roundUpMemory(suggested)
	newLimit := formatBytes(suggested)

	newRequest := newLimit
	if request != nil && limit != nil && request.Cmp(*limit) < 0 {
		newRequest = formatMemory(*request)
	}

	if limit != nil {
		f.Title = fmt.Sprintf("Container %q was OOMKilled: it hit its %s memory limit", cs.Name, limStr)
		f.RootCause = fmt.Sprintf("The container tried to use more than its %s memory limit, so the kernel killed it (exit code 137). Either the limit is too low for the workload, or the application leaks memory.", limStr)
	} else {
		f.Title = fmt.Sprintf("Container %q was OOMKilled without a memory limit", cs.Name)
		f.RootCause = "The container has no memory limit and was killed because the node ran out of memory. Without requests/limits the scheduler cannot place it on a node with enough room."
	}

	f.Fix.Summary = fmt.Sprintf("Raise the memory limit to about %s (1.5x the current peak) and watch usage after the change. If usage keeps climbing to any limit, look for a memory leak instead. For JVM/Node.js apps, size the heap to ~75%% of the limit.", newLimit)
	cmd := fmt.Sprintf("kubectl -n %s set resources %s -c %s --limits=memory=%s --requests=memory=%s", p.Namespace, w.ref(), cs.Name, newLimit, newRequest)
	f.Fix.Commands = []string{cmd, fmt.Sprintf("kubectl -n %s top pod %s --containers   # watch usage afterwards", p.Namespace, p.Name)}
	if w.Kind == "Pod" {
		f.Fix.Commands = f.Fix.Commands[1:]
		f.Fix.Summary += " A bare pod's resources cannot be changed in place: edit its manifest and recreate it."
	}
	var y strings.Builder
	fmt.Fprintf(&y, "%s:\n  - name: %s\n    resources:\n      requests:\n        memory: %s\n      limits:\n        memory: %s", containerKey(p, cs.Name), cs.Name, newRequest, newLimit)
	f.Fix.YAML = podSpecYAML(w, y.String())
	return f
}
