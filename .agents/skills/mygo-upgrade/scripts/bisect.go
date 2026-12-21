// Command bisect finds the upstream MyGo commit that makes a DGopher test
// fail. At each step it checks a commit of the range out in a throwaway
// worktree of the MyGo checkout, cherry-picks our fork patches onto it, and
// runs the test against it through a copy of go.mod, so neither checkout
// changes. Conflicts the patches had on the new release are resolved the
// way they were then, through git rerere: record them by resolving with
// `-c rerere.enabled=true` (see SKILL.md). A conflict rerere has not seen
// stops the bisect.
//
// Run it from the DGopher checkout, inside `nix develop`:
//
//	go run .agents/skills/mygo-upgrade/scripts/bisect.go -mygo ../mygo \
//	    -range vOLD..vNEW -patches <hash>,<hash> -pkg ./internal/ui/query -run '^TestName$'
//
// The range's first commit must pass and its last fail; the last is
// checked first. A test that fails, times out or crashes counts as
// failing; one that does not build or run stops the bisect.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	mygo := flag.String("mygo", "../mygo", "the MyGo checkout")
	rng := flag.String("range", "", "the commits to search, as vOLD..vNEW")
	patches := flag.String("patches", "", "the fork patches to apply at each step, comma-separated, oldest first")
	pkg := flag.String("pkg", "", "the DGopher package of the failing test")
	run := flag.String("run", "", "the failing test, as go test -run takes it")
	flag.Parse()
	if *rng == "" || *pkg == "" || *run == "" {
		flag.Usage()
		os.Exit(2)
	}
	tmp, err := os.MkdirTemp("", "mygo-bisect-")
	if err != nil {
		fail(err)
	}
	wt := filepath.Join(tmp, "mygo")
	cleanup = func() {
		git(*mygo, "worktree", "remove", "--force", wt)
		os.RemoveAll(tmp)
	}
	defer cleanup()

	commits := strings.Fields(must(git(*mygo, "rev-list", "--reverse", "--first-parent", *rng)))
	if len(commits) == 0 {
		fail(fmt.Errorf("the range %s has no commits", *rng))
	}
	base, _, _ := strings.Cut(*rng, "..")
	must(git(*mygo, "worktree", "add", "-q", "--detach", wt, base))
	mod := filepath.Join(tmp, "dg.mod")

	passes := func(commit string) bool {
		prepare(wt, commit, strings.FieldsFunc(*patches, func(r rune) bool { return r == ',' }))
		// A fresh copy each step, so what -mod=mod adds at one commit does
		// not carry into the next.
		copyFile("go.mod", mod)
		copyFile("go.sum", strings.TrimSuffix(mod, ".mod")+".sum")
		must(command(".", "go", "mod", "edit", "-modfile="+mod, "-replace=github.com/egoist/mygo="+wt))
		out, err := command(".", "go", "test", "-mod=mod", "-modfile="+mod, "-count=1", *pkg, "-run", *run)
		switch {
		case strings.Contains(out, "[no tests to run]"):
			fail(fmt.Errorf("-run %s matches no test in %s", *run, *pkg))
		case err == nil:
			return true
		case strings.Contains(out, "[build failed]"), strings.Contains(out, "[setup failed]"), !strings.Contains(out, "FAIL\t"):
			fail(fmt.Errorf("the test did not run at %s: %w", commit, err))
		}
		return false // it failed, timed out or crashed
	}
	// commits[lo] passes (-1 is the range's base) and commits[hi] fails.
	lo, hi := -1, len(commits)-1
	if passes(commits[hi]) {
		fail(fmt.Errorf("the test passes at the range's last commit, %.9s", commits[hi]))
	}
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		ok := passes(commits[mid])
		fmt.Printf("%.9s %s\n", commits[mid], map[bool]string{true: "pass", false: "FAIL"}[ok])
		if ok {
			lo = mid
		} else {
			hi = mid
		}
	}
	fmt.Print("first failing: ", must(git(*mygo, "log", "--oneline", "-1", commits[hi])))
}

// prepare checks commit out in wt with the patches on it.
func prepare(wt, commit string, patches []string) {
	git(wt, "cherry-pick", "--abort")
	must(git(wt, "checkout", "-q", "--detach", "-f", commit))
	must(git(wt, "clean", "-fdq"))
	for _, p := range patches {
		_, err := git(wt, "-c", "rerere.enabled=true", "-c", "rerere.autoUpdate=true", "cherry-pick", p)
		if err == nil {
			continue
		}
		if _, picking := git(wt, "rev-parse", "-q", "--verify", "CHERRY_PICK_HEAD"); picking != nil {
			fail(err) // it did not start, as for a hash ../mygo lacks
		}
		if left := strings.Fields(must(git(wt, "diff", "--name-only", "--diff-filter=U"))); len(left) > 0 {
			fail(fmt.Errorf("patch %s conflicts at %s in %s, and rerere has no resolution for it", p, commit, strings.Join(left, ", ")))
		}
		if _, err := git(wt, "diff", "--cached", "--quiet"); err == nil {
			// Nothing left to commit: the commit already has the patch.
			must(git(wt, "cherry-pick", "--skip"))
			continue
		}
		must(git(wt, "-c", "core.editor=true", "cherry-pick", "--continue"))
	}
}

func git(dir string, args ...string) (string, error) { return command(dir, "git", args...) }

func command(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		err = fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, out)
	}
	return string(out), err
}

func must(out string, err error) string {
	if err != nil {
		fail(err)
	}
	return out
}

func copyFile(from, to string) {
	data, err := os.ReadFile(from)
	if err == nil {
		err = os.WriteFile(to, data, 0o644)
	}
	if err != nil {
		fail(err)
	}
}

// cleanup removes the worktree; fail runs it before exiting.
var cleanup = func() {}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "bisect:", err)
	cleanup()
	os.Exit(1)
}
