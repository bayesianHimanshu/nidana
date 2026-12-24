package internal

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/bayesianHimanshu/nidana"

// forbidden holds the packages that know the true cause of a planted fault.
var forbidden = map[string]bool{
	module + "/internal/inject": true,
	module + "/internal/truth":  true,
	module + "/internal/score":  true,
}

// allowed holds the only packages that may depend on a forbidden package.
var allowed = map[string]bool{
	module + "/cmd/injector":    true,
	module + "/cmd/score":       true,
	module + "/internal/inject": true,
	module + "/internal/truth":  true,
	module + "/internal/score":  true,
}

// TestAnswerStaysHidden fails if any package other than the allowed ones
// imports inject, truth or score, directly or through other packages.
// Test files count too.
func TestAnswerStaysHidden(t *testing.T) {
	graph := importGraph(t)

	reported := map[string]bool{}
	for pkg := range graph {
		owner := basePath(pkg)
		if !strings.HasPrefix(owner, module+"/") || allowed[owner] || reported[owner] {
			continue
		}
		if chain := findChain(graph, pkg); chain != nil {
			reported[owner] = true
			t.Errorf("%s must not depend on %s:\n    %s",
				owner, basePath(chain[len(chain)-1]), strings.Join(chain, "\n    imports "))
		}
	}
}

// importGraph runs "go list" from the module root and returns every package,
// including test variants and their dependencies, mapped to its direct imports.
func importGraph(t *testing.T) map[string][]string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-test", "-json=ImportPath,Imports", "./...")
	cmd.Dir = ".." // the test runs in internal/, so go up to the module root
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			t.Fatalf("go list failed: %v\n%s", err, exitErr.Stderr)
		}
		t.Fatalf("go list failed: %v", err)
	}

	graph := map[string][]string{}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p struct {
			ImportPath string
			Imports    []string
		}
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("reading go list output: %v", err)
		}
		graph[p.ImportPath] = p.Imports
	}

	// Guard against a test that passes because it checked nothing.
	if _, ok := graph[module+"/internal/agent"]; !ok {
		t.Fatalf("go list did not report %s/internal/agent; is the test running from the right folder?", module)
	}
	return graph
}

// findChain searches the graph breadth-first from start. It returns the
// import chain from start to the first forbidden package it reaches, or nil.
func findChain(graph map[string][]string, start string) []string {
	parent := map[string]string{start: ""}
	queue := []string{start}
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]

		if forbidden[basePath(pkg)] {
			var chain []string
			for ; pkg != ""; pkg = parent[pkg] {
				chain = append(chain, pkg)
			}
			slices.Reverse(chain)
			return chain
		}

		for _, next := range graph[pkg] {
			if _, seen := parent[next]; !seen {
				parent[next] = pkg
				queue = append(queue, next)
			}
		}
	}
	return nil
}

// basePath strips the decorations "go list -test" adds, so that
// "x [x.test]", "x_test [x.test]" and "x.test" all become "x".
func basePath(importPath string) string {
	p, _, _ := strings.Cut(importPath, " ")
	p = strings.TrimSuffix(p, ".test")
	return strings.TrimSuffix(p, "_test")
}
