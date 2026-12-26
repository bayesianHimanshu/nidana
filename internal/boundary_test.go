package internal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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

// mayNotDepend says why the package owner must not depend on the package
// target, directly or through other packages. It returns "" if it may.
func mayNotDepend(owner, target string) string {
	switch {
	case forbidden[target] && !allowed[owner]:
		return "the true cause of a planted fault must stay hidden"
	case inShop(owner) && inModule(target) && !inShop(target) && target != module+"/internal/serve":
		return "shop code may use only internal/serve and other shop code"
	case !inShop(owner) && inShop(target):
		return "only shop code may use shop code"
	case inModule(owner) && !inShop(owner) && strings.HasPrefix(target, "github.com/jackc/"):
		return "only shop code may use the Postgres driver"
	case inModule(owner) && !inShop(owner) && strings.HasPrefix(target, "github.com/prometheus/"):
		return "only shop code may use the Prometheus library"
	}
	return ""
}

func inModule(pkg string) bool { return strings.HasPrefix(pkg, module+"/") }

func inShop(pkg string) bool { return strings.HasPrefix(pkg, module+"/shop/") }

// TestImportBoundaries fails if any package in this module depends on one it
// must not. Test files count too.
func TestImportBoundaries(t *testing.T) {
	for _, v := range violations(importGraph(t)) {
		t.Error(v)
	}
}

// TestViolations proves that the rules catch what they should, on small
// made-up import graphs.
func TestViolations(t *testing.T) {
	const (
		nidana   = module + "/cmd/nidana"
		injector = module + "/cmd/injector"
		inject   = module + "/internal/inject"
		serve    = module + "/internal/serve"
		snow     = module + "/internal/snow"
		checkout = module + "/shop/checkout"
		web      = module + "/shop/internal/web"
		pgx      = "github.com/jackc/pgx/v5"
		prom     = "github.com/prometheus/client_golang/prometheus"
	)
	tests := []struct {
		name  string
		graph map[string][]string
		want  int // how many packages break a rule
	}{
		{"shop uses serve, shop code and the standard library", map[string][]string{checkout: {serve, web, "net/http"}}, 0},
		{"shop uses other Nidana code", map[string][]string{checkout: {snow}}, 1},
		{"shop uses other Nidana code through serve", map[string][]string{checkout: {serve}, serve: {snow}}, 1},
		{"shop uses the hidden answer", map[string][]string{checkout: {inject}}, 1},
		{"only a shop test uses other Nidana code", map[string][]string{checkout + "_test [" + checkout + ".test]": {snow}}, 1},
		{"Nidana uses shop code", map[string][]string{nidana: {web}}, 1},
		{"Nidana uses shop code through another package", map[string][]string{nidana: {"example.com/x"}, "example.com/x": {web}}, 1},
		{"the injector uses the hidden answer", map[string][]string{injector: {inject}}, 0},
		{"the injector uses shop code", map[string][]string{injector: {web}}, 1},
		{"shop uses the Postgres driver", map[string][]string{checkout: {pgx}}, 0},
		{"Nidana uses the Postgres driver", map[string][]string{nidana: {pgx}}, 1},
		{"Nidana uses the Postgres driver through another package", map[string][]string{snow: {"example.com/x"}, "example.com/x": {pgx + "/pgxpool"}}, 1},
		{"serve uses the Postgres driver, and the shop uses serve", map[string][]string{checkout: {serve}, serve: {pgx}}, 1},
		{"shop uses the Prometheus library", map[string][]string{checkout: {prom}}, 0},
		{"Nidana uses the Prometheus library", map[string][]string{nidana: {prom}}, 1},
		{"serve uses the Prometheus library, and the shop uses serve", map[string][]string{checkout: {serve}, serve: {prom}}, 1},
		{"Nidana uses the hidden answer", map[string][]string{nidana: {snow}, snow: {inject}}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := violations(tt.graph); len(got) != tt.want {
				t.Errorf("got %d violations, want %d: %q", len(got), tt.want, got)
			}
		})
	}
}

// violations describes every package that depends on one it must not, with the
// chain of imports that leads there. Each package is reported once.
func violations(graph map[string][]string) []string {
	var found []string
	reported := map[string]bool{}
	for pkg := range graph {
		owner := basePath(pkg)
		if !inModule(owner) || reported[owner] {
			continue
		}
		if chain := findChain(graph, pkg); chain != nil {
			reported[owner] = true
			target := basePath(chain[len(chain)-1])
			found = append(found, fmt.Sprintf("%s must not depend on %s: %s\n    %s",
				owner, target, mayNotDepend(owner, target), strings.Join(chain, "\n    imports ")))
		}
	}
	return found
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
	for _, pkg := range []string{module + "/internal/agent", module + "/shop/storefront"} {
		if _, ok := graph[pkg]; !ok {
			t.Fatalf("go list did not report %s; is the test running from the right folder?", pkg)
		}
	}
	return graph
}

// findChain searches the graph breadth-first from start. It returns the
// import chain from start to the first package it must not depend on, or nil.
func findChain(graph map[string][]string, start string) []string {
	owner := basePath(start)
	parent := map[string]string{start: ""}
	queue := []string{start}
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]

		if mayNotDepend(owner, basePath(pkg)) != "" {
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
