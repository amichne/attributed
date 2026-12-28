package provenance

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/amichne/attributed/internal/engine"
	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/lock"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
)

const (
	// maxBackfillCommits bounds the commits without notes that one backfill
	// walks back from the tip.
	maxBackfillCommits = 64
	backfillLedgerFile = "backfilled-notes.json"
	// adoptionSlack allows for clocks that disagree between the clone that
	// wrote the first note and the forge that made a later merge commit.
	adoptionSlack = 24 * time.Hour
)

// BackfillResult reports the notes a backfill wrote, oldest commit first.
type BackfillResult struct {
	Commits  []string
	Warnings []string
}

// backfillLedger maps each commit with a backfilled note to the note's blob
// ID, so a different note the remote holds for that commit replaces it in
// MergeRemoteNotes instead of stopping the push as a conflict.
type backfillLedger map[string]string

// BackfillNotes writes notes for the commits a forge created without
// running hooks, such as squash, rebase, and merge commits on GitHub. It
// walks the first-parent history of tip back to the first noted commit and
// writes a note for each commit whose changed files all resolve from the
// notes already here: by their exact content or by reconstructing the pull
// request's content. A commit with a file that does not resolve, such as a
// direct push without attribution, gets no note.
//
// The note holds what blame and the next commit would find anyway, so it
// adds no new claim. Writing it lets tools that read notes directly see the
// attribution, and pushing it spares other clones the work.
//
// The backfill runs from a hook after a pull, so it downloads nothing: in a
// partial clone, a commit whose trees or blobs are not here gets no note,
// and a clone that has them writes and pushes it instead.
func BackfillNotes(repo *gitcmd.Repo, tip string) (result BackfillResult, err error) {
	commonLock, err := lock.Acquire(filepath.Join(repo.CommonDir, "attributed", "notes.lock"), lockTimeout)
	if err != nil {
		return result, err
	}
	defer commonLock.Release()
	defer repo.AvoidLazyFetch()()
	defer repo.StartBatch()()
	commits, err := unnotedFirstParents(repo, tip)
	if err != nil || len(commits) == 0 {
		return result, err
	}
	ledger, err := loadBackfillLedger(repo)
	if err != nil {
		return result, err
	}
	finder := notes.NewFinder(repo)
	for _, commit := range commits {
		note, complete, err := backfilledNote(repo, finder, commit)
		if errors.Is(err, gitcmd.ErrObjectNotLocal) {
			continue
		}
		if err != nil {
			return result, err
		}
		if !complete {
			continue
		}
		data, err := notes.Encode(note)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("skipped backfilling the note on %s: %v", commit, err))
			continue
		}
		blob, err := repo.HashContent(data)
		if err != nil {
			return result, err
		}
		if err := repo.WriteNote(commit, data); err != nil {
			return result, fmt.Errorf("write backfilled note %s: %w", commit, err)
		}
		finder.Remember(commit, note)
		ledger[commit] = blob
		result.Commits = append(result.Commits, commit)
	}
	if len(result.Commits) == 0 {
		return result, nil
	}
	return result, saveBackfillLedger(repo, ledger)
}

// unnotedFirstParents returns the commits from tip back to the first noted
// one, oldest first, so each backfilled note is visible to the next.
//
// The walk also stops at commits made before the first attribution note,
// less adoptionSlack: a forge can only have merged noted work after notes
// existed. Without that stop, the first pull after a team adopts Attributed
// would try to resolve maxBackfillCommits commits from before adoption,
// none of which can resolve.
func unnotedFirstParents(repo *gitcmd.Repo, tip string) ([]string, error) {
	adopted, found, err := repo.NotesStart()
	if err != nil || !found {
		return nil, err
	}
	history, err := repo.FirstParentTimes(tip, maxBackfillCommits)
	if err != nil {
		return nil, err
	}
	earliest := adopted.Add(-adoptionSlack)
	var commits []string
	for _, entry := range history {
		if entry.Time.Before(earliest) {
			break
		}
		if _, noted, err := repo.ReadNote(entry.Commit); err != nil || noted {
			if err != nil {
				return nil, err
			}
			break
		}
		commits = append(commits, entry.Commit)
	}
	slices.Reverse(commits)
	return commits, nil
}

