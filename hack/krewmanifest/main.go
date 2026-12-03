// Command krewmanifest renders .krew.yaml for a release: it fills in the tag
// and the sha256 of every archive from GoReleaser's checksums.txt.
//
//	go run ./hack/krewmanifest -tag v0.1.0 -checksums dist/checksums.txt > dist/doctor.yaml
//
// The template uses the same syntax as krew-release-bot.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"text/template"
)

func main() {
	tag := flag.String("tag", "", "release tag, e.g. v0.1.0")
	checksums := flag.String("checksums", "dist/checksums.txt", "GoReleaser checksums file")
	tmpl := flag.String("template", ".krew.yaml", "manifest template")
	flag.Parse()
	if err := run(os.Stdout, *tmpl, *checksums, *tag); err != nil {
		fmt.Fprintln(os.Stderr, "krewmanifest:", err)
		os.Exit(1)
	}
}

func run(w io.Writer, tmplPath, checksumsPath, tag string) error {
	if tag == "" {
		return fmt.Errorf("-tag is required")
	}
	src, err := os.ReadFile(tmplPath)
	if err != nil {
		return err
	}
	sums, err := readChecksums(checksumsPath)
	if err != nil {
		return err
	}
	out, err := Render(string(src), tag, sums)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, out)
	return err
}

func readChecksums(p string) (map[string]string, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sums := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 {
			sums[fields[1]] = fields[0]
		}
	}
	return sums, sc.Err()
}

type data struct{ TagName string }

// Render executes the manifest template.
func Render(src, tag string, sums map[string]string) (string, error) {
	funcs := template.FuncMap{
		"trimPrefix": func(prefix, s string) string { return strings.TrimPrefix(s, prefix) },
	}
	funcs["addURIAndSha"] = func(urlTmpl, tag string) (string, error) {
		u, err := execute(urlTmpl, tag, funcs)
		if err != nil {
			return "", err
		}
		sum, ok := sums[path.Base(u)]
		if !ok {
			return "", fmt.Errorf("no checksum for %s", path.Base(u))
		}
		// Quote the sum: an all-digit or "1e5..." hash would otherwise parse as a number.
		return fmt.Sprintf("uri: %s\n    sha256: %q", u, sum), nil
	}
	return execute(src, tag, funcs)
}

func execute(src, tag string, funcs template.FuncMap) (string, error) {
	t, err := template.New("manifest").Funcs(funcs).Option("missingkey=error").Parse(src)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, data{TagName: tag}); err != nil {
		return "", err
	}
	return b.String(), nil
}
