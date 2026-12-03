package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/GavinDPinto/kube-doctor/internal/diagnose"
	"github.com/GavinDPinto/kube-doctor/internal/render"
)

func newScanCommand(o *rootOptions) *cobra.Command {
	var minSeverity, failOn string
	cmd := &cobra.Command{
		Use:   "scan",
		Short: "Find unhealthy pods and deployments and explain how to fix them",
		Example: `  kube-doctor scan                      # current namespace
  kube-doctor scan -n shop              # one namespace
  kube-doctor scan -A -o markdown       # all namespaces, Markdown report
  kube-doctor scan -A --fail-on warning # exit 2 if anything is wrong (for CI)
  kube-doctor scan --from-file dump.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ropts, err := o.renderOptions(cmd)
			if err != nil {
				return err
			}
			min, err := diagnose.ParseSeverity(minSeverity)
			if err != nil {
				return err
			}
			var fail *diagnose.Severity
			if failOn != "" && failOn != "none" {
				s, err := diagnose.ParseSeverity(failOn)
				if err != nil {
					return fmt.Errorf("--fail-on: %w", err)
				}
				fail = &s
			}
			ns, err := o.namespace(cmd)
			if err != nil {
				return err
			}
			l, err := o.load(cmd.Context(), ns)
			if err != nil {
				return err
			}
			findings := diagnose.Filter(diagnose.Scan(cmd.Context(), l.snap, l.opts), min)

			meta := render.ScanMeta{Scope: scopeString(ns), Source: l.source, Warnings: l.snap.Warnings}
			for _, p := range l.snap.Pods {
				if ns == "" || p.Namespace == ns {
					meta.Pods++
				}
			}
			for _, d := range l.snap.Deployments {
				if ns == "" || d.Namespace == ns {
					meta.Deployments++
				}
			}
			if err := render.Scan(o.deps.Stdout, meta, findings, ropts); err != nil {
				return err
			}
			if fail != nil {
				for _, f := range findings {
					if f.Severity >= *fail {
						return exitError{code: ExitFindings}
					}
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&o.allNamespaces, "all-namespaces", "A", false, "scan all namespaces")
	cmd.Flags().StringVar(&minSeverity, "severity", "info", "only report findings at or above this severity: info, warning or critical")
	cmd.Flags().StringVar(&failOn, "fail-on", "none", fmt.Sprintf("exit with status %d if a finding at or above this severity is found: none, info, warning or critical", ExitFindings))
	return cmd
}

func newExplainCommand(o *rootOptions) *cobra.Command {
	explain := &cobra.Command{
		Use:   "explain pod NAME",
		Short: "Deep report for a single resource",
		Long:  "Explain prints everything kube-doctor knows about one pod: status, containers, resources, probes, events and a full diagnosis.",
		Example: `  kube-doctor explain pod api-7d4b9c6f5-x2k9p -n shop
  kube-doctor explain pod/api-7d4b9c6f5-x2k9p -n shop -o markdown`,
		Args: func(cmd *cobra.Command, args []string) error {
			if _, _, err := parseExplainArgs(args); err != nil {
				return err
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			_, name, _ := parseExplainArgs(args)
			return o.explainPod(cmd, name)
		},
	}
	pod := &cobra.Command{
		Use:     "pod NAME",
		Aliases: []string{"pods", "po"},
		Short:   "Deep report for a single pod",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.explainPod(cmd, args[0])
		},
	}
	explain.AddCommand(pod)
	return explain
}

// parseExplainArgs accepts "pod/NAME" (the "pod NAME" form is a subcommand).
func parseExplainArgs(args []string) (kind, name string, err error) {
	if len(args) == 1 {
		if k, n, ok := strings.Cut(args[0], "/"); ok && n != "" {
			switch strings.ToLower(k) {
			case "pod", "pods", "po":
				return "pod", n, nil
			}
			return "", "", fmt.Errorf("explain supports pods only, got %q", k)
		}
	}
	return "", "", fmt.Errorf("usage: explain pod NAME (or explain pod/NAME)")
}

func (o *rootOptions) explainPod(cmd *cobra.Command, name string) error {
	ropts, err := o.renderOptions(cmd)
	if err != nil {
		return err
	}
	ns, err := o.namespace(cmd)
	if err != nil {
		return err
	}
	l, err := o.load(cmd.Context(), ns)
	if err != nil {
		return err
	}
	p, err := diagnose.FindPod(l.snap, ns, name)
	if err != nil {
		return err
	}
	report := diagnose.ExplainPod(cmd.Context(), l.snap, p, l.opts)
	return render.Pod(o.deps.Stdout, report, ropts)
}
