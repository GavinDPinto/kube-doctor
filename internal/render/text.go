package render

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/fatih/color"

	"github.com/GavinDPinto/kube-doctor/internal/diagnose"
)

type palette struct {
	critical, warning, info, bold, dim, cmd, yaml, ok, heading func(a ...any) string
}

func newPalette(enabled bool) palette {
	mk := func(attrs ...color.Attribute) func(a ...any) string {
		if !enabled {
			return fmt.Sprint
		}
		c := color.New(attrs...)
		c.EnableColor()
		return c.SprintFunc()
	}
	return palette{
		critical: mk(color.FgHiRed, color.Bold),
		warning:  mk(color.FgHiYellow, color.Bold),
		info:     mk(color.FgHiCyan, color.Bold),
		bold:     mk(color.Bold),
		dim:      mk(color.Faint),
		cmd:      mk(color.FgGreen),
		yaml:     mk(color.FgHiBlue),
		ok:       mk(color.FgHiGreen, color.Bold),
		heading:  mk(color.Bold, color.Underline),
	}
}

func (p palette) severity(s diagnose.Severity) string {
	label := fmt.Sprintf("%-8s", strings.ToUpper(s.String()))
	switch s {
	case diagnose.SeverityCritical:
		return p.critical(label)
	case diagnose.SeverityWarning:
		return p.warning(label)
	default:
		return p.info(label)
	}
}

func width(opts Options) int {
	if opts.Width > 0 {
		return opts.Width
	}
	return 100
}

func textScan(w io.Writer, meta ScanMeta, findings []diagnose.Finding, opts Options) error {
	p := newPalette(opts.Color)
	sum := Summarize(findings)
	fmt.Fprintf(w, "%s  %s · source: %s\n", p.bold("kube-doctor scan"), meta.Scope, meta.Source)
	fmt.Fprintf(w, "Scanned %s and %s: ", count(meta.Pods, "pod"), count(meta.Deployments, "deployment"))
	if len(findings) == 0 {
		fmt.Fprintf(w, "%s\n", p.ok("no problems found"))
	} else {
		fmt.Fprintf(w, "%s, %s, %s\n",
			p.critical(fmt.Sprintf("%d critical", sum.Critical)),
			p.warning(fmt.Sprintf("%d warning", sum.Warning)),
			p.info(fmt.Sprintf("%d info", sum.Info)))
	}
	for _, warn := range meta.Warnings {
		fmt.Fprintf(w, "%s %s\n", p.warning("note:"), warn)
	}
	for i, f := range findings {
		fmt.Fprintln(w)
		writeTextFinding(w, i+1, f, p, width(opts))
	}
	return nil
}

func writeTextFinding(w io.Writer, n int, f diagnose.Finding, p palette, width int) {
	const ind = "   "
	fmt.Fprintf(w, "%s %s %s  %s\n", p.dim(fmt.Sprintf("%2d.", n)), p.severity(f.Severity), p.bold(f.Resource.String()), p.dim("["+f.ID+"]"))
	fmt.Fprintf(w, "%s%s\n", ind, p.bold(f.Title))
	var meta []string
	if f.Owner != "" {
		meta = append(meta, "owner: "+f.Owner)
	}
	if len(f.AlsoAffects) > 0 {
		meta = append(meta, fmt.Sprintf("also affects %d more: %s", len(f.AlsoAffects), strings.Join(f.AlsoAffects, ", ")))
	}
	if len(meta) > 0 {
		fmt.Fprintf(w, "%s%s\n", ind, p.dim(strings.Join(meta, " · ")))
	}

	fmt.Fprintf(w, "\n%s%s\n", ind, p.heading("Why"))
	fmt.Fprintln(w, wrap(f.RootCause, width, ind+"  "))

	if len(f.Evidence) > 0 {
		fmt.Fprintf(w, "\n%s%s\n", ind, p.heading("Evidence"))
		for _, e := range f.Evidence {
			fmt.Fprintf(w, "%s  • %s\n", ind, e)
		}
	}
	if f.Logs != "" {
		fmt.Fprintf(w, "\n%s%s\n", ind, p.heading("Last log lines"))
		for _, l := range strings.Split(f.Logs, "\n") {
			fmt.Fprintf(w, "%s  %s %s\n", ind, p.dim("│"), l)
		}
	}
	fmt.Fprintf(w, "\n%s%s\n", ind, p.heading("Fix"))
	fmt.Fprintln(w, wrap(f.Fix.Summary, width, ind+"  "))
	for _, c := range f.Fix.Commands {
		fmt.Fprintf(w, "%s  %s\n", ind, p.cmd("$ "+c))
	}
	if f.Fix.YAML != "" {
		fmt.Fprintln(w)
		for _, l := range strings.Split(f.Fix.YAML, "\n") {
			fmt.Fprintf(w, "%s  %s\n", ind, p.yaml(l))
		}
	}
}

