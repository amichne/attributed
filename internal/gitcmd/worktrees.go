package gitcmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// WorktreePaths is a group of hook paths owned by one worktree.
type WorktreePaths struct {
	Repo  *Repo
	Paths []string
}

// OwnedPaths is what RouteOwnedPaths found for a list of hook paths. Every
// input path is in exactly one field.
type OwnedPaths struct {
	// Routes holds the paths of each worktree, in root order.
	Routes []WorktreePaths
	// Unowned holds the paths no worktree holds, and relative paths, which
	// name no file without a repository.
	Unowned []string
	// Warnings names each path whose repository Git refused to open.
	Warnings []string
}

// RouteOwnedPaths groups absolute hook paths by the worktree that holds each
// file, whichever repository that is. An agent session can run in a folder
// that holds several clones, or edit a second repository, so the session's
// folder does not decide where an edit belongs.
func RouteOwnedPaths(paths []string) OwnedPaths {
	var owned OwnedPaths
	found := map[string]worktreeLookup{}
	byRoot := map[string]int{}
	for _, path := range paths {
		dir, ok := holdingDirectory(path)
		if !ok {
			owned.Unowned = append(owned.Unowned, path)
			continue
		}
		lookup, seen := found[dir]
		if !seen {
			lookup.repo, lookup.err = Discover(dir)
			found[dir] = lookup
		}
		switch {
		case lookup.err == nil:
			index, routed := byRoot[lookup.repo.Root]
			if !routed {
				index = len(owned.Routes)
				byRoot[lookup.repo.Root] = index
				owned.Routes = append(owned.Routes, WorktreePaths{Repo: lookup.repo})
			}
			owned.Routes[index].Paths = append(owned.Routes[index].Paths, path)
		case IsNotRepository(lookup.err) || isOutsideWorktree(lookup.err):
			owned.Unowned = append(owned.Unowned, path)
		default:
			owned.Warnings = append(owned.Warnings, fmt.Sprintf("skipped %q: %v", path, lookup.err))
		}
	}
	sort.Slice(owned.Routes, func(i, j int) bool {
		return owned.Routes[i].Repo.Root < owned.Routes[j].Repo.Root
	})
	return owned
}

type worktreeLookup struct {
	repo *Repo
	err  error
}

// holdingDirectory returns the innermost existing directory above an
// absolute path, with symlinks resolved. A new file's own directory may not
// exist before the agent writes it. ok is false for a relative path and for
// one that cannot be resolved.
func holdingDirectory(path string) (dir string, ok bool) {
	native := filepath.FromSlash(path)
	if !filepath.IsAbs(native) || strings.ContainsRune(path, 0) {
		return "", false
	}
	resolved, err := resolvePathAliases(filepath.Clean(native))
	if err != nil {
		return "", false
	}
	for dir = filepath.Dir(resolved); ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err == nil && info.IsDir() {
			return dir, true
		}
		if dir == filepath.Dir(dir) {
			return "", false
		}
	}
}

