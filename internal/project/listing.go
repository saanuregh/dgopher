package project

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Listing is what a folder of a project's files holds: its files of one
// extension and the folders under it, as / paths relative to it, sorted.
type Listing struct {
	Files    []string
	Folders  []string
	Modified map[string]time.Time // by file
}

// List lists the files under root whose extension is ext, in any case,
// and the folders, at any depth; it skips symbolic links, non-regular
// entries, and any folder whose name starts with a dot, as .git. A
// missing root holds nothing; a symlinked or non-folder root is refused.
func List(root, ext string) (Listing, error) {
	l := Listing{Modified: map[string]time.Time{}}
	root = filepath.Clean(root)
	info, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	if info.Mode().Type() != fs.ModeDir {
		return l, fmt.Errorf("%s is a symbolic link or not a folder", root)
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		// Skip symbolic links and other non-regular, non-folder entries
		// (including Windows junctions, reported as ModeIrregular).
		typ := d.Type()
		if typ&fs.ModeSymlink != 0 || (!typ.IsDir() && !typ.IsRegular()) {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir() && strings.HasPrefix(d.Name(), "."):
			return filepath.SkipDir
		case d.IsDir():
			l.Folders = append(l.Folders, rel)
		case strings.EqualFold(filepath.Ext(path), ext):
			l.Files = append(l.Files, rel)
			if info, err := d.Info(); err == nil {
				l.Modified[rel] = info.ModTime()
			}
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	// A folder's files come right after it as walked; sorted, "a-b" goes
	// before "a/b", as callers compare.
	slices.Sort(l.Files)
	slices.Sort(l.Folders)
	return l, err
}

// ListFiles lists the JSON files under a project's folder, at any depth,
// as absolute paths, in order; none when it is missing.
func ListFiles(p *Project, folder string) ([]string, error) {
	if !Contains(p.Dir, folder) {
		return nil, fmt.Errorf("the %s folder is outside the project", folder)
	}
	root := filepath.Join(p.Dir, filepath.FromSlash(folder))
	l, err := List(root, ".json")
	if err != nil {
		return nil, err
	}
	out := make([]string, len(l.Files))
	for i, rel := range l.Files {
		out[i] = filepath.Join(root, filepath.FromSlash(rel))
	}
	return out, nil
}

// JSONFile returns the path of a named JSON file under p's root folder
// and relative subfolder (a / path, "" for its top), ensuring the result
// stays inside root.
func JSONFile(p *Project, root, folder, name string) string {
	base := filepath.Join(p.Dir, root)
	clean := path.Clean("/" + strings.ReplaceAll(folder, `\`, "/"))
	rel := filepath.FromSlash(strings.TrimPrefix(clean, "/"))
	file := Slug(name) + ".json"
	full := filepath.Join(base, rel, file)
	if r, err := filepath.Rel(base, full); err != nil || isOutside(r) {
		return filepath.Join(base, file)
	}
	return full
}
