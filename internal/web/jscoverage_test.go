//go:build e2e

package web_test

import (
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/profiler"
	"github.com/chromedp/chromedp"
)

// scriptCoverage is what all browser tests together ran of one script.
type scriptCoverage struct {
	ran []bool // per character
	// blocks are the starts of functions and of the ways a condition can go. Chromium
	// names a block only if it ran more or less often than the code around it, so the
	// share of covered blocks is rather too low than too high.
	blocks map[[2]int64]bool
}

var (
	scriptsMu sync.Mutex
	scripts   = map[string]*scriptCoverage{}
)

// recordCoverage counts what the page of a test runs until the test ends.
func recordCoverage(b *browser) {
	b.t.Helper()
	yes := true
	if _, err := chromedp.Call(b.ctx, profiler.Enable, cdp.Empty{}); err != nil {
		b.t.Fatal(err)
	}
	if _, err := chromedp.Call(b.ctx, profiler.StartPreciseCoverage, profiler.StartPreciseCoverageParams{CallCount: &yes, Detailed: &yes}); err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() {
		taken, err := chromedp.Call(b.ctx, profiler.TakePreciseCoverage, cdp.Empty{})
		if err != nil {
			b.t.Logf("no JavaScript coverage: %v", err)
			return
		}
		scriptsMu.Lock()
		defer scriptsMu.Unlock()
		for _, script := range taken.Result {
			if strings.HasPrefix(script.URL, b.url+"/") && strings.HasSuffix(script.URL, ".js") {
				addScript(path.Base(script.URL), script.Functions)
			}
		}
	})
}

// addScript merges one load of a script. The ranges of a function come from the outside
// in, and so do the functions, so that the innermost count of a character is the last.
func addScript(name string, functions []*profiler.FunctionCoverage) {
	s := scripts[name]
	if s == nil {
		s = &scriptCoverage{blocks: map[[2]int64]bool{}}
		scripts[name] = s
	}
	var ran []bool
	for _, f := range functions {
		for _, r := range f.Ranges {
			if n := int(r.EndOffset) - len(ran); n > 0 {
				ran = append(ran, make([]bool, n)...)
			}
			for i := r.StartOffset; i < r.EndOffset; i++ {
				ran[i] = r.Count > 0
			}
			s.blocks[[2]int64{r.StartOffset, r.EndOffset}] = true
		}
	}
	if n := len(ran) - len(s.ran); n > 0 {
		s.ran = append(s.ran, make([]bool, n)...)
	}
	for i, r := range ran {
		s.ran[i] = s.ran[i] || r
	}
}

// reportCoverage prints the result, in CI also to the summary of the job.
func reportCoverage() {
	var text strings.Builder
	text.WriteString("## JavaScript run by the browser tests\n\n| Script | Code | Branches and functions |\n|---|---:|---:|\n")
	for _, name := range slices.Sorted(maps.Keys(scripts)) {
		s := scripts[name]
		ran, blocks := 0, 0
		for _, r := range s.ran {
			if r {
				ran++
			}
		}
		for block := range s.blocks {
			if s.ran[block[0]] {
				blocks++
			}
		}
		fmt.Fprintf(&text, "| %s | %.1f %% | %.1f %% of %d |\n", name, 100*float64(ran)/float64(len(s.ran)), 100*float64(blocks)/float64(len(s.blocks)), len(s.blocks))
	}
	fmt.Println(text.String())
	if file := os.Getenv("GITHUB_STEP_SUMMARY"); file != "" {
		f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Println(err)
			return
		}
		defer f.Close()
		fmt.Fprintln(f, text.String())
	}
}

func TestAddScript(t *testing.T) {
	const name = "invented.js"
	t.Cleanup(func() { delete(scripts, name) })
	load := func(inner int64) {
		addScript(name, []*profiler.FunctionCoverage{{Ranges: []*profiler.CoverageRange{{StartOffset: 0, EndOffset: 10, Count: 1}, {StartOffset: 4, EndOffset: 6, Count: inner}}}})
	}
	load(0)
	if s := scripts[name]; s.ran[4] || !s.ran[3] || !s.ran[6] || len(s.blocks) != 2 {
		t.Errorf("after one load: %+v", s)
	}
	load(2)
	load(0)
	if !scripts[name].ran[4] {
		t.Error("a block that ran in one load counts as not covered")
	}
}
