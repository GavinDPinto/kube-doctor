// Package cli wires kube-doctor's commands together.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/kubernetes"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"

	"github.com/GavinDPinto/kube-doctor/internal/cluster"
	"github.com/GavinDPinto/kube-doctor/internal/diagnose"
	"github.com/GavinDPinto/kube-doctor/internal/render"
)

// Build information, set with -ldflags by GoReleaser.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// ExitFindings is the exit status when --fail-on matched a finding.
const ExitFindings = 2

// exitError carries a specific exit status.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// Deps lets tests swap the cluster connection.
type Deps struct {
	// Client and Metrics, when set, are used instead of building clients
	// from kubeconfig flags.
	Client  kubernetes.Interface
	Metrics metricsclient.Interface
	// Namespace is the default namespace when -n is not given and Client is
	// set. Empty means "default".
	Namespace string
	Stdout    io.Writer
	Stderr    io.Writer
}

type rootOptions struct {
	deps          Deps
	configFlags   *genericclioptions.ConfigFlags
	fromFile      string
	output        string
	colorMode     string
	allNamespaces bool
	logTail       int64
	noLogs        bool
}

// Execute runs the CLI and returns the process exit status.
func Execute() int {
	return Run(context.Background(), os.Args[1:], Deps{})
}

// Run runs the CLI with explicit arguments and dependencies.
func Run(ctx context.Context, args []string, deps Deps) int {
	if deps.Stdout == nil {
		deps.Stdout = os.Stdout
	}
	if deps.Stderr == nil {
		deps.Stderr = os.Stderr
	}
	root := NewRootCommand(deps)
	root.SetArgs(args)
	if err := root.ExecuteContext(ctx); err != nil {
		var ee exitError
		if errors.As(err, &ee) {
			return ee.code
		}
		fmt.Fprintln(deps.Stderr, "Error:", err)
		return 1
	}
	return 0
}

func displayName() string {
	base := filepath.Base(os.Args[0])
	if strings.HasPrefix(base, "kubectl-") || strings.HasPrefix(base, "kubectl_") {
		return "kubectl doctor"
	}
	return "kube-doctor"
}

// NewRootCommand builds the command tree.
func NewRootCommand(deps Deps) *cobra.Command {
	o := &rootOptions{deps: deps, configFlags: genericclioptions.NewConfigFlags(true)}
	name := displayName()
	root := &cobra.Command{
		Use:   "kube-doctor",
		Short: "Diagnose unhealthy Kubernetes workloads and explain the fix in plain English",
		Long: `kube-doctor finds unhealthy pods and deployments, works out why they are
unhealthy (crash loops, image pull errors, OOM kills, scheduling failures,
failing probes, missing config, stuck rollouts) and tells you how to fix it.

It works against a live cluster using your kubeconfig, or offline against a
dump created with:

  kubectl get pods,events,deploy,nodes,pvc -A -o json > dump.json`,
		Example: fmt.Sprintf(`  # Scan the current namespace
  %[1]s scan

  # Scan every namespace and write a Markdown report
  %[1]s scan -A -o markdown > report.md

  # Deep-dive into one pod
  %[1]s explain pod api-7d4b9c6f5-x2k9p -n shop

  # Work offline from a dump
  %[1]s scan --from-file dump.json`, name),
		SilenceUsage:  true,
		SilenceErrors: true,
		Annotations:   map[string]string{cobra.CommandDisplayNameAnnotation: name},
	}
	root.SetOut(deps.Stdout)
	root.SetErr(deps.Stderr)

	pf := root.PersistentFlags()
	o.configFlags.AddFlags(pf)
	pf.StringVar(&o.fromFile, "from-file", "", "read objects from a `kubectl get ... -o json` dump instead of a cluster (- for stdin)")
	pf.StringVarP(&o.output, "output", "o", "text", "output format: text, markdown or json")
	pf.StringVar(&o.colorMode, "color", "auto", "colorize text output: auto, always or never")
	pf.Bool("no-color", false, "disable colors (same as --color=never)")
	pf.Int64Var(&o.logTail, "log-tail", 20, "number of log lines to include for crashing containers")
	pf.BoolVar(&o.noLogs, "no-logs", false, "do not fetch container logs")

	root.AddCommand(newScanCommand(o), newExplainCommand(o), newVersionCommand(o))
	return root
}

