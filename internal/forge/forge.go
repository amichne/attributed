// Package forge writes attribution notes for commits that a forge created
// when it merged a pull request: a squash commit, the rebased commits of a
// rebase merge, or a merge commit. The forge runs no Git hooks, so those
// commits get notes only by reprojecting the notes of the pull request's own
// commits onto them, the same way a local rebase does.
package forge

import (
	"errors"
	"fmt"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/provenance"
	"github.com/amichne/attributed/internal/rewrite"
)

// Merge methods. ModeAuto detects the method from the commit graph.
const (
	ModeAuto   = "auto"
	ModeSquash = "squash"
	ModeRebase = "rebase"
	ModeMerge  = "merge"
)

const (
	maxMergeCommits = 10_000
	// maxPatchIDCalls bounds the Git work spent pairing rebased commits.
	maxPatchIDCalls = 10_000
	patchIDDeadline = 2 * time.Minute
)

// Options names a merged pull request by its last source commit and the
// commit the forge created: the squash or merge commit, or the last rebased
// commit.
type Options struct {
	Source string
	Target string
	Mode   string
}

// Result reports what was reconstructed and every non-fatal skip.
type Result struct {
	Mode          string   `json:"mode"`
	Base          string   `json:"base"`
	Source        string   `json:"source"`
	Target        string   `json:"target"`
	SourceCommits int      `json:"source_commits"`
	TargetCommits int      `json:"target_commits"`
	Mapped        int      `json:"mapped"`
	Written       int      `json:"written"`
	Warnings      []string `json:"warnings"`
}

// Reconstruct writes notes for the commits a forge created when it merged
// Source into the branch that now ends at Target. It writes only notes, so it
// is safe to run in any clone that has both commits and the source notes.
func Reconstruct(repo *gitcmd.Repo, options Options) (Result, error) {
	if repo == nil {
		return Result{}, errors.New("forge repository is nil")
	}
	mode := options.Mode
	if mode == "" {
		mode = ModeAuto
	}
	switch mode {
	case ModeAuto, ModeSquash, ModeRebase:
	default:
		return Result{}, fmt.Errorf("unsupported merge mode %q; use auto, squash, or rebase", mode)
	}
	source, err := repo.ResolveCommit(options.Source)
	if err != nil {
		return Result{}, fmt.Errorf("source: %w", err)
	}
	target, err := repo.ResolveCommit(options.Target)
	if err != nil {
		return Result{}, fmt.Errorf("target: %w", err)
	}
	result := Result{Source: source, Target: target, Warnings: []string{}}
	parents, err := repo.Parents(target)
	if err != nil {
		return Result{}, fmt.Errorf("read target parents: %w", err)
	}
	if len(parents) == 0 {
		return Result{}, errors.New("target is a root commit, not a merge result")
	}
	sourceBase, err := repo.MergeBase(source, parents[0])
	if err != nil {
		return Result{}, fmt.Errorf("find where the source branched: %w", err)
	}
	sourceCommits, err := firstParentRange(repo, sourceBase, source)
	if err != nil {
		return Result{}, fmt.Errorf("list source commits: %w", err)
	}
	result.SourceCommits = len(sourceCommits)
	if len(sourceCommits) == 0 {
		result.Mode = mode
		result.Base = sourceBase
		result.Warnings = append(result.Warnings,
			"the source is already in the target's first-parent history; no notes written")
		return result, nil
	}

	if len(parents) > 1 {
		mode = ModeMerge
	} else if mode == ModeAuto {
		mode, err = detectMode(repo, sourceCommits, target)
		if err != nil {
			return Result{}, err
		}
	}
	result.Mode = mode

	var pairs []rewrite.Pair
	switch mode {
	case ModeSquash, ModeMerge:
		result.Base = parents[0]
		result.TargetCommits = 1
		for _, commit := range sourceCommits {
			pairs = append(pairs, rewrite.Pair{Old: commit, New: target})
		}
	case ModeRebase:
		base, found, err := nthFirstParent(repo, target, len(sourceCommits))
		if err != nil {
			return Result{}, err
		}
		if !found {
			return Result{}, fmt.Errorf("target has fewer than %d first-parent ancestors for a rebase merge", len(sourceCommits))
		}
		result.Base = base
		targetCommits, err := firstParentRange(repo, base, target)
		if err != nil {
			return Result{}, fmt.Errorf("list target commits: %w", err)
		}
		result.TargetCommits = len(targetCommits)
		var warnings []string
		pairs, warnings, err = pairByPatchID(repo, sourceCommits, targetCommits, newPatchIDBudget())
		if err != nil {
			return Result{}, err
		}
		result.Warnings = append(result.Warnings, warnings...)
	}
	if len(pairs) == 0 {
		result.Warnings = append(result.Warnings, "no source commit could be paired with a target commit")
		return result, nil
	}
	reprojected, err := provenance.ReprojectNotes(repo, pairs)
	if err != nil {
		return Result{}, fmt.Errorf("reproject attribution: %w", err)
	}
	result.Mapped = reprojected.Mapped
	result.Written = reprojected.Written
	result.Warnings = append(result.Warnings, reprojected.Warnings...)
	return result, nil
}

