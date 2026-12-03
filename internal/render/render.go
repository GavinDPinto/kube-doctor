// Package render prints findings and pod reports as colored text, Markdown
// or JSON.
package render

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/GavinDPinto/kube-doctor/internal/diagnose"
)

// Format is an output format.
type Format string

// Supported formats.
const (
	FormatText     Format = "text"
	FormatMarkdown Format = "markdown"
	FormatJSON     Format = "json"
)

// ParseFormat accepts a format name and common aliases.
func ParseFormat(s string) (Format, error) {
	switch strings.ToLower(s) {
	case "", "text", "txt", "terminal", "term":
		return FormatText, nil
	case "markdown", "md":
		return FormatMarkdown, nil
	case "json":
		return FormatJSON, nil
	}
	return "", fmt.Errorf("unknown output format %q (want text, markdown or json)", s)
}

// ScanMeta describes the scan that produced a set of findings.
type ScanMeta struct {
	Scope       string   `json:"scope"`
	Source      string   `json:"source"`
	Pods        int      `json:"podsScanned"`
	Deployments int      `json:"deploymentsScanned"`
	Warnings    []string `json:"warnings,omitempty"`
}

// Summary counts findings by severity.
type Summary struct {
	Critical int `json:"critical"`
	Warning  int `json:"warning"`
	Info     int `json:"info"`
}

// Summarize counts findings by severity.
func Summarize(f []diagnose.Finding) Summary {
	var s Summary
	for _, x := range f {
		switch x.Severity {
		case diagnose.SeverityCritical:
			s.Critical++
		case diagnose.SeverityWarning:
			s.Warning++
		default:
			s.Info++
		}
	}
	return s
}

func (s Summary) String() string {
	return fmt.Sprintf("%d critical, %d warning, %d info", s.Critical, s.Warning, s.Info)
}

// Options controls rendering.
type Options struct {
	Format Format
	Color  bool
	// Width wraps prose in text output. 0 means 100.
	Width int
}

// ScanReport is the JSON document for `scan -o json`.
type ScanReport struct {
	ScanMeta
	Summary  Summary            `json:"summary"`
	Findings []diagnose.Finding `json:"findings"`
}

// Scan writes a scan report.
func Scan(w io.Writer, meta ScanMeta, findings []diagnose.Finding, opts Options) error {
	if findings == nil {
		findings = []diagnose.Finding{}
	}
	switch opts.Format {
	case FormatJSON:
		return writeJSON(w, ScanReport{ScanMeta: meta, Summary: Summarize(findings), Findings: findings})
	case FormatMarkdown:
		return markdownScan(w, meta, findings)
	default:
		return textScan(w, meta, findings, opts)
	}
}

// Pod writes a single-pod report.
func Pod(w io.Writer, r *diagnose.PodReport, opts Options) error {
	switch opts.Format {
	case FormatJSON:
		return writeJSON(w, r)
	case FormatMarkdown:
		return markdownPod(w, r)
	default:
		return textPod(w, r, opts)
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// wrap breaks s into lines of at most width runes, each prefixed by indent.
func wrap(s string, width int, indent string) string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	line := indent
	lineLen := 0
	for _, word := range words {
		if lineLen > 0 && lineLen+1+len(word) > width-len(indent) {
			b.WriteString(line + "\n")
			line = indent
			lineLen = 0
		}
		if lineLen > 0 {
			line += " "
			lineLen++
		}
		line += word
		lineLen += len(word)
	}
	b.WriteString(line)
	return b.String()
}
