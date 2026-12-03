package render

import (
	"strings"
	"testing"

	"github.com/GavinDPinto/kube-doctor/internal/diagnose"
)

func TestWrap(t *testing.T) {
	got := wrap("the quick brown fox jumps over the lazy dog", 20, "  ")
	for _, l := range strings.Split(got, "\n") {
		if len(l) > 20 || !strings.HasPrefix(l, "  ") {
			t.Errorf("bad line %q", l)
		}
	}
	if strings.Join(strings.Fields(got), " ") != "the quick brown fox jumps over the lazy dog" {
		t.Errorf("words lost: %q", got)
	}
	if wrap("   ", 10, "") != "" {
		t.Error("blank input should give empty output")
	}
}

func TestParseFormat(t *testing.T) {
	for in, want := range map[string]Format{"": FormatText, "md": FormatMarkdown, "JSON": FormatJSON, "terminal": FormatText} {
		if got, err := ParseFormat(in); err != nil || got != want {
			t.Errorf("ParseFormat(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParseFormat("html"); err == nil {
		t.Error("expected an error")
	}
}

func TestEmptyScan(t *testing.T) {
	var b strings.Builder
	for _, f := range []Format{FormatText, FormatMarkdown, FormatJSON} {
		b.Reset()
		if err := Scan(&b, ScanMeta{Scope: "namespace x", Source: "test", Pods: 1}, nil, Options{Format: f}); err != nil {
			t.Fatal(err)
		}
		out := b.String()
		if !strings.Contains(out, "No problems found") && !strings.Contains(out, "no problems found") && !strings.Contains(out, `"findings": []`) {
			t.Errorf("%s: unexpected output\n%s", f, out)
		}
	}
}

func TestMarkdownEscapesTableCells(t *testing.T) {
	var b strings.Builder
	f := []diagnose.Finding{{ID: "X", Title: "a | b", Resource: diagnose.Resource{Kind: "Pod", Name: "p"}, Fix: diagnose.Fix{Summary: "s"}}}
	if err := Scan(&b, ScanMeta{}, f, Options{Format: FormatMarkdown}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `a \| b`) {
		t.Errorf("pipe not escaped:\n%s", b.String())
	}
}
