package diagnose

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// logHint is a known log pattern with an explanation and a fix.
type logHint struct {
	patterns []string
	cause    string
	fix      string
}

var logHints = []logHint{
	{
		patterns: []string{"exec format error"},
		cause:    "the image was built for a different CPU architecture than the node (for example arm64 vs amd64)",
		fix:      "Build a multi-arch image (docker buildx build --platform linux/amd64,linux/arm64) or schedule the pod onto nodes with a matching kubernetes.io/arch label.",
	},
	{
		patterns: []string{"address already in use", "eaddrinuse"},
		cause:    "the application tries to listen on a port that is already taken inside the pod, often by a sidecar or a second process",
		fix:      "Make each container in the pod listen on a different port, and check that the app is not started twice.",
	},
	{
		patterns: []string{"permission denied", "eacces", "operation not permitted"},
		cause:    "the process is not allowed to read, write or execute a file it needs, usually because the container runs as a non-root user or with a read-only root filesystem",
		fix:      "Make the files the app needs owned or readable by the container user (set securityContext.fsGroup for mounted volumes), or mount an emptyDir for paths the app must write to.",
	},
	{
		patterns: []string{"connection refused", "econnrefused", "no such host", "could not connect", "connection timed out", "i/o timeout", "dial tcp"},
		cause:    "the application cannot reach a service it depends on (a database, cache or API) and exits at startup",
		fix:      "Check that the dependency is running and its Service name, port and credentials in the app's configuration are right. Consider retrying with back-off at startup instead of exiting.",
	},
	{
		patterns: []string{"no such file or directory", "filenotfounderror", "enoent", "cannot find module", "could not find or load main class"},
		cause:    "the application expects a file that is not in the image or not mounted where it looks",
		fix:      "Check the paths in the command, args and volumeMounts against the image contents (kubectl debug or docker run --entrypoint sh <image>).",
	},
	{
		patterns: []string{"outofmemoryerror", "java heap space", "out of memory", "cannot allocate memory"},
		cause:    "the application ran out of memory inside its own runtime limits",
		fix:      "Raise the runtime heap limit (for example -XX:MaxRAMPercentage=75 for the JVM) and the container memory limit together.",
	},
	{
		patterns: []string{"environment variable", "env var", "is not set", "is required", "missing required", "keyerror", "undefined variable"},
		cause:    "a required setting (usually an environment variable) is missing or empty",
		fix:      "Add the missing setting to the container's env or envFrom, from a ConfigMap or Secret.",
	},
	{
		patterns: []string{"panic:", "traceback (most recent call last)", "unhandled exception", "uncaught exception", "fatal error", "segmentation fault"},
		cause:    "the application hit an unhandled error and crashed; the stack trace in the logs points at the code that failed",
		fix:      "Fix the error shown in the stack trace, or the input/configuration that triggers it, and roll out a new image.",
	},
}

func matchLogHint(text string) (*logHint, string) {
	lines := strings.Split(text, "\n")
	for hi := range logHints {
		h := &logHints[hi]
		// Prefer the last matching line: it is usually the fatal one.
		for i := len(lines) - 1; i >= 0; i-- {
			low := strings.ToLower(lines[i])
			for _, pat := range h.patterns {
				if strings.Contains(low, pat) {
					return h, strings.TrimSpace(lines[i])
				}
			}
		}
	}
	return nil, ""
}

// fetchLogs returns the log of the last crashed run, or the current one.
func (e *engine) fetchLogs(p *corev1.Pod, container string, previous bool) (string, string) {
	if e.opts.Logs == nil {
		if e.snap.Offline {
			return "", "Logs are not part of an offline dump; run the kubectl logs command below against the cluster."
		}
		return "", ""
	}
	logs, err := e.opts.Logs.Logs(e.ctx, p.Namespace, p.Name, container, previous, e.opts.LogTail)
	if err != nil && previous {
		logs, err = e.opts.Logs.Logs(e.ctx, p.Namespace, p.Name, container, false, e.opts.LogTail)
	}
	if err != nil {
		return "", fmt.Sprintf("Could not fetch logs: %v", err)
	}
	return logs, ""
}

