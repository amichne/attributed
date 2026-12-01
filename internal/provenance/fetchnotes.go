package provenance

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/notes"
)

const (
	// fetchRetryAfter and fetchMaxAttempts bound the fetches for one
	// upstream commit that has no note yet, for example while the GitHub
	// Action is still writing it, so later commits retry a few times
	// instead of fetching on every commit.
	fetchRetryAfter  = time.Minute
	fetchMaxAttempts = 3
	fetchAttemptFile = "notes-fetch.json"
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
	Now       time.Time
}

// FetchNotesResult reports a fetch. Skipped explains a fetch IfMissing left
// out.
type FetchNotesResult struct {
	Remote  string
	Skipped string
	Merge   NotesMergeResult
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
	if options.IfMissing {
		reason, err := fetchNeeded(repo, upstream, tracked, options.Now)
		if err != nil || reason != "" {
			result.Skipped = reason
			return result, err
		}
	}
	if err := repo.FetchNotes(result.Remote); err != nil {
		return result, err
	}
	result.Merge, err = MergeRemoteNotes(repo)
	return result, err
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
	path := filepath.Join(repo.CommonDir, "attributed", fetchAttemptFile)
	var attempt fetchAttempt
	if data, err := os.ReadFile(path); err == nil {
		// A damaged record only resets the retry count.
		_ = json.Unmarshal(data, &attempt)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if attempt.Commit != upstream {
		attempt = fetchAttempt{Commit: upstream}
	} else if attempt.Attempts >= fetchMaxAttempts {
		return "upstream note still missing after retries", nil
	} else if now.Sub(attempt.Last) < fetchRetryAfter {
		return "fetched recently", nil
	}
	// A forge commit that never gets a note is still resolved once the
	// notes of what it merged are here. Failing to tell only fetches.
	if resolved, err := resolvesByContent(repo, upstream); err == nil && resolved {
		return "upstream resolves by content", nil
	}
	attempt.Attempts++
	attempt.Last = now
	if err := writeFetchAttempt(path, attempt); err != nil {
		return "", err
	}
	return "", nil
}

// resolvesByContent reports whether every file commit changed against its
// first parent has attribution from the local notes, as blame and the next
// commit would find it.
func resolvesByContent(repo *gitcmd.Repo, commit string) (bool, error) {
	parents, err := repo.Parents(commit)
	if err != nil {
		return false, err
	}
	parent := ""
	if len(parents) > 0 {
		parent = parents[0]
	}
	changes, err := repo.Changes(commit, parent)
	if err != nil {
		return false, err
	}
	finder := notes.NewFinder(repo)
	for _, change := range changes {
		if change.Status == 'D' {
			continue
		}
		blob, exists, err := repo.BlobID(commit, change.Path)
		if err != nil || !exists {
			return false, err
		}
		if _, found, _, err := finder.Find(commit, change.Path, blob); err != nil || !found {
			return false, err
		}
	}
	return true, nil
}

func writeFetchAttempt(path string, attempt fetchAttempt) error {
	data, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), fetchAttemptFile+".*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	_, writeErr := temp.Write(append(data, '\n'))
	closeErr := temp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(temp.Name())
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		_ = os.Remove(temp.Name())
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
