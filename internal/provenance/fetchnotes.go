package provenance

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
)

const (
	// fetchRetryAfter and fetchMaxAttempts bound the fetches for one
	// upstream commit that has no note yet, for example before another
	// clone pushes its notes, so later commits retry a few times instead
	// of fetching on every commit.
	fetchRetryAfter  = time.Minute
	fetchMaxAttempts = 3
	fetchAttemptFile = "notes-fetch.json"
	// retireAttemptFile bounds the fetches for one tip of the notes branch
	// in the same way.
	retireAttemptFile = "notes-branch-fetch.json"
)

// ErrNoUpstream reports a fetch without a remote on a branch that tracks
// none.
var ErrNoUpstream = errors.New("the current branch has no upstream remote; pass --remote")

// FetchNotesOptions chooses the remote and when to fetch.
type FetchNotesOptions struct {
	// Remote defaults to the remote of the current branch's upstream.
	Remote string
	// IfMissing fetches only when the upstream commit is in HEAD's history
	// and has no note, within the retry limits.
	IfMissing bool
	// OnBranch pushes backfilled notes to gitcmd.NotesOnBranch.
	OnBranch bool
	Now      time.Time
}

// FetchNotesResult reports a fetch. Skipped explains a fetch IfMissing left
// out. Backfill lists the notes IfMissing wrote afterward, and Pushed tells
// whether they reached the remote.
type FetchNotesResult struct {
	Remote  string
	Skipped string
	// Source is where the last merge read its notes.
	Source   gitcmd.RemoteNotes
	Merge    NotesMergeResult
	Backfill BackfillResult
	Pushed   bool
	// branchTip is the commit of gitcmd.NotesOnBranch that was merged, or
	// empty when the remote has no such branch.
	branchTip string
}

type fetchAttempt struct {
	Commit   string    `json:"commit"`
	Attempts int       `json:"attempts"`
	Last     time.Time `json:"last"`
}

// FetchNotes fetches the remote's attribution notes and merges them like
// the pre-push hook does: remote notes only add notes for commits that have
// none. After a pull, the commits it brought carry notes only once they are
// fetched, and a commit made before that marks the lines it inherits from
// them untracked, so the Git hooks run this with IfMissing.
//
// When the upstream commit still has no note after the merge, as for a
// commit GitHub created, where no hooks run, IfMissing backfills the notes
// that the pull request's notes resolve and pushes them, so later clones
// fetch them instead of fetching again. A failed push only warns: the next
// pre-push hook pushes them.
//
// IfMissing also fetches when the user's own fetch brought a new tip of the
// notes branch, and then moves those notes to the notes ref; see
// retireNotesBranch.
func FetchNotes(repo *gitcmd.Repo, options FetchNotesOptions) (FetchNotesResult, error) {
	upstreamRemote, upstream, tracked, err := repo.Upstream()
	if err != nil {
		return FetchNotesResult{}, err
	}
	result := FetchNotesResult{Remote: options.Remote}
	if result.Remote == "" {
		if !tracked {
			if options.IfMissing {
				result.Skipped = "no upstream"
				return result, nil
			}
			return result, ErrNoUpstream
		}
		result.Remote = upstreamRemote
	}
	seenTip := ""
	if options.IfMissing {
		reason, err := fetchNeeded(repo, upstream, tracked, options.Now)
		if err != nil {
			return result, err
		}
		if tracked && !options.OnBranch {
			if seenTip, err = newBranchTip(repo, result.Remote, options.Now); err != nil {
				return result, err
			}
		}
		if reason != "" && seenTip == "" {
			result.Skipped = reason
			return result, nil
		}
		// Only a pulled upstream commit without a note gets a backfill.
		if reason != "" {
			upstream = ""
		}
	}
	if err := fetchEveryNotes(repo, &result); err != nil || !options.IfMissing {
		return result, err
	}
	if seenTip != "" && result.branchTip == "" {
		// Another clone deleted the branch, and the tracking ref is stale.
		attempt := fetchAttempt{Commit: seenTip, Attempts: fetchMaxAttempts, Last: options.Now}
		if err := writeFetchAttempt(attemptPath(repo, retireAttemptFile), attempt); err != nil {
			return result, err
		}
	}
	if upstream != "" {
		if result.Backfill, err = BackfillNotes(repo, upstream); err != nil {
			return result, err
		}
	}
	retire := result.branchTip != "" && !options.OnBranch
	if len(result.Backfill.Commits) == 0 && !retire {
		return result, nil
	}
	target := gitcmd.NotesOnRef
	if options.OnBranch {
		target = gitcmd.NotesOnBranch
	}
	pushed, err := repo.PushNotes(result.Remote, target)
	if err != nil {
		// Without backfilled notes the push only served the cleanup, which
		// a read-only clone cannot do and need not hear about.
		if len(result.Backfill.Commits) > 0 {
			result.Backfill.Warnings = append(result.Backfill.Warnings,
				fmt.Sprintf("%v; your next push shares the backfilled notes", err))
		}
		return result, nil
	}
	result.Pushed = true
	if retire {
		retireNotesBranch(repo, result.Remote, result.branchTip, pushed)
	}
	return result, nil
}

