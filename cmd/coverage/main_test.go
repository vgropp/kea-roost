package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The sample is a module of its own. Its test is run for real, so that a new Go version
// that cuts its blocks differently shows here.
const sampleCode = `package sample

func Sign(n int) string {
	if n < 0 { // both ways
		return "negative"
	}
	if n == 0 { // always false
		return "zero"
	} else if n > 0 { // always true
		return "positive"
	}
	return "unreachable"
}

func Name(n int) string {
	name := ""
	switch n { // one case, not the other, and no match
	case 1:
		name = "one"
	case 2:
		name = "two"
	}
	switch any(n).(type) { // the default only
	case string:
		name += "?"
	default:
		name += "!"
	}
	return name
}

func Each(list []int, f func(int)) {
	for _, n := range list {
		if n > 1 { // both ways, inside a loop
			f(n)
		}
	}
}

func Try(c chan int) bool {
	select { // one of two
	case <-c:
		return true
	default:
		return false
	}
}
`

const sampleTest = `package sample

import "testing"

func TestSample(t *testing.T) {
	Sign(-1)
	Sign(1)
	Name(1)
	Name(3)
	Each([]int{1, 2}, func(int) {})
	Try(nil)
}
`

// sample writes the module and returns its folder and the profile of its test.
func sample(t *testing.T, mode string) (dir, profile string) {
	t.Helper()
	dir = t.TempDir()
	for name, text := range map[string]string{"go.mod": "module example.org/sample\n\ngo 1.26\n", "pkg/sample.go": sampleCode, "pkg/sample_test.go": sampleTest} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	profile = filepath.Join(dir, "coverage.out")
	cmd := exec.Command("go", "test", "-covermode="+mode, "-coverprofile="+profile, "./...")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return dir, profile
}

func TestBranches(t *testing.T) {
	dir, profile := sample(t, "atomic")
	summary := filepath.Join(dir, "summary.md")
	var out strings.Builder
	err := run(profile, dir, summary, &out)
	// Sign: 2 of 2, 1 of 2, 1 of 2. Name: 2 of 3, then 1 of 2. Each: 2 of 2. Try: 1 of 2.
	if want := "| pkg | 76.2 % of 21 | 66.7 % of 15 |"; !strings.Contains(out.String(), want) {
		t.Errorf("want %s in\n%s", want, out.String())
	}
	if err == nil || !strings.Contains(err.Error(), "66.7 % of the branches, at least 80 %") {
		t.Errorf("too few branches: %v", err)
	}
	if text, _ := os.ReadFile(summary); !strings.Contains(string(text), "| pkg |") {
		t.Errorf("summary %q", text)
	}

	// a second test binary that took the missing ways adds its runs
	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	_, blocks, _ := strings.Cut(string(data), "\n")
	var more strings.Builder
	for line := range strings.Lines(blocks) {
		if fields := strings.Fields(line); fields[2] == "0" {
			more.WriteString(fields[0] + " " + fields[1] + " 1\n")
		}
	}
	if err := os.WriteFile(profile, []byte(string(data)+more.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(profile, dir, "", &out); err != nil || !strings.Contains(out.String(), "::notice title=Test coverage::100.0 % of the statements") {
		t.Errorf("merged: %v\n%s", err, out.String())
	}
}

func TestUnusableProfiles(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct{ text, want string }{
		"empty":       {"mode: atomic\n", "empty"},
		"without run": {"mode: set\nexample.org/sample/a.go:1.1,2.2 1 1\n", "-covermode=atomic"},
		"no position": {"mode: atomic\nnonsense\n", "unknown line"},
		"no numbers":  {"mode: atomic\na.go:x\n", "unknown line"},
		"no go.mod":   {"mode: atomic\na.go:1.1,2.2 1 1\n", "go.mod"},
	} {
		file := filepath.Join(dir, "profile")
		if err := os.WriteFile(file, []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := run(file, dir, "", &strings.Builder{}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := run(filepath.Join(dir, "missing"), dir, "", &strings.Builder{}); err == nil {
		t.Error("a missing profile was accepted")
	}
}
