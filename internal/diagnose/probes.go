package diagnose

import (
	"encoding/json"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

type probeKind struct {
	name   string // Readiness, Liveness, Startup
	id     string
	get    func(c *corev1.Container) *corev1.Probe
	effect string
}

var (
	readinessKind = probeKind{"Readiness", IDReadinessProbe, func(c *corev1.Container) *corev1.Probe { return c.ReadinessProbe },
		"While the readiness probe fails, the pod is removed from Service endpoints and receives no traffic. During a rollout, it also stops the rollout from progressing."}
	livenessKind = probeKind{"Liveness", IDLivenessProbe, func(c *corev1.Container) *corev1.Probe { return c.LivenessProbe },
		"Each time the liveness probe fails failureThreshold times in a row, the kubelet kills and restarts the container."}
	startupKind = probeKind{"Startup", IDStartupProbe, func(c *corev1.Container) *corev1.Probe { return c.StartupProbe },
		"If the startup probe does not succeed within failureThreshold x periodSeconds, the kubelet kills and restarts the container."}
)

func probeDescription(pr *corev1.Probe) string {
	var target string
	switch {
	case pr.HTTPGet != nil:
		scheme := strings.ToLower(string(pr.HTTPGet.Scheme))
		if scheme == "" {
			scheme = "http"
		}
		target = fmt.Sprintf("%s GET :%s%s", scheme, pr.HTTPGet.Port.String(), pr.HTTPGet.Path)
	case pr.TCPSocket != nil:
		target = "TCP :" + pr.TCPSocket.Port.String()
	case pr.GRPC != nil:
		target = fmt.Sprintf("gRPC :%d", pr.GRPC.Port)
	case pr.Exec != nil:
		target = "exec " + strings.Join(pr.Exec.Command, " ")
	}
	return fmt.Sprintf("%s (initialDelaySeconds=%d, periodSeconds=%d, timeoutSeconds=%d, failureThreshold=%d)",
		target, pr.InitialDelaySeconds, orDefault(pr.PeriodSeconds, 10), orDefault(pr.TimeoutSeconds, 1), orDefault(pr.FailureThreshold, 3))
}

func orDefault(v, d int32) int32 {
	if v == 0 {
		return d
	}
	return v
}

func probePort(pr *corev1.Probe) *intstr.IntOrString {
	switch {
	case pr.HTTPGet != nil:
		return &pr.HTTPGet.Port
	case pr.TCPSocket != nil:
		return &pr.TCPSocket.Port
	case pr.GRPC != nil:
		p := intstr.FromInt32(pr.GRPC.Port)
		return &p
	}
	return nil
}

// portMismatch reports when the probe port is not one the container
// declares, which is the most common cause of "connection refused".
func portMismatch(c *corev1.Container, pr *corev1.Probe) (string, int32) {
	port := probePort(pr)
	if port == nil || len(c.Ports) == 0 {
		return "", 0
	}
	if port.Type == intstr.String {
		for _, p := range c.Ports {
			if p.Name == port.StrVal {
				return "", 0
			}
		}
		return fmt.Sprintf("the probe uses the named port %q, but the container has no port with that name", port.StrVal), c.Ports[0].ContainerPort
	}
	for _, p := range c.Ports {
		if p.ContainerPort == port.IntVal {
			return "", 0
		}
	}
	var declared []string
	for _, p := range c.Ports {
		declared = append(declared, fmt.Sprintf("%d", p.ContainerPort))
	}
	return fmt.Sprintf("the probe checks port %d, but the container listens on %s", port.IntVal, strings.Join(declared, ", ")), c.Ports[0].ContainerPort
}

func (e *engine) readiness(p *corev1.Pod, cs *corev1.ContainerStatus) *Finding {
	if cs.Ready || cs.State.Running == nil {
		return nil
	}
	return e.probe(p, cs, readinessKind)
}

func (e *engine) liveness(p *corev1.Pod, cs *corev1.ContainerStatus) *Finding {
	return e.probe(p, cs, livenessKind)
}

func (e *engine) startup(p *corev1.Pod, cs *corev1.ContainerStatus) *Finding {
	return e.probe(p, cs, startupKind)
}

func (e *engine) probe(p *corev1.Pod, cs *corev1.ContainerStatus, kind probeKind) *Finding {
	c := findContainer(p, cs.Name)
	if c == nil {
		return nil
	}
	pr := kind.get(c)
	if pr == nil {
		return nil
	}
	evs := e.containerEvents(p, cs.Name, false)
	failures := matchEvents(evs, "Unhealthy", kind.name+" probe failed")
	kills := matchEvents(evs, "Killing", "failed "+strings.ToLower(kind.name)+" probe")
	if len(failures) == 0 && len(kills) == 0 {
		// Without failure events, only report readiness when the container
		// has been running unready for a while (events may have expired).
		if kind.id != IDReadinessProbe || cs.State.Running == nil ||
			e.opts.Now.Sub(cs.State.Running.StartedAt.Time).Seconds() < float64(pr.InitialDelaySeconds+orDefault(pr.PeriodSeconds, 10)*orDefault(pr.FailureThreshold, 3)+60) {
			return nil
		}
	}
	if kind.id == IDLivenessProbe && cs.RestartCount == 0 && len(kills) == 0 {
		return nil // failing occasionally but never killed: not worth reporting
	}

	w := e.workloadOf(p)
	f := &Finding{ID: kind.id, Severity: SeverityWarning}
	if cs.State.Waiting != nil {
		f.Severity = SeverityCritical
		f.Evidence = append(f.Evidence, waitingLine(cs.State.Waiting))
	} else {
		f.Evidence = append(f.Evidence, fmt.Sprintf("State: Running, ready=%t, restarts=%d", cs.Ready, cs.RestartCount))
	}
	if kind.id == IDReadinessProbe && e.isAllUnready(p) {
		f.Severity = SeverityCritical
	}
	if t := cs.LastTerminationState.Terminated; t != nil && kind.id != IDReadinessProbe {
		f.Evidence = append(f.Evidence, terminatedLine(t))
	}
	f.Evidence = append(f.Evidence, kind.name+" probe: "+probeDescription(pr))
	f.Evidence = append(f.Evidence, eventLines(lastN(failures, 2))...)
	f.Evidence = append(f.Evidence, eventLines(lastN(kills, 1))...)

	text := ""
	for _, ev := range failures {
		text += strings.ToLower(ev.Message) + "\n"
	}

	if kind.id == IDReadinessProbe {
		f.Title = fmt.Sprintf("Readiness probe is failing for container %q, so it gets no traffic", cs.Name)
	} else {
		f.Title = fmt.Sprintf("%s probe keeps failing and restarts container %q (%s)", kind.name, cs.Name, plural(int(cs.RestartCount), "restart", "restarts"))
	}

	cause := kind.effect + " "
	mismatch, rightPort := portMismatch(c, pr)
	var probeYAML string
	switch {
	case mismatch != "":
		cause += "The probe is misconfigured: " + mismatch + ", so it can never succeed."
		f.Fix.Summary = fmt.Sprintf("Point the probe at the port the app actually listens on (%d).", rightPort)
		probeYAML = probeSnippet(kind, pr, func(b *strings.Builder) {
			writeProbeTarget(b, pr, intstr.FromInt32(rightPort))
		})
	case strings.Contains(text, "statuscode: 404"):
		cause += "The probe gets HTTP 404: the path " + httpPath(pr) + " does not exist in the application."
		f.Fix.Summary = "Change the probe path to the app's real health endpoint (for example /healthz or /ready)."
		probeYAML = probeSnippet(kind, pr, func(b *strings.Builder) {
			fmt.Fprintf(b, "  httpGet:\n    path: /healthz   # was %s\n    port: %s\n", httpPath(pr), pr.HTTPGet.Port.String())
		})
	case strings.Contains(text, "statuscode: 5"):
		cause += "The app answers the probe with an HTTP 5xx error: it is running, but reports itself unhealthy, usually because a dependency it checks (database, cache, downstream API) is unavailable."
		f.Fix.Summary = "Check the app logs for why its health endpoint fails. Readiness checks may include dependencies; liveness checks should not, or one broken dependency restarts every pod."
		f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s logs %s -c %s --tail=50", p.Namespace, p.Name, cs.Name)}
	case strings.Contains(text, "connection refused"):
		cause += "Nothing is listening on the probed port yet. The app is either still starting (the probe begins too early) or listens on a different port or only on 127.0.0.1."
		f.Fix.Summary = "If the app is slow to start, add a startupProbe so liveness/readiness checks wait for it. Make sure the app binds to 0.0.0.0 on the probed port."
		probeYAML = startupProbeSnippet(pr)
	case strings.Contains(text, "timeout") || strings.Contains(text, "deadline exceeded") || strings.Contains(text, "client.timeout"):
		cause += fmt.Sprintf("The probe times out: the app takes longer than timeoutSeconds=%d to answer. This happens when the app is overloaded, CPU-throttled, or the health check does expensive work.", orDefault(pr.TimeoutSeconds, 1))
		f.Fix.Summary = "Make the health endpoint cheap, give the container more CPU if it is throttled, and raise timeoutSeconds."
		probeYAML = probeSnippet(kind, pr, func(b *strings.Builder) {
			writeProbeTarget(b, pr, *orPort(probePort(pr)))
			fmt.Fprintf(b, "  timeoutSeconds: 5   # was %d\n  failureThreshold: 5\n", orDefault(pr.TimeoutSeconds, 1))
		})
	default:
		cause += "The probe keeps failing; the event message above has the exact error."
		f.Fix.Summary = "Run the probe command yourself inside the container to see why it fails."
		if pr.HTTPGet != nil {
			f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s exec %s -c %s -- wget -qO- http://localhost:%s%s", p.Namespace, p.Name, cs.Name, pr.HTTPGet.Port.String(), pr.HTTPGet.Path)}
		}
	}
	if kind.id == IDLivenessProbe && pr.InitialDelaySeconds < 10 && c.StartupProbe == nil && mismatch == "" {
		cause += fmt.Sprintf(" The liveness probe starts after only %ds and there is no startupProbe, so a slow-starting app is killed before it is up.", pr.InitialDelaySeconds)
		if probeYAML == "" {
			probeYAML = startupProbeSnippet(pr)
			f.Fix.Summary += " Add a startupProbe so the liveness probe only starts once the app is up."
		}
	}
	f.RootCause = cause
	if probeYAML != "" {
		f.Fix.YAML = podSpecYAML(w, fmt.Sprintf("%s:\n  - name: %s\n%s", containerKey(p, cs.Name), cs.Name, indentLines(strings.TrimRight(probeYAML, "\n"), 4)))
	}
	return f
}

// isAllUnready reports whether no pod of the same workload is ready, meaning
// the workload serves no traffic at all.
func (e *engine) isAllUnready(p *corev1.Pod) bool {
	w := e.workloadOf(p)
	if w.Kind == "Pod" {
		return true
	}
	for i := range e.snap.Pods {
		other := &e.snap.Pods[i]
		if other.Namespace != p.Namespace || e.workloadOf(other) != w {
			continue
		}
		for _, c := range other.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
				return false
			}
		}
	}
	return true
}