// worktreeRoots returns the resolved root of every worktree of the
// repository that exists on disk. Bare entries and worktrees whose directory
// is gone are left out.
func (repo *Repo) worktreeRoots() ([]string, error) {
	out, err := repo.run("list worktrees", nil, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	listed, err := parseWorktreeList(out)
	if err != nil {
		return nil, err
	}
	roots := make([]string, 0, len(listed))
	for _, root := range listed {
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		roots = append(roots, resolved)
	}
	return roots, nil
}

// parseWorktreeList reads worktree paths from git worktree list --porcelain.
// Git 2.31 has no -z for this command, so a path with a newline can parse
// wrong; callers must verify each root before they trust it.
func parseWorktreeList(out []byte) ([]string, error) {
	var roots []string
	path, bare := "", false
	flush := func() {
		if path != "" && !bare {
			roots = append(roots, path)
		}
		path, bare = "", false
	}
	for _, line := range strings.Split(string(out), "\n") {
		value, isPath := strings.CutPrefix(line, "worktree ")
		switch {
		case isPath:
			flush()
			native := filepath.FromSlash(value)
			if !filepath.IsAbs(native) {
				return nil, errors.New("git returned a non-absolute worktree path")
			}
			path = filepath.Clean(native)
		case line == "bare":
			bare = true
		case line == "":
			flush()
		}
	}
	flush()
	return roots, nil
}

// RouteWorktreePaths groups hook paths by the worktree that owns them, so a
// hook that runs in one worktree can record an edit in another. A path
// inside another worktree of this repository, including a linked worktree
// nested in this one, moves there in the form the owner's own hook would
// send, so the owner still sees its symlink components. An absolute path
// outside this repository's worktrees goes to the repository that holds it.
// Every other path stays with this worktree unchanged, where the usual
// checks accept or reject it. A path whose worktree fails verification is
// skipped with a warning. This worktree comes first, then the repository's
// other worktrees, then other repositories, each in root order.
func (repo *Repo) RouteWorktreePaths(paths []string) ([]WorktreePaths, []string, error) {
	if len(paths) == 0 {
		return nil, nil, nil
	}
	current, err := filepath.EvalSymlinks(repo.Root)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve worktree root: %w", err)
	}
	roots, err := repo.worktreeRoots()
	if err != nil {
		return nil, nil, err
	}
	// Git lists the main worktree next to the common dir even when
	// core.worktree puts the checkout elsewhere. The current root is
	// always a candidate, and a linked worktree nested in it still wins.
	roots = append(roots, current)
	local := WorktreePaths{Repo: repo}
	moved := map[string][]string{}
	var outside []string
	for _, path := range paths {
		owner, routed := pathOwner(path, current, roots)
		switch owner {
		case "":
			outside = append(outside, path)
		case current:
			local.Paths = append(local.Paths, path)
		default:
			moved[owner] = append(moved[owner], routed)
		}
	}
	elsewhere := RouteOwnedPaths(outside)
	local.Paths = append(local.Paths, elsewhere.Unowned...)
	var routes []WorktreePaths
	if len(local.Paths) > 0 {
		routes = append(routes, local)
	}
	owners := make([]string, 0, len(moved))
	for owner := range moved {
		owners = append(owners, owner)
	}
	sort.Strings(owners)
	var warnings []string
	for _, owner := range owners {
		target, err := repo.verifiedWorktree(owner)
		if err != nil {
			for _, path := range moved[owner] {
				warnings = append(warnings, fmt.Sprintf("skipped %q: %v", path, err))
			}
			continue
		}
		routes = append(routes, WorktreePaths{Repo: target, Paths: moved[owner]})
	}
	return append(routes, elsewhere.Routes...), append(warnings, elsewhere.Warnings...), nil
}

// pathOwner returns the innermost worktree root that contains the resolved
// path, with the path to hand to that worktree. The resolved path only picks
// the owner. An absolute path is handed over as it is, and the owner resolves
// it like any absolute hook path. A relative path is read against current
// and handed over relative to the owner root, so the owner can still reject
// a symlink in it. A relative path that reaches the owner only through a
// symlink has no such form, so it stays with current and fails the usual
// symlink escape check there. The root is empty when the path is invalid or
// no worktree contains it.
func pathOwner(path, current string, roots []string) (string, string) {
	native := filepath.FromSlash(path)
	absolute := filepath.IsAbs(native)
	if !absolute {
		clean, err := NormalizePath(path)
		if err != nil {
			return "", ""
		}
		native = filepath.Join(current, filepath.FromSlash(clean))
	}
	resolved, err := resolvePathAliases(filepath.Clean(native))
	if err != nil {
		return "", ""
	}
	owner := ""
	for _, root := range roots {
		if len(root) > len(owner) && inside(root, resolved) {
			owner = root
		}
	}
	if owner == "" || absolute {
		return owner, path
	}
	rest, err := filepath.Rel(owner, native)
	if err != nil || rest == ".." || strings.HasPrefix(rest, ".."+string(filepath.Separator)) {
		return current, path
	}
	return owner, filepath.ToSlash(rest)
}

// verifiedWorktree opens the worktree at root and checks that Git reports
// the same root and the same repository, so a replaced, emptied, or stale
// directory never receives checkpoints.
func (repo *Repo) verifiedWorktree(root string) (*Repo, error) {
	target, err := Discover(root)
	if err != nil {
		return nil, fmt.Errorf("open worktree %q: %w", root, err)
	}
	if !sameDirectory(target.Root, root) || !sameDirectory(target.CommonDir, repo.CommonDir) {
		return nil, fmt.Errorf("worktree %q does not belong to this repository", root)
	}
	return target, nil
}

func sameDirectory(first, second string) bool {
	firstInfo, firstErr := os.Stat(first)
	secondInfo, secondErr := os.Stat(second)
	return firstErr == nil && secondErr == nil && os.SameFile(firstInfo, secondInfo)
}