func textPod(w io.Writer, r *diagnose.PodReport, opts Options) error {
	p := newPalette(opts.Color)
	status := p.ok(r.Status)
	if !r.Healthy {
		status = p.critical(r.Status)
	}
	fmt.Fprintf(w, "%s %s/%s  %s\n", p.bold("Pod"), r.Namespace, r.Name, status)
	kv := [][2]string{{"Phase", r.Phase}, {"Node", r.Node}, {"IP", r.IP}, {"QoS class", r.QoSClass}, {"Age", r.Age}, {"Owner", r.Owner}}
	for _, x := range kv {
		if x[1] != "" {
			fmt.Fprintf(w, "  %-10s %s\n", x[0]+":", x[1])
		}
	}

	if len(r.Conditions) > 0 {
		fmt.Fprintf(w, "\n%s\n", p.heading("Conditions"))
		for _, c := range r.Conditions {
			line := fmt.Sprintf("  %-16s %-6s", c.Type, c.Status)
			if c.Reason != "" {
				line += " " + c.Reason
			}
			if c.Message != "" {
				line += ": " + c.Message
			}
			fmt.Fprintln(w, line)
		}
	}

	fmt.Fprintf(w, "\n%s\n", p.heading("Containers"))
	for _, c := range r.Containers {
		kind := ""
		if c.Init {
			kind = " (init)"
		}
		fmt.Fprintf(w, "  %s%s  %s\n", p.bold(c.Name), kind, p.dim(c.Image))
		fmt.Fprintf(w, "    state:    %s\n", c.State)
		fmt.Fprintf(w, "    ready:    %t, restarts: %d\n", c.Ready, c.Restarts)
		if c.LastState != "" {
			fmt.Fprintf(w, "    last:     %s\n", c.LastState)
		}
		if len(c.Requests) > 0 || len(c.Limits) > 0 {
			fmt.Fprintf(w, "    requests: %s   limits: %s\n", resourceLine(c.Requests), resourceLine(c.Limits))
		}
		for _, pr := range c.Probes {
			fmt.Fprintf(w, "    probe:    %s\n", pr)
		}
	}

	fmt.Fprintf(w, "\n%s\n", p.heading("Events"))
	if len(r.Events) == 0 {
		fmt.Fprintln(w, "  (none)")
	}
	for _, e := range r.Events {
		typ := e.Type
		if typ == "Warning" {
			typ = p.warning(fmt.Sprintf("%-7s", typ))
		} else {
			typ = fmt.Sprintf("%-7s", typ)
		}
		count := ""
		if e.Count > 1 {
			count = fmt.Sprintf(" (x%d)", e.Count)
		}
		fmt.Fprintf(w, "  %-5s %s %-18s %s%s\n", e.Age, typ, e.Reason, e.Message, count)
	}

	fmt.Fprintf(w, "\n%s\n", p.heading("Diagnosis"))
	if r.Healthy {
		fmt.Fprintf(w, "  %s\n", p.ok("No problems found: the pod looks healthy."))
		return nil
	}
	for i, f := range r.Findings {
		fmt.Fprintln(w)
		writeTextFinding(w, i+1, f, p, width(opts))
	}
	return nil
}

func resourceLine(m map[string]string) string {
	if len(m) == 0 {
		return "-"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, ",")
}
