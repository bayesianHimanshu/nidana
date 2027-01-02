package inject

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// imageScript runs scripts/fault-image.sh from repo, with stand-ins for kubectl,
// nerdctl and multipass, while the cluster runs the tag current.
func imageScript(t *testing.T, repo repoCopy, injectorDir, current, fault string) (out, built string, err error) {
	t.Helper()
	bin, built := t.TempDir(), t.TempDir()
	for name, script := range map[string]string{
		"kubectl": `echo "registry.example/shop/checkout:` + current + `"`,
		// "build" keeps its last argument, which is the folder to build from.
		// "save" writes the file that load.sh asks for.
		"nerdctl": `echo "nerdctl $*"
			case $1 in
			build) cp -r "${@: -1}/." "` + built + `" ;;
			save) echo image > "$3" ;;
			esac`,
		// load.sh compares checksums, so give it that of the file.
		"multipass": `case "$*" in *sha256sum*) sha256sum dist/nidana-images.tar ;; esac`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/usr/bin/env bash\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), filepath.Join(repo.dir, "scripts/fault-image.sh"),
		"some.conf", "n1", "registry.example/shop", injectorDir, fault)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	raw, err := cmd.CombinedOutput()
	return string(raw), built, err
}

// TestImageScript checks that the script and the injector work out the same tag,
// and that the patch is the only difference to the commit in the cluster.
func TestImageScript(t *testing.T) {
	for _, f := range Faults() {
		t.Run(f.Name, func(t *testing.T) { testImageScript(t, f) })
	}
}

func testImageScript(t *testing.T, f Fault) {
	repo := newRepoCopy(t)
	// Work in progress, which must not end up in the image or be touched.
	draft := filepath.Join(repo.dir, "shop/checkout/draft.go")
	if err := os.WriteFile(draft, []byte("not even Go"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, built, err := imageScript(t, repo, t.TempDir(), repo.tag, f.Name)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	commit, tag, err := f.commitAndTag(repo.tag)
	if err != nil {
		t.Fatal(err)
	}
	if len(commit) != 40 || !strings.HasPrefix(commit, tag) || len(tag) != len(repo.tag) {
		t.Errorf("commit %q and tag %q do not look like real ones", commit, tag)
	}
	if want := "-t registry.example/shop/checkout:" + tag + " "; !strings.Contains(out, want) {
		t.Errorf("the injector expects %q, but the script did this:\n%s", want, out)
	}

	// Undo the patch in what was built. Nothing may be left that differs.
	patch, err := filepath.Abs(f.Name + ".patch")
	if err != nil {
		t.Fatal(err)
	}
	run(t, built, "git", "apply", "-R", patch)
	if err := os.Remove(draft); err != nil {
		t.Errorf("the script touched the work in progress: %v", err)
	}
	for _, folder := range []string{".git", "dist"} { // not part of a commit
		if err := os.RemoveAll(filepath.Join(repo.dir, folder)); err != nil {
			t.Fatal(err)
		}
	}
	run(t, ".", "diff", "-r", repo.dir, built)
}

func TestImageScriptRefuses(t *testing.T) {
	repo := newRepoCopy(t)
	planted := t.TempDir()
	if err := os.WriteFile(filepath.Join(planted, "active.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, injectorDir, tag, want string
	}{
		{"a fault is planted", planted, repo.tag, "A fault is planted"},
		{"a commit that is not here", t.TempDir(), "0123456", "is not a commit in this repository"},
		{"a tag that is no commit", t.TempDir(), "HEAD", "is not a commit in this repository"},
		{"no checkout", t.TempDir(), "", "is not a commit in this repository"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, _, err := imageScript(t, repo, tt.injectorDir, tt.tag, "checkout-discount")
			if err == nil || !strings.Contains(out, tt.want) {
				t.Errorf("error %v, output %q; want a failure with %q", err, out, tt.want)
			}
			if strings.Contains(out, "nerdctl") {
				t.Errorf("it went on to build:\n%s", out)
			}
		})
	}
}

// TestSameTagAsEver: a new fault must not change the image of an old one.
func TestSameTagAsEver(t *testing.T) {
	commit, tag, err := checkoutDiscount.commitAndTag("1d8d000")
	if err != nil || commit != "feea97959e20f4bf15d38650d3218940bbc88ab1" || tag != "feea979" {
		t.Errorf("commit %s, tag %s, error %v", commit, tag, err)
	}
}

func TestReleaseRefusesOtherTags(t *testing.T) {
	for _, tag := range []string{"", "latest", "GIT_COMMIT", "abc", "0123456-dirty"} {
		if _, _, err := checkoutDiscount.commitAndTag(tag); err == nil {
			t.Errorf("commitAndTag(%q) gave no error", tag)
		}
	}
}
