package diagnose

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/GavinDPinto/kube-doctor/internal/cluster"
)

// workload is the object a user should edit to fix a pod.
type workload struct {
	Kind      string // Deployment, StatefulSet, DaemonSet, Job, ReplicaSet, Pod
	Name      string
	Namespace string
}

func (w workload) ref() string { return strings.ToLower(w.Kind) + "/" + w.Name }

func (e *engine) workloadOf(p *corev1.Pod) workload {
	if d := e.snap.OwnerDeployment(p); d != "" {
		return workload{Kind: "Deployment", Name: d, Namespace: p.Namespace}
	}
	if kind, name := cluster.Controller(p); kind != "" && kind != "Node" {
		return workload{Kind: kind, Name: name, Namespace: p.Namespace}
	}
	return workload{Kind: "Pod", Name: p.Name, Namespace: p.Namespace}
}

// podSpecYAML wraps a snippet written at pod-spec level in the path that
// leads to the pod spec for the given workload kind.
func podSpecYAML(w workload, body string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# kubectl -n %s edit %s\n", w.Namespace, w.ref())
	indent := 2
	switch w.Kind {
	case "Pod":
		b.WriteString("spec:\n")
	case "CronJob":
		b.WriteString("spec:\n  jobTemplate:\n    spec:\n      template:\n        spec:\n")
		indent = 10
	default:
		b.WriteString("spec:\n  template:\n    spec:\n")
		indent = 6
	}
	b.WriteString(indentLines(strings.TrimRight(body, "\n"), indent))
	return b.String()
}

func indentLines(s string, n int) string {
	pad := strings.Repeat(" ", n)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = pad + l
		}
	}
	return strings.Join(lines, "\n")
}

func findContainer(p *corev1.Pod, name string) *corev1.Container {
	for i := range p.Spec.Containers {
		if p.Spec.Containers[i].Name == name {
			return &p.Spec.Containers[i]
		}
	}
	for i := range p.Spec.InitContainers {
		if p.Spec.InitContainers[i].Name == name {
			return &p.Spec.InitContainers[i]
		}
	}
	return nil
}

func isInitContainer(p *corev1.Pod, name string) bool {
	for _, c := range p.Spec.InitContainers {
		if c.Name == name {
			return true
		}
	}
	return false
}

func containerKey(p *corev1.Pod, name string) string {
	if isInitContainer(p, name) {
		return "initContainers"
	}
	return "containers"
}

// containerEvents returns pod events whose fieldPath points at the container
// (or that have no fieldPath at all when includePodLevel is set).
func (e *engine) containerEvents(p *corev1.Pod, container string, includePodLevel bool) []corev1.Event {
	var out []corev1.Event
	for _, ev := range e.snap.EventsFor("Pod", p.Namespace, p.Name) {
		fp := ev.InvolvedObject.FieldPath
		switch {
		case strings.Contains(fp, "{"+container+"}"):
			out = append(out, ev)
		case fp == "" && includePodLevel:
			out = append(out, ev)
		}
	}
	return out
}

func eventLine(ev corev1.Event) string {
	count := ""
	if ev.Count > 1 {
		count = fmt.Sprintf(" (x%d)", ev.Count)
	} else if ev.Series != nil && ev.Series.Count > 1 {
		count = fmt.Sprintf(" (x%d)", ev.Series.Count)
	}
	msg := strings.TrimSpace(ev.Message)
	return fmt.Sprintf("Event %s %s%s: %s", ev.Type, ev.Reason, count, oneLine(msg))
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 400 {
		s = s[:397] + "..."
	}
	return s
}

func matchEvents(evs []corev1.Event, reason string, contains ...string) []corev1.Event {
	var out []corev1.Event
	for _, ev := range evs {
		if reason != "" && ev.Reason != reason {
			continue
		}
		ok := true
		for _, c := range contains {
			if !strings.Contains(strings.ToLower(ev.Message), strings.ToLower(c)) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, ev)
		}
	}
	return out
}

func lastN(evs []corev1.Event, n int) []corev1.Event {
	if len(evs) > n {
		return evs[len(evs)-n:]
	}
	return evs
}

func eventLines(evs []corev1.Event) []string {
	out := make([]string, 0, len(evs))
	for _, ev := range evs {
		out = append(out, eventLine(ev))
	}
	return out
}

