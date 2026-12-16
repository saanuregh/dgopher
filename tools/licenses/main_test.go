package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestIsLegalFile(t *testing.T) {
	wantTrue := []string{
		"LICENSE",
		"LICENSE.txt",
		"LICENSE.md",
		"LICENSE.markdown",
		"LICENSE.rst",
		"LICENSE.adoc",
		"LICENSE.html",
		"LICENSE.htm",
		"LICENSE.MIT",
		"LICENSE.BSD",
		"LICENSE.APACHE",
		"LICENSE.GPL",
		"LICENSE.LGPL",
		"LICENSE.MPL",
		"LICENSE.ISC",
		"COPYING.LESSER",
		"COPYING.LIB",
		"LICENSE-2.0",
		"COPYING.3",
		"NOTICE",
		"NOTICES.txt",
		"PATENTS",
		"UNLICENSE",
		"LICENCE.txt",
	}
	for _, name := range wantTrue {
		if !isLegalFile(name) {
			t.Errorf("isLegalFile(%q) = false, want true", name)
		}
	}

	wantFalse := []string{
		"notice_response.go",
		"license_test.go",
		"COPYING.c",
		"LICENSE.json",
		"notice.py",
		"README.md",
		"main.go",
	}
	for _, name := range wantFalse {
		if isLegalFile(name) {
			t.Errorf("isLegalFile(%q) = true, want false", name)
		}
	}
}

func TestModuleLegalFiles(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	write := func(base, rel string) {
		t.Helper()
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("text"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Module root and linked package ancestor chain.
	write(root, "LICENSE")
	write(root, "NOTICE.txt")
	write(root, "pkg/LICENSE.md")
	write(root, "pkg/sub/COPYING.LESSER")
	write(root, "pkg/sub/notice_response.go") // source file, must be excluded
	write(root, "pkg/sub/LICENSE/dir_entry")  // directory named LICENSE, must be excluded
	write(root, "other/LICENSE")
	write(root, "unlinked/LICENSE") // not in pkgDirs, must be excluded
	write(root, "testdata/LICENSE") // not in pkgDirs, must be excluded
	write(outside, "LICENSE")       // outside module root, must be excluded

	m := module{
		path:    "example.com/mod",
		version: "v1.0.0",
		dir:     root,
		pkgDirs: map[string]bool{
			filepath.Join(root, "pkg", "sub"): true,
			filepath.Join(root, "other"):      true,
			outside:                           true,
		},
	}

	got := moduleLegalFiles(m)
	want := []string{
		"LICENSE",
		"NOTICE.txt",
		"other/LICENSE",
		"pkg/LICENSE.md",
		"pkg/sub/COPYING.LESSER",
	}
	if !slices.Equal(got, want) {
		t.Errorf("moduleLegalFiles() = %v, want %v", got, want)
	}

	// Root-only module (pkgDirs == nil, as used by writeStdlib).
	stdlib := module{path: "Go standard library", dir: root}
	gotRoot := moduleLegalFiles(stdlib)
	wantRoot := []string{"LICENSE", "NOTICE.txt"}
	if !slices.Equal(gotRoot, wantRoot) {
		t.Errorf("root-only moduleLegalFiles() = %v, want %v", gotRoot, wantRoot)
	}
}

func TestMergeModulePreservesPkgDirsAcrossPlatforms(t *testing.T) {
	modules := map[string]module{}
	mergeModule(modules, "example.com/mod", "v1.2.3", "/mod", "/mod/linuxpkg")
	mergeModule(modules, "example.com/mod", "v1.2.3", "/mod", "/mod/winpkg")

	m := modules["example.com/mod"]
	if !m.pkgDirs["/mod/linuxpkg"] || !m.pkgDirs["/mod/winpkg"] {
		t.Fatalf("pkgDirs = %v, want both /mod/linuxpkg and /mod/winpkg", m.pkgDirs)
	}
}