func terminatedLine(t *corev1.ContainerStateTerminated) string {
	s := fmt.Sprintf("Last state: Terminated (reason %s, exit code %d", t.Reason, t.ExitCode)
	if t.Signal != 0 {
		s += fmt.Sprintf(", signal %d", t.Signal)
	}
	s += ")"
	if m := strings.TrimSpace(t.Message); m != "" {
		if strings.Contains(m, "\n") || len(m) > 160 {
			s += fmt.Sprintf(" with a %d-line termination message", len(strings.Split(m, "\n")))
		} else {
			s += ": " + m
		}
	}
	return s
}

func waitingLine(w *corev1.ContainerStateWaiting) string {
	s := "State: Waiting (" + w.Reason + ")"
	if m := strings.TrimSpace(w.Message); m != "" {
		s += ": " + oneLine(m)
	}
	return s
}

func (e *engine) crashLoop(p *corev1.Pod, cs *corev1.ContainerStatus) *Finding {
	w := e.workloadOf(p)
	f := &Finding{
		ID:       IDCrashLoopBackOff,
		Severity: SeverityCritical,
		Title:    fmt.Sprintf("Container %q keeps crashing (CrashLoopBackOff, %s)", cs.Name, plural(int(cs.RestartCount), "restart", "restarts")),
	}
	f.Evidence = append(f.Evidence, waitingLine(cs.State.Waiting))

	cause := "The container starts and then exits"
	t := cs.LastTerminationState.Terminated
	if t != nil {
		f.Evidence = append(f.Evidence, terminatedLine(t))
		f.Title = fmt.Sprintf("Container %q keeps crashing (exit code %d, %s)", cs.Name, t.ExitCode, plural(int(cs.RestartCount), "restart", "restarts"))
		cause += ": " + exitCodeMeaning(t.ExitCode, t.Signal)
	}
	cause += ". Kubernetes restarts it with a growing delay (up to 5 minutes), which is what CrashLoopBackOff means."
	f.Evidence = append(f.Evidence, fmt.Sprintf("Restart count: %d", cs.RestartCount))
	f.Evidence = append(f.Evidence, eventLines(lastN(matchEvents(e.containerEvents(p, cs.Name, false), "BackOff"), 1))...)

	logs, note := e.fetchLogs(p, cs.Name, true)
	f.Logs = logs
	if logs == "" && t != nil && strings.Contains(strings.TrimSpace(t.Message), "\n") {
		// With terminationMessagePolicy: FallbackToLogsOnError the kubelet
		// stores the log tail of the crashed run in the termination message.
		f.Logs = strings.TrimSpace(t.Message)
		if note != "" && !e.snap.Offline {
			f.Evidence = append(f.Evidence, note)
		}
		note = "Log lines below come from the container's termination message (the tail of the crashed run)."
	}
	if note != "" {
		f.Evidence = append(f.Evidence, note)
	}
	text := logs
	if t != nil {
		text = t.Message + "\n" + logs
	}
	hint, line := matchLogHint(text)

	logsCmd := fmt.Sprintf("kubectl -n %s logs %s -c %s --previous --tail=50", p.Namespace, p.Name, cs.Name)
	f.Fix.Commands = []string{logsCmd}

	switch {
	case hint != nil:
		f.Evidence = append(f.Evidence, "Log: "+oneLine(line))
		cause += " The logs show that " + hint.cause + "."
		f.Fix.Summary = hint.fix
	case t != nil && t.ExitCode == 0:
		f.Fix.Summary = "The main process must stay in the foreground. If this is a one-off task, run it as a Job instead of a Deployment; otherwise make sure the command does not daemonize or exit (for example nginx -g 'daemon off;')."
	case t != nil && (t.ExitCode == 126 || t.ExitCode == 127):
		c := findContainer(p, cs.Name)
		if c != nil {
			f.Evidence = append(f.Evidence, fmt.Sprintf("Configured command: %v args: %v (image %s)", c.Command, c.Args, c.Image))
		}
		f.Fix.Summary = "Point command/args at an executable that exists in the image, or remove them to use the image's default ENTRYPOINT."
		f.Fix.YAML = podSpecYAML(w, fmt.Sprintf("containers:\n  - name: %s\n    command: [\"/app/server\"]   # must exist in the image and be executable\n    args: [\"--port=8080\"]", cs.Name))
	default:
		f.Fix.Summary = "Read the logs from the crashed run, fix the error in the application or its configuration, then roll out again."
	}
	f.RootCause = cause
	if w.Kind == "Deployment" {
		f.Fix.Commands = append(f.Fix.Commands, fmt.Sprintf("kubectl -n %s rollout restart deployment/%s   # after fixing the config", p.Namespace, w.Name))
	}
	return f
}

