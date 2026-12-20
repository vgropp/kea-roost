// Command coverage reports how much of the Go code a test run covered, per package,
// and fails below the minimum. It counts statements and branches:
//
//	go test -covermode=atomic -coverpkg=./... -coverprofile=coverage.out ./...
//	go run ./cmd/coverage coverage.out
//
// Go itself measures statements only, so an if without an else counts as covered even
// if its condition was never false. The branches follow from how often the blocks ran:
// each if has two, the condition held or not, and each case of a switch or select is
// one, as is a switch that matched no case. Loops and the parts of && and || do not
// count.
package main

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// minimum is the share of the statements, and of the branches, that has to be covered.
const minimum = 80.0

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: coverage PROFILE")
		os.Exit(2)
	}
	if err := run(os.Args[1], ".", os.Getenv("GITHUB_STEP_SUMMARY"), os.Stdout); err != nil {
		// GitHub shows such a line on the page of the run
		fmt.Printf("::error title=Test coverage::%v\n", err)
		os.Exit(1)
	}
}

// run reports on a profile of the module in root. The table also goes to the file
// summary, if there is one.
func run(profile, root, summary string, out io.Writer) error {
	f, err := os.Open(profile)
	if err != nil {
		return err
	}
	defer f.Close()
	files, err := readProfile(f)
	if err != nil {
		return err
	}
	module, err := moduleName(filepath.Join(root, "go.mod"))
	if err != nil {
		return err
	}
	packages := map[string]*tally{}
	total := &tally{}
	for name, blocks := range files {
		local := strings.TrimPrefix(name, module+"/")
		pkg := path.Dir(local)
		if packages[pkg] == nil {
			packages[pkg] = &tally{}
		}
		packages[pkg].countStatements(blocks)
		if err := packages[pkg].countBranches(filepath.Join(root, local), blocks); err != nil {
			return err
		}
	}
	for _, t := range packages {
		total.add(t)
	}

	text := table(packages, total)
	fmt.Fprint(out, text)
	if summary != "" {
		if err := appendFile(summary, text); err != nil {
			return err
		}
	}
	if total.statements.percent() < minimum || total.branches.percent() < minimum {
		return fmt.Errorf("%s, at least %.0f %% of each are needed", total, minimum)
	}
	fmt.Fprintf(out, "::notice title=Test coverage::%s\n", total)
	return nil
}

func appendFile(name, text string) error {
	f, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}

func table(packages map[string]*tally, total *tally) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Test coverage\n\n| Package | Statements | Branches |\n|---|---:|---:|\n")
	for _, name := range slices.Sorted(maps.Keys(packages)) {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", name, packages[name].statements, packages[name].branches)
	}
	fmt.Fprintf(&b, "| **Total, at least %.0f %%** | **%s** | **%s** |\n\n", minimum, total.statements, total.branches)
	return b.String()
}

// moduleName reads the module line of a go.mod.
func moduleName(file string) (string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(data)) {
		if name, ok := strings.CutPrefix(line, "module "); ok {
			return strings.TrimSpace(name), nil
		}
	}
	return "", fmt.Errorf("%s names no module", file)
}

// share counts how many of all parts were covered.
type share struct{ covered, all int }

func (s *share) count(n int, covered bool) {
	s.all += n
	if covered {
		s.covered += n
	}
}

// percent is 100 for a package that has none of the parts.
func (s share) percent() float64 {
	if s.all == 0 {
		return 100
	}
	return 100 * float64(s.covered) / float64(s.all)
}

func (s share) String() string {
	if s.all == 0 {
		return "–"
	}
	return fmt.Sprintf("%.1f %% of %d", s.percent(), s.all)
}

type tally struct{ statements, branches share }

func (t *tally) add(o *tally) {
	t.statements.covered += o.statements.covered
	t.statements.all += o.statements.all
	t.branches.covered += o.branches.covered
	t.branches.all += o.branches.all
}

