package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Contains says whether path, relative to the project folder dir or
// absolute, names a file inside it, once "..", and symlinks of the part
// that exists, are resolved; anything under the project's .git or
// .dgopher is not. A path starting with "~" never is, nor one through a
// symlink whose target is missing, wherever it points: writing to it
// would create that target.
func Contains(dir, path string) bool {
	if path == "" || strings.HasPrefix(path, "~") {
		return false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, filepath.FromSlash(path))
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	resolved, err := resolveExisting(filepath.Clean(path))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	first, _, _ := strings.Cut(rel, string(filepath.Separator))
	return !strings.EqualFold(first, ".git") && !strings.EqualFold(first, ".dgopher")
}

// resolveExisting resolves the symlinks of path's longest existing part
// and joins the rest to it; a symlink whose target is missing is an
// error.
func resolveExisting(path string) (string, error) {
	var rest []string
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(append([]string{resolved}, rest...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		// path is there, yet does not resolve: a symlink to nothing.
		if _, err := os.Lstat(path); err == nil {
			return "", fmt.Errorf("%s: a symlink whose target is missing", path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", err
		}
		rest = append([]string{filepath.Base(path)}, rest...)
		path = parent
	}
}
