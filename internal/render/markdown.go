package render

import (
	"fmt"
	"io"
	"strings"

	"github.com/GavinDPinto/kube-doctor/internal/diagnose"
)

func mdSeverity(s diagnose.Severity) string {
	switch s {
	case diagnose.SeverityCritical:
		return "🔴 Critical"
	case diagnose.SeverityWarning:
		return "🟡 Warning"
	default:
		return "🔵 Info"
	}
}

func mdEscapeCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.ReplaceAll(s, "\n", " ")
}

func markdownScan(w io.Writer, meta ScanMeta, findings []diagnose.Finding) error {
	sum := Summarize(findings)
	fmt.Fprintf(w, "# kube-doctor report\n\n")
	fmt.Fprintf(w, "- **Scope:** %s\n- **Source:** %s\n- **Scanned:** %s, %s\n- **Findings:** %s\n",
		meta.Scope, meta.Source, count(meta.Pods, "pod"), count(meta.Deployments, "deployment"), sum)
	for _, warn := range meta.Warnings {
		fmt.Fprintf(w, "- **Note:** %s\n", warn)
	}
	if len(findings) == 0 {
		fmt.Fprintf(w, "\n✅ No problems found.\n")
		return nil
	}
	fmt.Fprintf(w, "\n| # | Severity | Resource | Problem |\n|---|---|---|---|\n")
	for i, f := range findings {
		fmt.Fprintf(w, "| %d | %s | `%s` | %s |\n", i+1, mdSeverity(f.Severity), f.Resource.String(), mdEscapeCell(f.Title))
	}
	for i, f := range findings {
		fmt.Fprintln(w)
		writeMarkdownFinding(w, i+1, f, "##")
	}
	return nil
}

func writeMarkdownFinding(w io.Writer, n int, f diagnose.Finding, h string) {
	fmt.Fprintf(w, "%s %d. %s\n\n", h, n, f.Title)
	fmt.Fprintf(w, "%s · `%s` · `%s`", mdSeverity(f.Severity), f.Resource.String(), f.ID)
	if f.Owner != "" {
		fmt.Fprintf(w, " · owner `%s`", f.Owner)
	}
	fmt.Fprintln(w)
	if len(f.AlsoAffects) > 0 {
		fmt.Fprintf(w, "\nAlso affects: %s\n", "`"+strings.Join(f.AlsoAffects, "`, `")+"`")
	}
	fmt.Fprintf(w, "\n**Root cause.** %s\n", f.RootCause)
	if len(f.Evidence) > 0 {
		fmt.Fprintf(w, "\n**Evidence**\n\n```text\n%s\n```\n", strings.Join(f.Evidence, "\n"))
	}
	if f.Logs != "" {
		fmt.Fprintf(w, "\n**Last log lines**\n\n```text\n%s\n```\n", f.Logs)
	}
	fmt.Fprintf(w, "\n**Fix.** %s\n", f.Fix.Summary)
	if len(f.Fix.Commands) > 0 {
		fmt.Fprintf(w, "\n```bash\n%s\n```\n", strings.Join(f.Fix.Commands, "\n"))
	}
	if f.Fix.YAML != "" {
		fmt.Fprintf(w, "\n```yaml\n%s\n```\n", f.Fix.YAML)
	}
}

func markdownPod(w io.Writer, r *diagnose.PodReport) error {
	fmt.Fprintf(w, "# Pod %s/%s\n\n", r.Namespace, r.Name)
	state := "✅ " + r.Status
	if !r.Healthy {
		state = "❌ " + r.Status
	}
	fmt.Fprintf(w, "| Field | Value |\n|---|---|\n| Status | %s |\n| Phase | %s |\n", state, r.Phase)
	for _, kv := range [][2]string{{"Node", r.Node}, {"IP", r.IP}, {"QoS class", r.QoSClass}, {"Age", r.Age}, {"Owner", r.Owner}} {
		if kv[1] != "" {
			fmt.Fprintf(w, "| %s | %s |\n", kv[0], mdEscapeCell(kv[1]))
		}
	}
	if len(r.Conditions) > 0 {
		fmt.Fprintf(w, "\n## Conditions\n\n| Type | Status | Reason | Message |\n|---|---|---|---|\n")
		for _, c := range r.Conditions {
			fmt.Fprintf(w, "| %s | %s | %s | %s |\n", c.Type, c.Status, c.Reason, mdEscapeCell(c.Message))
		}
	}
	fmt.Fprintf(w, "\n## Containers\n\n| Name | Image | State | Ready | Restarts | Requests | Limits |\n|---|---|---|---|---|---|---|\n")
	for _, c := range r.Containers {
		name := c.Name
		if c.Init {
			name += " (init)"
		}
		fmt.Fprintf(w, "| %s | `%s` | %s | %t | %d | %s | %s |\n", name, c.Image, mdEscapeCell(c.State), c.Ready, c.Restarts, resourceLine(c.Requests), resourceLine(c.Limits))
	}
	for _, c := range r.Containers {
		if len(c.Probes) == 0 && c.LastState == "" {
			continue
		}
		fmt.Fprintf(w, "\n**%s**\n\n", c.Name)
		if c.LastState != "" {
			fmt.Fprintf(w, "- Last state: %s\n", c.LastState)
		}
		for _, p := range c.Probes {
			fmt.Fprintf(w, "- Probe: `%s`\n", p)
		}
	}
	fmt.Fprintf(w, "\n## Events\n\n")
	if len(r.Events) == 0 {
		fmt.Fprintln(w, "_No events._")
	} else {
		fmt.Fprintf(w, "| Age | Type | Reason | Count | Message |\n|---|---|---|---|---|\n")
		for _, e := range r.Events {
			fmt.Fprintf(w, "| %s | %s | %s | %d | %s |\n", e.Age, e.Type, e.Reason, max(e.Count, 1), mdEscapeCell(e.Message))
		}
	}
	fmt.Fprintf(w, "\n## Diagnosis\n")
	if r.Healthy {
		fmt.Fprintf(w, "\n✅ No problems found: the pod looks healthy.\n")
		return nil
	}
	for i, f := range r.Findings {
		fmt.Fprintln(w)
		writeMarkdownFinding(w, i+1, f, "###")
	}
	return nil
}