func (o *rootOptions) renderOptions(cmd *cobra.Command) (render.Options, error) {
	f, err := render.ParseFormat(o.output)
	if err != nil {
		return render.Options{}, err
	}
	useColor := false
	if noColor, _ := cmd.Flags().GetBool("no-color"); noColor {
		o.colorMode = "never"
	}
	switch o.colorMode {
	case "always":
		useColor = true
	case "never":
	case "auto", "":
		useColor = !color.NoColor && o.deps.Stdout == os.Stdout
	default:
		return render.Options{}, fmt.Errorf("invalid --color %q (want auto, always or never)", o.colorMode)
	}
	return render.Options{Format: f, Color: useColor && f == render.FormatText}, nil
}

// namespace returns the namespace to inspect; "" means all namespaces.
func (o *rootOptions) namespace(cmd *cobra.Command) (string, error) {
	if o.allNamespaces {
		return "", nil
	}
	if f := cmd.Flags().Lookup("namespace"); f != nil && f.Changed {
		return *o.configFlags.Namespace, nil
	}
	if o.fromFile != "" {
		return "", nil // a dump is usually cluster-wide: scan all of it
	}
	if o.deps.Client != nil {
		if o.deps.Namespace != "" {
			return o.deps.Namespace, nil
		}
		return "default", nil
	}
	ns, _, err := o.configFlags.ToRawKubeConfigLoader().Namespace()
	if err != nil {
		return "", err
	}
	return ns, nil
}

type loaded struct {
	snap   *cluster.Snapshot
	source string
	opts   diagnose.Options
}

func (o *rootOptions) load(ctx context.Context, namespace string) (*loaded, error) {
	opts := diagnose.Options{Namespace: namespace, LogTail: o.logTail, Now: now()}
	if o.fromFile != "" {
		snap, err := cluster.LoadFile(o.fromFile)
		if err != nil {
			return nil, err
		}
		src := "file " + o.fromFile
		if o.fromFile == "-" {
			src = "stdin"
		}
		return &loaded{snap: snap, source: src, opts: opts}, nil
	}

	client, metrics, source := o.deps.Client, o.deps.Metrics, "fake clientset"
	if client == nil {
		cfg, err := o.configFlags.ToRESTConfig()
		if err != nil {
			return nil, fmt.Errorf("connecting to the cluster: %w (use --from-file to work offline)", err)
		}
		cfg.Timeout = 30 * time.Second
		if client, err = kubernetes.NewForConfig(cfg); err != nil {
			return nil, err
		}
		if m, err := metricsclient.NewForConfig(cfg); err == nil {
			metrics = m
		}
		source = "cluster"
		if raw, err := o.configFlags.ToRawKubeConfigLoader().RawConfig(); err == nil {
			ctxName := raw.CurrentContext
			if o.configFlags.Context != nil && *o.configFlags.Context != "" {
				ctxName = *o.configFlags.Context
			}
			if ctxName != "" {
				source = "context " + ctxName
			}
		}
	}
	snap, err := cluster.Load(ctx, client, namespace)
	if err != nil {
		return nil, err
	}
	if !o.noLogs {
		opts.Logs = cluster.ClientLogs{Client: client}
	}
	if metrics != nil {
		opts.Usage = cluster.MetricsUsage{Client: metrics}
	}
	return &loaded{snap: snap, source: source, opts: opts}, nil
}

// now honours KUBE_DOCTOR_NOW (RFC 3339) so reports can be reproduced.
func now() time.Time {
	if v := os.Getenv("KUBE_DOCTOR_NOW"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t
		}
	}
	return time.Now()
}

func scopeString(ns string) string {
	if ns == "" {
		return "all namespaces"
	}
	return "namespace " + ns
}

func newVersionCommand(o *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintf(o.deps.Stdout, "kube-doctor %s (commit %s, built %s)\n", Version, Commit, Date)
			return nil
		},
	}
}
