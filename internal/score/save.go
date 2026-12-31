package score

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// CheckFolder returns an error if scores must not be saved in dir. They hold the
// true causes, so they must stay out of the repository and away from the runs. dir
// need not exist yet. truthDir is the folder of the true causes.
func CheckFolder(dir, truthDir string) error {
	resolved, err := realPath(dir)
	if err != nil {
		return err
	}
	resolvedTruth, err := realPath(truthDir)
	if err != nil {
		return err
	}
	if resolved == resolvedTruth {
		return fmt.Errorf("scores cannot go into %s, because every file there counts as a true cause", dir)
	}
	for parent := resolved; ; parent = filepath.Dir(parent) {
		if _, err := os.Lstat(filepath.Join(parent, ".git")); err == nil {
			return fmt.Errorf("scores hold the true causes, so they cannot go into %s, which is in the Git repository %s", dir, parent)
		}
		if _, err := os.Lstat(filepath.Join(parent, "run.json")); err == nil || filepath.Base(parent) == "runs" {
			return fmt.Errorf("scores hold the true causes, so they cannot go into %s, which is where runs are", dir)
		}
		if parent == filepath.Dir(parent) {
			return nil // at the top
		}
	}
}

// realPath follows symbolic links in the part of path that exists.
func realPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) && path != filepath.Dir(path) {
		parent, err := realPath(filepath.Dir(path))
		return filepath.Join(parent, filepath.Base(path)), err
	}
	return resolved, err
}

// Save writes the report to a new file in dir, for its owner only, and returns its
// path. It never replaces an earlier one.
func (r Report) Save(dir string) (string, error) {
	name := filepath.Join(dir, "score-"+r.Started.UTC().Format("20060102T150405Z"))
	path := name + ".json"
	for n := 2; ; n++ {
		err := truth.Create(path, r)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("saving the score: %w", err)
		}
		path = fmt.Sprintf("%s-%d.json", name, n)
	}
}