// exitCodeMeaning explains a container exit code in plain English.
func exitCodeMeaning(code int32, signal int32) string {
	switch {
	case code == 0:
		return "the process exited successfully (code 0). A long-running container must not exit, so Kubernetes keeps restarting it"
	case code == 1:
		return "the application failed with a generic error (code 1), usually an unhandled exception or a failed startup check"
	case code == 2:
		return "the command was misused (code 2), often a bad flag or argument"
	case code == 126:
		return "the command could not be executed (code 126): the file is not executable or permission was denied"
	case code == 127:
		return "the command was not found (code 127): the entrypoint or command path does not exist in the image"
	case code == 128+9 || signal == 9:
		return "the process was killed with SIGKILL (code 137), usually by the out-of-memory killer or a failed liveness probe"
	case code == 128+11 || signal == 11:
		return "the process crashed with a segmentation fault (code 139)"
	case code == 128+15 || signal == 15:
		return "the process was stopped with SIGTERM (code 143), usually during shutdown or after a failed liveness probe"
	case code == 128+6:
		return "the process aborted (SIGABRT, code 134), often an assertion or a fatal runtime error"
	case code > 128 && code < 160:
		return fmt.Sprintf("the process was killed by signal %d (code %d)", code-128, code)
	default:
		return fmt.Sprintf("the application exited with code %d", code)
	}
}

func formatMemory(q resource.Quantity) string {
	return formatBytes(q.Value())
}

func formatBytes(v int64) string {
	const (
		ki = 1024
		mi = ki * 1024
		gi = mi * 1024
	)
	switch {
	case v >= gi && v%gi == 0:
		return fmt.Sprintf("%dGi", v/gi)
	case v >= gi:
		return trimFloat(float64(v)/gi) + "Gi"
	case v >= mi:
		return fmt.Sprintf("%dMi", int64(math.Round(float64(v)/mi)))
	case v >= ki:
		return fmt.Sprintf("%dKi", int64(math.Round(float64(v)/ki)))
	default:
		return fmt.Sprintf("%d", v)
	}
}

func trimFloat(f float64) string {
	s := fmt.Sprintf("%.1f", f)
	return strings.TrimSuffix(s, ".0")
}

func formatCPU(q resource.Quantity) string {
	m := q.MilliValue()
	if m%1000 == 0 {
		return fmt.Sprintf("%d", m/1000)
	}
	return fmt.Sprintf("%dm", m)
}

func formatResource(name corev1.ResourceName, q resource.Quantity) string {
	switch name {
	case corev1.ResourceCPU:
		return formatCPU(q)
	case corev1.ResourceMemory, corev1.ResourceEphemeralStorage:
		return formatMemory(q)
	default:
		return q.String()
	}
}

// roundUpMemory rounds bytes up to the next multiple of 64Mi (or 256Mi
// above 1Gi) so suggestions look like numbers a human would choose.
func roundUpMemory(v int64) int64 {
	step := int64(64 << 20)
	if v > 1<<30 {
		step = 256 << 20
	}
	return ((v + step - 1) / step) * step
}

func humanDuration(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		h := int(d.Hours())
		m := int(d.Minutes()) - h*60
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh%dm", h, m)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// closest returns the candidate most similar to want, if it is close enough
// to be a plausible typo.
func closest(want string, candidates []string) string {
	best, bestDist, bestPrefix := "", math.MaxInt, -1
	for _, c := range candidates {
		d := levenshtein(strings.ToLower(want), strings.ToLower(c))
		p := commonPrefix(strings.ToLower(want), strings.ToLower(c))
		// On a tie, prefer the candidate sharing the longer prefix: typos
		// tend to happen later in a word.
		if d < bestDist || (d == bestDist && p > bestPrefix) {
			best, bestDist, bestPrefix = c, d, p
		}
	}
	limit := len(want)/3 + 1
	if bestDist <= limit {
		return best
	}
	return ""
}

func commonPrefix(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func yamlQuote(s string) string {
	if s == "" || strings.ContainsAny(s, ":#{}[],&*?|<>=!%@`'\" ") || s == "true" || s == "false" {
		return fmt.Sprintf("%q", s)
	}
	return s
}
