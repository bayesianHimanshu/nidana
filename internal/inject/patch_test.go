package inject

import (
	"os"
	"os/exec"
	"path/filepath"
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
