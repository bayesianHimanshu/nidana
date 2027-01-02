package inject

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// repoCopy is a temporary Git repository with the current code as its only
// commit. So the tests see code that is not committed yet, and need no history.
type repoCopy struct {
	dir string
	tag string // the short commit
}

func newRepoCopy(t *testing.T) repoCopy {
	t.Helper()
	dir := t.TempDir()
	// Copy with Go and not with cp: "go test" then knows that the result depends
	// on these files, and does not reuse an old one after they change.
	for _, folder := range []string{"cmd", "internal", "scripts", "shop"} {
		if err := os.CopyFS(filepath.Join(dir, folder), os.DirFS("../../"+folder)); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"go.mod", "go.sum", "Containerfile", ".dockerignore"} {
		raw, err := os.ReadFile("../../" + file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null") // such as signing, or hooks
	run(t, dir, "git", "init", "-q")
	run(t, dir, "git", "add", "-A")
	run(t, dir, "git", "-c", "user.name=test", "-c", "user.email=test@shop.example", "commit", "-q", "-m", "test")
	return repoCopy{dir: dir, tag: strings.TrimSpace(run(t, dir, "git", "rev-parse", "--short", "HEAD"))}
}

func run(t *testing.T, dir, program string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), program, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", program, strings.Join(args, " "), err, out)
	}
	return string(out)
}

// TestOrderIDs sends orders through the patched checkout, and an ID with each of the
// two bad characters to the real inventory.
func TestOrderIDs(t *testing.T) {
	testPatched(t, checkoutOrderID, "order_id", map[string]string{"checkout": "TestShare", "inventory": "TestRefused"})
}

// TestLimit follows an order through the shop, with patched payments: what traffic
// orders at the prices of catalog, what payments says to it, and what checkout makes
// of that.
func TestLimit(t *testing.T) {
	testPatched(t, paymentsLimit, "limit", map[string]string{"traffic": "TestShare", "payments": "TestRefused", "checkout": "TestFails"})
}

// testPatched runs tests from testdata in a copy of the code with the patch of f, as a
// part of the programs. tests has the name of the test for each service.
func testPatched(t *testing.T, f Fault, about string, tests map[string]string) {
	t.Helper()
	repo := newRepoCopy(t)
	patch, err := filepath.Abs(f.Name + ".patch")
	if err != nil {
		t.Fatal(err)
	}
	run(t, repo.dir, "git", "apply", patch)
	args := []string{"test", "-v", "-run", "^(" + strings.Join(slices.Collect(maps.Values(tests)), "|") + ")$"}
	for service := range tests {
		raw, err := os.ReadFile("testdata/" + service + "_" + about + "_test.go.txt")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo.dir, "shop", service, about+"_test.go"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "./shop/"+service)
	}
	out := run(t, repo.dir, "go", args...)
	for service, name := range tests {
		if !strings.Contains(out, "--- PASS: "+name+" ") {
			t.Errorf("%s of %s did not run:\n%s", name, service, out)
		}
	}
}

// TestPatchesFit applies each patch to the current code and builds the service.
// If this fails, the code around the patch has changed, and the patch must follow.
func TestPatchesFit(t *testing.T) {
	for _, f := range Faults() {
		t.Run(f.Name, func(t *testing.T) {
			repo := newRepoCopy(t)
			patch, err := filepath.Abs(f.Name + ".patch")
			if err != nil {
				t.Fatal(err)
			}
			run(t, repo.dir, "git", "apply", patch)
			run(t, repo.dir, "go", "build", "-o", os.DevNull, "./shop/"+f.Service)

			for file := range strings.Lines(run(t, repo.dir, "git", "status", "--porcelain", "--untracked-files=all")) {
				if !strings.HasPrefix(file[3:], "shop/"+f.Service+"/") {
					t.Errorf("the patch changes more than %s: %s", f.Service, file)
				}
			}
		})
	}
}