func httpPath(pr *corev1.Probe) string {
	if pr.HTTPGet == nil || pr.HTTPGet.Path == "" {
		return "/"
	}
	return pr.HTTPGet.Path
}

func orPort(p *intstr.IntOrString) *intstr.IntOrString {
	if p == nil {
		x := intstr.FromInt32(8080)
		return &x
	}
	return p
}

func probeField(kind probeKind) string {
	return strings.ToLower(kind.name[:1]) + kind.name[1:] + "Probe"
}

func probeSnippet(kind probeKind, pr *corev1.Probe, body func(b *strings.Builder)) string {
	var b strings.Builder
	b.WriteString(probeField(kind) + ":\n")
	body(&b)
	return b.String()
}

func writeProbeTarget(b *strings.Builder, pr *corev1.Probe, port intstr.IntOrString) {
	switch {
	case pr.HTTPGet != nil:
		fmt.Fprintf(b, "  httpGet:\n    path: %s\n    port: %s\n", httpPath(pr), port.String())
	case pr.TCPSocket != nil:
		fmt.Fprintf(b, "  tcpSocket:\n    port: %s\n", port.String())
	case pr.GRPC != nil:
		fmt.Fprintf(b, "  grpc:\n    port: %s\n", port.String())
	}
}

func startupProbeSnippet(pr *corev1.Probe) string {
	var b strings.Builder
	b.WriteString("startupProbe:   # gives the app up to 5 minutes to start\n")
	port := orPort(probePort(pr))
	if pr.Exec != nil {
		cmd, _ := json.Marshal(pr.Exec.Command)
		fmt.Fprintf(&b, "  exec:\n    command: %s\n", cmd)
	} else {
		writeProbeTarget(&b, pr, *port)
	}
	b.WriteString("  periodSeconds: 10\n  failureThreshold: 30\n")
	return b.String()
}