// detectMode tells a squash merge from a rebase merge of several commits. A
// rebase merge replays each source commit, so the target carries the same
// patch as the last source commit. A squash commit carries the combined
// patch of all of them. One source commit makes both methods identical.
// Patches are compared without context lines, so a rebase onto a main branch
// that changed lines next to the pull request's edits still pairs.
func detectMode(repo *gitcmd.Repo, sourceCommits []string, target string) (string, error) {
	if len(sourceCommits) == 1 {
		return ModeSquash, nil
	}
	targetPatch, err := repo.ChangePatchID(target)
	if err != nil {
		return "", fmt.Errorf("calculate target patch ID: %w", err)
	}
	sourcePatch, err := repo.ChangePatchID(sourceCommits[len(sourceCommits)-1])
	if err != nil {
		return "", fmt.Errorf("calculate source patch ID: %w", err)
	}
	if targetPatch == "" || targetPatch != sourcePatch {
		return ModeSquash, nil
	}
	_, found, err := nthFirstParent(repo, target, len(sourceCommits))
	if err != nil {
		return "", err
	}
	if !found {
		return ModeSquash, nil
	}
	return ModeRebase, nil
}

// firstParentRange lists the first-parent commits after base up to tip,
// oldest first.
func firstParentRange(repo *gitcmd.Repo, base, tip string) ([]string, error) {
	commits, err := repo.RevList(base, tip, maxMergeCommits+1)
	if err != nil {
		return nil, err
	}
	if len(commits) > maxMergeCommits {
		return nil, fmt.Errorf("merge range exceeds %d commits", maxMergeCommits)
	}
	for left, right := 0, len(commits)-1; left < right; left, right = left+1, right-1 {
		commits[left], commits[right] = commits[right], commits[left]
	}
	return commits, nil
}

// nthFirstParent walks n first parents back from commit.
func nthFirstParent(repo *gitcmd.Repo, commit string, n int) (string, bool, error) {
	current := commit
	for range n {
		parent, err := repo.Parent(current)
		if err != nil {
			return "", false, fmt.Errorf("read parent of %s: %w", current, err)
		}
		if parent == "" {
			return "", false, nil
		}
		current = parent
	}
	return current, true, nil
}

type patchIDBudget struct {
	calls    int
	deadline time.Time
	warned   bool
}

func newPatchIDBudget() *patchIDBudget {
	return &patchIDBudget{deadline: time.Now().Add(patchIDDeadline)}
}

func (budget *patchIDBudget) allow() bool {
	if budget.calls >= maxPatchIDCalls || time.Now().After(budget.deadline) {
		return false
	}
	budget.calls++
	return true
}

func (budget *patchIDBudget) exhausted(warnings []string) []string {
	if budget.warned {
		return warnings
	}
	budget.warned = true
	if budget.calls >= maxPatchIDCalls {
		return append(warnings, fmt.Sprintf(
			"patch ID budget of %d calls exceeded; remaining commits get no note", maxPatchIDCalls))
	}
	return append(warnings, "patch ID deadline exceeded; remaining commits get no note")
}

// pairByPatchID pairs each rebased target commit with the one source commit
// that has the same patch. Ambiguous, duplicate, and unmatched commits are
// skipped with a warning rather than guessed.
func pairByPatchID(
	repo *gitcmd.Repo,
	sourceCommits, targetCommits []string,
	budget *patchIDBudget,
) ([]rewrite.Pair, []string, error) {
	var warnings []string
	sourceByPatch := make(map[string][]string, len(sourceCommits))
	for _, commit := range sourceCommits {
		if !budget.allow() {
			warnings = budget.exhausted(warnings)
			continue
		}
		patch, err := repo.ChangePatchID(commit)
		if err != nil {
			return nil, nil, fmt.Errorf("calculate source patch ID %s: %w", commit, err)
		}
		if patch == "" {
			warnings = append(warnings, fmt.Sprintf("skipped source commit %s with an empty patch", commit))
			continue
		}
		sourceByPatch[patch] = append(sourceByPatch[patch], commit)
	}
	used := make(map[string]bool, len(sourceCommits))
	pairs := make([]rewrite.Pair, 0, len(targetCommits))
	for _, commit := range targetCommits {
		if !budget.allow() {
			warnings = budget.exhausted(warnings)
			continue
		}
		patch, err := repo.ChangePatchID(commit)
		if err != nil {
			return nil, nil, fmt.Errorf("calculate target patch ID %s: %w", commit, err)
		}
		if patch == "" {
			warnings = append(warnings, fmt.Sprintf("skipped target commit %s with an empty patch", commit))
			continue
		}
		sources := sourceByPatch[patch]
		switch {
		case len(sources) == 0:
			warnings = append(warnings, fmt.Sprintf("skipped target commit %s with no matching source patch", commit))
		case len(sources) > 1:
			warnings = append(warnings, fmt.Sprintf("skipped target commit %s with an ambiguous source patch", commit))
		case used[sources[0]]:
			warnings = append(warnings, fmt.Sprintf("skipped target commit %s with a duplicate source patch", commit))
		default:
			used[sources[0]] = true
			pairs = append(pairs, rewrite.Pair{Old: sources[0], New: commit})
		}
	}
	return pairs, warnings, nil
}
