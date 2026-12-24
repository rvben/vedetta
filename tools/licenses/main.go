// Command licenses writes the license texts of the code compiled into the
// Vedetta binaries. The output names modules without versions, so a dependency
// update changes it only when a module or a license text changes.
//
// Run it from the repository root: go run ./tools/licenses -out <file>
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// targets are the platforms and build tags whose dependencies are listed: the
// released binaries, both container images, and the builds in the Makefile.
var targets = []struct{ goos, goarch, cgo, tags string }{
	{"linux", "amd64", "0", ""},
	{"linux", "arm64", "0", ""},
	{"linux", "amd64", "1", "hwaccel"},
	{"linux", "amd64", "1", "cgo_onnxruntime"},
	{"darwin", "arm64", "1", ""},
}

var licenseFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|copyright|notice|patents)([-._].*)?$`)

type module struct{ path, dir string }

func main() {
	out := flag.String("out", "", "file to write")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "licenses: -out is required")
		os.Exit(2)
	}
	text, err := generate()
	if err == nil {
		err = os.WriteFile(*out, text, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "licenses:", err)
		os.Exit(1)
	}
}

func generate() ([]byte, error) {
	modules, err := shippedModules()
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("Vedetta is licensed under the Apache License 2.0. It contains the third-party\n" +
		"software listed below, each under its own license.\n\n" +
		"The source code of a Go module is available from https://proxy.golang.org and\n" +
		"from the location its name refers to.\n")
	printed := map[string]string{}
	if err := section(&b, printed, "Vedetta", "."); err != nil {
		return nil, err
	}
	goroot, err := goOutput(nil, "env", "GOROOT")
	if err != nil {
		return nil, err
	}
	if err := section(&b, printed, "The Go standard library and runtime", strings.TrimSpace(goroot)); err != nil {
		return nil, err
	}
	for _, m := range modules {
		if err := section(&b, printed, m.path, m.dir); err != nil {
			return nil, err
		}
	}
	return b.Bytes(), nil
}

// shippedModules lists every module that provides a package to a target.
func shippedModules() ([]module, error) {
	seen := map[module]bool{}
	for _, t := range targets {
		env := []string{"GOOS=" + t.goos, "GOARCH=" + t.goarch, "CGO_ENABLED=" + t.cgo}
		list, err := goOutput(env, "list", "-tags", t.tags, "-deps",
			"-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Dir}}{{end}}{{end}}", "./cmd/vedetta")
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(list) {
			path, dir, ok := strings.Cut(strings.TrimSpace(line), "\t")
			if !ok {
				continue
			}
			if dir == "" {
				return nil, fmt.Errorf("source of %s is not downloaded", path)
			}
			seen[module{path, dir}] = true
		}
	}
	if len(seen) == 0 {
		return nil, errors.New("go list reported no modules")
	}
	modules := make([]module, 0, len(seen))
	for m := range seen {
		modules = append(modules, m)
	}
	slices.SortFunc(modules, func(a, b module) int { return strings.Compare(a.path, b.path) })
	return modules, nil
}

// section appends the license files in dir. A text that is already in printed is
// referred to instead of repeated. A module without a license is an error,
// because its terms are then unknown.
func section(b *bytes.Buffer, printed map[string]string, name, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	fmt.Fprintf(b, "\n%s\n%s\n", strings.Repeat("=", 78), name)
	hasLicense := false
	for _, e := range entries {
		if e.IsDir() || !licenseFile.MatchString(e.Name()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		upper := strings.ToUpper(e.Name())
		hasLicense = hasLicense || strings.HasPrefix(upper, "LICEN") || strings.HasPrefix(upper, "COPYING")
		fmt.Fprintf(b, "\n--- %s ---\n\n", e.Name())
		text := normalize(string(raw))
		if first, ok := printed[text]; ok {
			fmt.Fprintf(b, "The same text as %s.\n", first)
			continue
		}
		printed[text] = fmt.Sprintf("%s of %s", e.Name(), name)
		b.WriteString(text)
	}
	if !hasLicense {
		return fmt.Errorf("no license file found for %s in %s", name, dir)
	}
	return nil
}

// normalize removes the whitespace differences that do not show in print.
func normalize(text string) string {
	var b strings.Builder
	for line := range strings.Lines(strings.Trim(strings.ReplaceAll(text, "\r\n", "\n"), "\n")) {
		b.WriteString(strings.TrimRight(line, " \t\n") + "\n")
	}
	return b.String()
}

func goOutput(env []string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}