// backfilledNote builds the note for commit from what Find returns for each
// file it changed against its first parent. A file that attribution does not
// cover stays out of the note, as in a note a commit hook writes. complete is
// false when another file does not resolve or no file is left.
func backfilledNote(repo *gitcmd.Repo, finder *notes.Finder, commit string) (model.Note, bool, error) {
	parents, err := repo.Parents(commit)
	if err != nil {
		return model.Note{}, false, err
	}
	parent := ""
	if len(parents) > 0 {
		parent = parents[0]
	}
	changes, err := repo.Changes(commit, parent)
	if err != nil {
		return model.Note{}, false, err
	}
	note := model.Note{
		Version:  model.NoteVersion,
		Files:    map[string]model.NoteFile{},
		Sessions: map[string]model.NoteSession{},
	}
	sources := map[string]model.Note{}
	for _, change := range changes {
		if change.Status == 'D' {
			continue
		}
		blob, exists, err := repo.BlobID(commit, change.Path)
		if errors.Is(err, gitcmd.ErrNotBlob) {
			// A submodule replaced the file.
			continue
		}
		if err != nil || !exists {
			return model.Note{}, false, err
		}
		source, found, _, err := finder.Find(commit, change.Path, blob)
		if err != nil {
			return model.Note{}, false, err
		}
		if !found {
			if covered, err := attributable(repo, blob); err != nil || covered {
				return model.Note{}, false, err
			}
			continue
		}
		file, ok := source.Files[change.Path]
		if !ok || file.Blob != blob {
			return model.Note{}, false, nil
		}
		note.Files[change.Path] = model.NoteFile{Blob: blob, Ranges: file.Ranges}
		sources[change.Path] = source
	}
	if len(note.Files) == 0 {
		return model.Note{}, false, nil
	}
	// Each session the ranges name comes from the first file, in path
	// order, whose source note records it, so the same notes always give
	// the same bytes.
	paths := slices.Sorted(maps.Keys(note.Files))
	for _, path := range paths {
		for _, value := range note.Files[path].Ranges {
			key := model.NoteSessionKey(value.Attribution.Agent, value.Attribution.Session)
			if _, ok := note.Sessions[key]; ok {
				continue
			}
			if session, ok := sources[path].Sessions[key]; ok {
				note.Sessions[key] = session
			}
		}
	}
	return note, true, nil
}

// attributable reports whether attribution covers blob. It leaves out binary
// files and files past the engine's size limits.
func attributable(repo *gitcmd.Repo, blob string) (bool, error) {
	content, err := repo.ReadBlob(blob)
	if errors.Is(err, gitcmd.ErrOutputLimit) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = engine.SplitLines(content)
	return err == nil, nil
}

func backfillLedgerPath(repo *gitcmd.Repo) string {
	return filepath.Join(repo.CommonDir, "attributed", backfillLedgerFile)
}

// loadBackfillLedger reads the ledger. A damaged ledger only forgets which
// notes were backfilled, so their conflicts stop a push as before.
func loadBackfillLedger(repo *gitcmd.Repo) (backfillLedger, error) {
	ledger := backfillLedger{}
	data, err := os.ReadFile(backfillLedgerPath(repo))
	if errors.Is(err, os.ErrNotExist) {
		return ledger, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", backfillLedgerPath(repo), err)
	}
	var stored map[string]string
	if json.Unmarshal(data, &stored) != nil {
		return ledger, nil
	}
	for commit, blob := range stored {
		if model.ValidObjectID(commit) && model.ValidObjectID(blob) {
			ledger[commit] = blob
		}
	}
	return ledger, nil
}

func saveBackfillLedger(repo *gitcmd.Repo, ledger backfillLedger) error {
	path := backfillLedgerPath(repo)
	if len(ledger) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", path, err)
		}
		return nil
	}
	data, err := json.Marshal(map[string]string(ledger))
	if err != nil {
		return err
	}
	return writeFileAtomically(path, append(data, '\n'))
}

// supersedeBackfills runs under the notes lock before a merge of remote
// notes. A backfilled note the remote now holds too needs no ledger entry.
// A backfilled note for which the remote holds a different note, such as
// one another clone backfilled first, is removed, so the merge adds the
// remote's note instead of reporting a conflict. A note that is no longer
// the one backfilled is left alone.
func supersedeBackfills(repo *gitcmd.Repo, remote string) ([]string, error) {
	ledger, err := loadBackfillLedger(repo)
	if err != nil || len(ledger) == 0 {
		return nil, err
	}
	local, err := repo.ListNotes()
	if err != nil {
		return nil, err
	}
	remoteNotes, err := noteBlobs(repo, remote, "fetched remote notes")
	if err != nil {
		return nil, err
	}
	commits := slices.Sorted(maps.Keys(ledger))
	var warnings []string
	for _, commit := range commits {
		blob := ledger[commit]
		if local[commit] != blob {
			delete(ledger, commit)
			continue
		}
		remoteBlob, found := remoteNotes[commit]
		if !found {
			continue
		}
		delete(ledger, commit)
		if remoteBlob == blob {
			continue
		}
		if err := repo.DeleteNoteRef(attributionNotesRef, commit); err != nil {
			return warnings, fmt.Errorf("replace backfilled note %s: %w", commit, err)
		}
		warnings = append(warnings, fmt.Sprintf("replaced the backfilled note on %s with the remote's", commit))
	}
	return warnings, saveBackfillLedger(repo, ledger)
}

func writeFileAtomically(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	_, writeErr := temp.Write(data)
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