func (e *engine) containerWaiting(p *corev1.Pod, cs *corev1.ContainerStatus) *Finding {
	w := cs.State.Waiting
	f := &Finding{
		ID:        IDContainerWaiting,
		Severity:  SeverityCritical,
		Title:     fmt.Sprintf("Container %q cannot start (%s)", cs.Name, w.Reason),
		RootCause: "The container runtime could not create or start the container.",
		Evidence:  []string{waitingLine(w)},
	}
	f.Evidence = append(f.Evidence, eventLines(lastN(matchEvents(e.containerEvents(p, cs.Name, false), "Failed"), 2))...)
	msg := strings.ToLower(w.Message)
	switch {
	case strings.Contains(msg, "executable file not found") || strings.Contains(msg, "no such file or directory"):
		f.RootCause = "The command configured for the container does not exist in the image."
		f.Fix.Summary = "Fix command/args to point at a binary that exists in the image, or remove them to use the image's ENTRYPOINT."
	case strings.Contains(msg, "permission denied"):
		f.RootCause = "The container's command is not executable or the runtime lacks permission to start it."
		f.Fix.Summary = "Make the entrypoint executable in the image (chmod +x) or check securityContext settings."
	default:
		f.Fix.Summary = "Read the message above and the pod events (kubectl describe pod) for the runtime error."
	}
	f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s describe pod %s", p.Namespace, p.Name)}
	return f
}

func (e *engine) podFailed(p *corev1.Pod) *Finding {
	f := &Finding{
		ID:       IDPodFailed,
		Severity: SeverityWarning,
		Title:    "Pod has failed",
		Evidence: []string{fmt.Sprintf("Phase: Failed, reason: %s, message: %s", p.Status.Reason, oneLine(p.Status.Message))},
	}
	switch p.Status.Reason {
	case "Evicted":
		f.Title = "Pod was evicted from its node"
		f.RootCause = "The kubelet evicted the pod because the node ran low on a resource (memory, disk or PIDs). Pods using more than they request are evicted first."
		f.Fix.Summary = "Set requests close to real usage so the scheduler places the pod on a node with room, and clean up the node's disk if the message mentions ephemeral-storage. Evicted pods are not deleted automatically."
		f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s delete pod %s", p.Namespace, p.Name)}
	default:
		f.RootCause = "All containers in the pod have terminated and at least one failed."
		f.Fix.Summary = "Inspect the container exit codes and logs to see why it failed."
		f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s describe pod %s", p.Namespace, p.Name)}
	}
	return f
}

func (e *engine) notReady(p *corev1.Pod) *Finding {
	if p.Status.Phase != corev1.PodRunning {
		return nil
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status != corev1.ConditionTrue {
			// Pods marked not-ready only because of a readiness gate or
			// containers still starting are reported as info.
			f := &Finding{
				ID:        IDPodNotReady,
				Severity:  SeverityInfo,
				Title:     "Pod is running but not ready",
				RootCause: "The pod is not passing its readiness checks yet, so Services do not send it traffic.",
				Evidence:  []string{fmt.Sprintf("Condition Ready=%s reason=%s %s", c.Status, c.Reason, oneLine(c.Message))},
				Fix: Fix{
					Summary:  "If this lasts more than a few minutes, check the pod events and readiness gates.",
					Commands: []string{fmt.Sprintf("kubectl -n %s describe pod %s", p.Namespace, p.Name)},
				},
			}
			return f
		}
	}
	return nil
}