func (t *tally) String() string {
	return fmt.Sprintf("%.1f %% of the statements and %.1f %% of the branches", t.statements.percent(), t.branches.percent())
}

type position struct{ line, column int }

func (p position) compare(q position) int {
	return cmp.Or(cmp.Compare(p.line, q.line), cmp.Compare(p.column, q.column))
}

// block is a run of statements that Go counts together.
type block struct {
	start, end position
	statements int
	runs       int
}

// readProfile returns the blocks of each file. With -coverpkg the test binary of every
// package reports every block, so the runs of the same block add up.
func readProfile(r io.Reader) (map[string][]*block, error) {
	files := map[string][]*block{}
	seen := map[string]*block{}
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		line := lines.Text()
		if mode, ok := strings.CutPrefix(line, "mode: "); ok {
			if mode == "set" {
				return nil, errors.New("the profile does not count runs, which the branches need: use -covermode=atomic")
			}
			continue
		}
		colon := strings.LastIndex(line, ":")
		var b block
		if colon < 0 {
			return nil, fmt.Errorf("unknown line in the profile: %q", line)
		}
		if _, err := fmt.Sscanf(line[colon+1:], "%d.%d,%d.%d %d %d", &b.start.line, &b.start.column, &b.end.line, &b.end.column, &b.statements, &b.runs); err != nil {
			return nil, fmt.Errorf("unknown line in the profile: %q", line)
		}
		key, _, _ := strings.Cut(line, " ")
		if same := seen[key]; same != nil {
			same.runs += b.runs
			continue
		}
		seen[key] = &b
		files[line[:colon]] = append(files[line[:colon]], &b)
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("the profile is empty")
	}
	return files, nil
}

func (t *tally) countStatements(blocks []*block) {
	for _, b := range blocks {
		t.statements.count(b.statements, b.runs > 0)
	}
}

// countBranches reads the source of a file and looks up how often each way was taken.
func (t *tally) countBranches(file string, blocks []*block) error {
	fset := token.NewFileSet()
	tree, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	// runs tells how often the code at a position ran. Blocks of a function literal
	// lie inside the block around it, so the one that starts last is meant.
	runs := func(pos token.Pos) int {
		p := fset.Position(pos)
		at := position{p.Line, p.Column}
		var inner *block
		for _, b := range blocks {
			if b.start.compare(at) <= 0 && at.compare(b.end) < 0 && (inner == nil || inner.start.compare(b.start) < 0) {
				inner = b
			}
		}
		if inner == nil {
			return 0
		}
		return inner.runs
	}
	// Clauses without statements have no block: whether one ran cannot be told, so
	// neither it nor what the others left over counts.
	clauses := func(before token.Pos, body *ast.BlockStmt, exhaustive bool) {
		rest := runs(before)
		for _, clause := range body.List {
			var statements []ast.Stmt
			switch c := clause.(type) {
			case *ast.CaseClause:
				statements = c.Body
				exhaustive = exhaustive || c.List == nil
			case *ast.CommClause:
				statements = c.Body
			}
			if len(statements) == 0 {
				exhaustive = true
				continue
			}
			taken := runs(statements[0].Pos())
			t.branches.count(1, taken > 0)
			rest -= taken
		}
		if !exhaustive {
			t.branches.count(1, rest > 0)
		}
	}
	ast.Inspect(tree, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.IfStmt:
			if len(n.Body.List) > 0 {
				all, taken := runs(n.Cond.Pos()), runs(n.Body.List[0].Pos())
				t.branches.count(1, taken > 0)
				t.branches.count(1, all > taken)
			}
		case *ast.SwitchStmt:
			clauses(n.Pos(), n.Body, false)
		case *ast.TypeSwitchStmt:
			clauses(n.Pos(), n.Body, false)
		case *ast.SelectStmt:
			clauses(n.Pos(), n.Body, true) // waits until one case runs
		}
		return true
	})
	return nil
}