// retireNotesBranch deletes the notes branch after its notes reached the
// notes ref, so that a forge stops listing it. pushed is the commit that the
// notes ref received. It lacks tip when another notes command in this clone
// replaced the fetched ref before the merge, and the branch then stays. The
// delete passes only while the branch still points to tip, so notes that
// another clone pushed since then stay too. A refusal needs no report: the
// branch moved, is gone already, or must not be deleted, and its notes are
// safe in each case.
func retireNotesBranch(repo *gitcmd.Repo, remote, tip, pushed string) {
	if contained, err := repo.IsAncestor(tip, pushed); err != nil || !contained {
		return
	}
	_ = repo.DeleteNotesBranch(remote, tip)
}

// newBranchTip returns the notes branch tip that the user's own fetch left in
// the remote-tracking ref, or "" when there is none or its attempts are used
// up. It needs no network, so a remote without the branch costs nothing.
func newBranchTip(repo *gitcmd.Repo, remote string, now time.Time) (string, error) {
	name := strings.TrimPrefix(gitcmd.NotesOnBranch.Ref(), "refs/heads/")
	tip, found, err := repo.RefValue("refs/remotes/" + remote + "/" + name)
	if err != nil || !found {
		return "", err
	}
	reason, err := allowAttempt(attemptPath(repo, retireAttemptFile), tip, now)
	if err != nil || reason != "" {
		return "", err
	}
	return tip, nil
}

// fetchEveryNotes fetches and merges the notes from each place the remote
// keeps them. It returns gitcmd.ErrNoRemoteNotes when none holds any.
func fetchEveryNotes(repo *gitcmd.Repo, result *FetchNotesResult) error {
	var missing error
	found := false
	for _, source := range gitcmd.EveryRemoteNotes() {
		result.Source = source
		err := repo.FetchNotes(result.Remote, source)
		if errors.Is(err, gitcmd.ErrNoRemoteNotes) {
			missing = err
			continue
		}
		if err != nil {
			return err
		}
		found = true
		if source == gitcmd.NotesOnBranch {
			// The merge removes the ref that holds the fetched tip.
			if result.branchTip, _, err = repo.RefValue(gitcmd.RemoteNotesRef); err != nil {
				return err
			}
		}
		merge, err := MergeRemoteNotes(repo)
		result.Merge.FastForwarded = result.Merge.FastForwarded || merge.FastForwarded
		result.Merge.Merged = result.Merge.Merged || merge.Merged
		result.Merge.Added += merge.Added
		result.Merge.Warnings = append(result.Merge.Warnings, merge.Warnings...)
		if err != nil {
			return err
		}
	}
	if found {
		return nil
	}
	return missing
}

// fetchNeeded returns why no fetch is needed, or "" after recording the
// attempt it allows.
func fetchNeeded(repo *gitcmd.Repo, upstream string, tracked bool, now time.Time) (string, error) {
	if !tracked {
		return "no upstream", nil
	}
	head, err := repo.Head()
	if err != nil || head == "" {
		return "no HEAD", err
	}
	merged, err := repo.IsAncestor(upstream, head)
	if err != nil || !merged {
		return "upstream not in HEAD's history", err
	}
	if _, found, err := repo.ReadNote(upstream); err != nil || found {
		return "upstream already has a note", err
	}
	return allowAttempt(attemptPath(repo, fetchAttemptFile), upstream, now)
}

func attemptPath(repo *gitcmd.Repo, name string) string {
	return filepath.Join(repo.CommonDir, "attributed", name)
}

// allowAttempt returns why commit gets no further fetch, or "" after
// recording the attempt it allows in the file at path.
func allowAttempt(path, commit string, now time.Time) (string, error) {
	var attempt fetchAttempt
	if data, err := os.ReadFile(path); err == nil {
		// A damaged record only resets the retry count.
		_ = json.Unmarshal(data, &attempt)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if attempt.Commit != commit {
		attempt = fetchAttempt{Commit: commit}
	} else if attempt.Attempts >= fetchMaxAttempts {
		return "upstream note still missing after retries", nil
	} else if now.Sub(attempt.Last) < fetchRetryAfter {
		return "fetched recently", nil
	}
	attempt.Attempts++
	attempt.Last = now
	if err := writeFetchAttempt(path, attempt); err != nil {
		return "", err
	}
	return "", nil
}

func writeFetchAttempt(path string, attempt fetchAttempt) error {
	data, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	return writeFileAtomically(path, append(data, '\n'))
}
