package provenance

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/amichne/attributed/internal/engine"
	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/lock"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
	"github.com/amichne/attributed/internal/store"
)

// A commit made inside an agent's shell command lands before the command's
// shell_post, so nothing explains the lines the command wrote. A denied
// command leaves the same open window, and the next commit is then a
// person's. Annotate therefore notes the lines as the commit author's and
// lists them in State.WindowCommits. The shell_post proves that the command
// ran and claims them.

// maxWindowCommits bounds the commits that wait for one shell_post. A window
// that made more is a command that never ran.
const maxWindowCommits = 16

// openWindows are the unpaired shell_pre checkpoints that a new commit may
// belong to.
type openWindows struct {
	sequences []uint64
	// foreign holds those recorded on another branch, for a command that
	// renames the branch it commits to. Their files show what was in the
	// worktree before the command, but they stay queued for their branch.
	foreign []model.Checkpoint
	// earlier is the commit before this one in the same windows, if any.
	earlier model.WindowCommit
	// opened reports that a window opened after earlier was made. The lines
	// earlier left unexplained existed before that window, so its shell_post
	// proves nothing about them and they are not carried on.
	opened bool
}

func (windows openWindows) none() bool { return len(windows.sequences) == 0 }

// openWindowsFor finds the windows that were open when a commit continuing
// one of bases was made: a window opened on a base, or one that already made
// the base commit.
func openWindowsFor(
	records []model.Checkpoint,
	state model.State,
	bases []string,
	branchRef string,
) openWindows {
	var windows openWindows
	waiting := state.WindowCommits
	if len(waiting) < maxWindowCommits {
		for _, commit := range waiting {
			if slices.Contains(bases, commit.Commit) {
				windows.earlier = commit
			}
		}
	}
	for _, record := range unpairedShellPre(records) {
		onBase := slices.Contains(bases, record.BaseCommit)
		if !onBase && !slices.Contains(windows.earlier.Windows, record.Seq) {
			continue
		}
		windows.sequences = append(windows.sequences, record.Seq)
		if !slices.Contains(windows.earlier.Windows, record.Seq) {
			windows.opened = true
		}
		// A commit that consumed the record already holds what it shows.
		if onBase && record.BranchRef != branchRef && !checkpointConsumed(record, state) {
			windows.foreign = append(windows.foreign, record)
		}
	}
	return windows
}

// commandCanAuthor reports whether an open window may claim the unexplained
// lines of a commit. A merge, cherry-pick, or revert brings lines that
// already existed elsewhere; an amend of a noted merge does not.
func commandCanAuthor(action string, merges bool) bool {
	switch action {
	case "commit", "commit (initial)", amendAction:
		return !merges
	default:
		return false
	}
}

// waitingCommits adds commit to the commits that wait for a shell_post. One
// command can commit on several branches, so a commit that this one does not
// continue still waits while they share an open window. All of them stop
// waiting once no window is open.
func waitingCommits(waiting []model.WindowCommit, windows openWindows, commit model.WindowCommit) []model.WindowCommit {
	if windows.none() {
		return nil
	}
	commit.Windows = windows.sequences
	if windows.earlier.Commit != "" && !windows.opened {
		for path, file := range windows.earlier.Files {
			if _, changed := commit.Files[path]; !changed {
				commit.Files[path] = model.UnexplainedFile{Blob: file.Blob, Spans: file.Spans}
			}
		}
	}
	var kept []model.WindowCommit
	for _, other := range waiting {
		if slices.ContainsFunc(other.Windows, func(seq uint64) bool { return slices.Contains(windows.sequences, seq) }) {
			kept = append(kept, other)
		}
	}
	if len(kept) >= maxWindowCommits {
		kept = nil
	}
	return append(kept, commit)
}

// markEarlier flags the lines of the starting snapshot of path that the
// earlier commit of the same windows left unexplained. The snapshot holds
// the pending file when there is one, else the file at base.
func (windows openWindows) markEarlier(
	repo *gitcmd.Repo,
	state model.State,
	base, path string,
	snapshot engine.Snapshot,
) (engine.Snapshot, error) {
	if windows.opened {
		return snapshot, nil
	}
	if pending, ok := state.Pending.Files[path]; ok {
		if file, found := windows.earlier.Pending[path]; found && file.Blob == pending.Blob {
			return markUnexplained(snapshot, file), nil
		}
		return snapshot, nil
	}
	file, found := windows.earlier.Files[path]
	if !found || windows.earlier.Commit != base {
		return snapshot, nil
	}
	blob, exists, err := repo.BlobID(base, path)
	if err != nil || !exists || blob != file.Blob {
		return snapshot, err
	}
	return markUnexplained(snapshot, file), nil
}

// countUnexplained adds what a command itself changed in path, beyond the
// replayed evidence, to the counts of its commit. A deletion is a line that
// the worktree lost: one that only the commit lacks was not staged.
func countUnexplained(
	repo *gitcmd.Repo,
	commit *model.WindowCommit,
	path string,
	replayed engine.Snapshot,
	author model.Attribution,
) error {
	blob, committed, err := repo.BlobID(commit.Commit, path)
	if err != nil {
		return err
	}
	var content []byte
	if committed {
		if content, err = repo.ReadBlob(blob); err != nil {
			return err
		}
	}
	worktree, exists, _, err := repo.WorktreeFile(path)
	if err != nil {
		return err
	}
	if !exists {
		worktree = content
	}
	added, err := changedLines(replayed, content, author)
	if err != nil {
		return err
	}
	deleted, err := changedLines(replayed, worktree, author)
	if err != nil {
		return err
	}
	commit.Added += added.Added
	commit.Deleted += deleted.Deleted
	return nil
}

// changedLines counts the lines between a snapshot and content. Content that
// attribution does not support has none.
func changedLines(from engine.Snapshot, content []byte, author model.Attribution) (engine.TransitionStats, error) {
	if _, err := engine.SplitLines(content); err != nil {
		return engine.TransitionStats{}, nil
	}
	_, stats, err := engine.ReplayWithStats(from, []engine.Transition{{Content: content, Attribution: author}})
	if err != nil {
		return engine.TransitionStats{}, err
	}
	return stats[0], nil
}

func addUnexplained(files map[string]model.UnexplainedFile, path, blob string, spans []model.LineSpan) {
	if len(spans) > 0 {
		files[path] = model.UnexplainedFile{Blob: blob, Spans: spans}
	}
}

// markUnexplained flags the lines in file that no evidence explained when an
// earlier commit of the same windows was annotated.
func markUnexplained(snapshot engine.Snapshot, file model.UnexplainedFile) engine.Snapshot {
	attributions := slices.Clone(snapshot.Attributions)
	forEachLine(file.Spans, len(attributions), func(line int) {
		if attributions[line].Author == model.AuthorHuman {
			attributions[line].Unexplained = true
		}
	})
	return engine.Snapshot{Lines: snapshot.Lines, Attributions: attributions}
}

// splitUnexplained returns snapshot without its Unexplained flags, which no
// stored range can carry, and the spans of the flagged lines.
func splitUnexplained(snapshot engine.Snapshot) (engine.Snapshot, []model.LineSpan) {
	attributions := slices.Clone(snapshot.Attributions)
	var spans []model.LineSpan
	for line := range attributions {
		if !attributions[line].Unexplained {
			continue
		}
		attributions[line].Unexplained = false
		if last := len(spans) - 1; last >= 0 && spans[last].End == line {
			spans[last].End = line + 1
		} else {
			spans = append(spans, model.LineSpan{Start: line + 1, End: line + 1})
		}
	}
	return engine.Snapshot{Lines: snapshot.Lines, Attributions: attributions}, spans
}

func forEachLine(spans []model.LineSpan, lineCount int, visit func(line int)) {
	for _, span := range spans {
		for line := span.Start - 1; line < min(span.End, lineCount); line++ {
			visit(line)
		}
	}
}

// lockCapture takes the locks that recording an event needs. Claiming the
// commits of a shell window rewrites notes, and the common notes lock comes
// before the worktree lock everywhere. Other events, the ordinary case, must
// not wait for note work in another worktree.
func lockCapture(repo *gitcmd.Repo, dataStore store.Store, kind string) (func(), error) {
	needsNotes := false
	for {
		release := func() {}
		if needsNotes {
			common, err := lock.Acquire(filepath.Join(repo.CommonDir, "attributed", "notes.lock"), lockTimeout)
			if err != nil {
				return nil, err
			}
			release = func() { _ = common.Release() }
		}
		held, err := lock.Acquire(dataStore.LockPath(), lockTimeout)
		if err != nil {
			release()
			return nil, err
		}
		releaseBoth := func() {
			_ = held.Release()
			release()
		}
		if kind != model.CheckpointKindShellPost || needsNotes {
			return releaseBoth, nil
		}
		state, _, err := dataStore.ReadStateForUpdate()
		if err != nil {
			releaseBoth()
			return nil, err
		}
		if len(state.WindowCommits) == 0 {
			return releaseBoth, nil
		}
		releaseBoth()
		needsNotes = true
	}
}

// claimedWindow is the state after a shell_post claimed the commits of its
// window.
type claimedWindow struct {
	state model.State
	// before replaces the shell_pre as the state that the shell_post is
	// compared with: what the last commit of the window left uncommitted.
	before model.Checkpoint
	// current reports whether that last commit is still HEAD, so what the
	// command wrote after it can be recorded.
	current  bool
	warnings []string
}

// claimWindow gives the unexplained lines of every commit that window made
// to author, and persists the state without them. The second result is false
// when the window made no commit. The caller holds the notes lock and the
// worktree lock.
func claimWindow(
	repo *gitcmd.Repo,
	dataStore store.Store,
	state model.State,
	window model.Checkpoint,
	head string,
	author model.Attribution,
) (claimedWindow, bool, error) {
	var made, others []model.WindowCommit
	for _, commit := range state.WindowCommits {
		if slices.Contains(commit.Windows, window.Seq) {
			made = append(made, commit)
		} else {
			others = append(others, commit)
		}
	}
	if len(made) == 0 {
		return claimedWindow{}, false, nil
	}
	claimed := claimedWindow{state: state, before: window}
	for _, commit := range made {
		warnings, err := claimCommit(repo, commit, author)
		claimed.warnings = append(claimed.warnings, warnings...)
		if err != nil {
			return claimedWindow{}, false, fmt.Errorf("claim commit %s: %w", commit.Commit, err)
		}
	}
	claimed.state.WindowCommits = others
	last := made[len(made)-1]
	if last.Commit == head && state.LastAnnotatedCommit == head {
		pending, err := explainedPending(repo, head, state.Pending.Files, last.Pending)
		if err != nil {
			return claimedWindow{}, false, err
		}
		claimed.current = true
		claimed.state.Pending.Files = pending
		claimed.before.Files = pendingSnapshots(pending)
	}
	if err := writeRewriteState(repo, dataStore, claimed.state); err != nil {
		return claimedWindow{}, false, err
	}
	return claimed, true, nil
}

// claimCommit rewrites the note of one window commit. A note that a remote
// may already hold stays as it is: another clone never accepts a change to a
// note it has, so the next push would stop.
func claimCommit(repo *gitcmd.Repo, commit model.WindowCommit, author model.Attribution) ([]string, error) {
	if len(commit.Files) == 0 && commit.Added == 0 && commit.Deleted == 0 {
		return nil, nil
	}
	pushed, err := onRemoteBranch(repo, commit.Commit)
	if err != nil {
		return nil, err
	}
	if pushed {
		return []string{fmt.Sprintf(
			"kept the lines this command committed in %s as the commit author's: the commit was already pushed",
			commit.Commit)}, nil
	}
	data, found, err := repo.ReadNote(commit.Commit)
	if err != nil || !found {
		return nil, err
	}
	note, err := notes.Decode(data)
	if err != nil {
		return nil, err
	}
	claimed := model.NoteSession{Added: commit.Added, Deleted: commit.Deleted}
	for path, unexplained := range commit.Files {
		file, noted := note.Files[path]
		if !noted || file.Blob != unexplained.Blob {
			continue
		}
		ranges, lines, err := claimLines(repo, file, unexplained.Spans, author)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		note.Files[path] = model.NoteFile{Blob: file.Blob, Ranges: ranges}
		claimed.Accepted += lines
	}
	if claimed.Accepted == 0 && claimed.Added == 0 && claimed.Deleted == 0 {
		return nil, nil
	}
	if author.Session != "" {
		sessions := sessionMetrics{}
		for key, session := range note.Sessions {
			sessions[key] = &session
		}
		session := ensureSession(sessions, author)
		session.Accepted += claimed.Accepted
		session.Added += claimed.Added
		session.Deleted += claimed.Deleted
		note.Sessions = materializeSessionMetrics(sessions)
	}
	updated, err := notes.Encode(note)
	if err != nil {
		return nil, err
	}
	_, err = repo.ReplaceNoteRefIfEqual(attributionNotesRef, commit.Commit, data, updated)
	return nil, err
}

func claimLines(
	repo *gitcmd.Repo,
	file model.NoteFile,
	spans []model.LineSpan,
	author model.Attribution,
) ([]model.Range, int, error) {
	content, err := repo.ReadBlob(file.Blob)
	if err != nil {
		return nil, 0, err
	}
	snapshot, err := engine.NewSnapshot(content, file.Ranges)
	if err != nil {
		return nil, 0, err
	}
	claimed := 0
	forEachLine(spans, len(snapshot.Attributions), func(line int) {
		if snapshot.Attributions[line].Author == model.AuthorHuman {
			snapshot.Attributions[line] = author
			claimed++
		}
	})
	ranges, err := snapshot.Ranges()
	return ranges, claimed, err
}

func onRemoteBranch(repo *gitcmd.Repo, commit string) (bool, error) {
	branches, _, err := repo.BranchesContaining(commit)
	return slices.ContainsFunc(branches, func(branch string) bool {
		return strings.HasPrefix(branch, "refs/remotes/")
	}), err
}

// explainedPending takes the unexplained lines out of the pending files. The
// shell_post snapshots the worktree next, so its checkpoint adds them again
// as the agent's. Lines that head already holds stay, as its claimed note
// attributes them: the next commit would count them a second time.
func explainedPending(
	repo *gitcmd.Repo,
	head string,
	files map[string]model.PendingFile,
	unexplained map[string]model.UnexplainedFile,
) (map[string]model.PendingFile, error) {
	// No note can hold an unexplained line, so this marks what head lacks.
	uncommitted := model.Attribution{Author: model.AuthorHuman, Unexplained: true}
	blobCache := newRewriteBlobCache()
	explained := make(map[string]model.PendingFile, len(files))
	for path, file := range files {
		lines, found := unexplained[path]
		if !found || lines.Blob != file.Blob {
			explained[path] = file
			continue
		}
		content, err := repo.ReadBlob(file.Blob)
		if err != nil {
			return nil, err
		}
		snapshot, err := engine.NewSnapshot(content, file.Ranges)
		if err != nil {
			return nil, fmt.Errorf("pending %s: %w", path, err)
		}
		layer, noted, err := headLayer(repo, head, path, blobCache)
		if err != nil {
			return nil, fmt.Errorf("committed %s: %w", path, err)
		}
		var layers []engine.Snapshot
		if noted {
			layers = append(layers, layer)
		}
		committed, err := engine.ProjectLayered(layers, content, uncommitted)
		if err != nil {
			return nil, fmt.Errorf("committed %s: %w", path, err)
		}
		drop := make([]bool, len(snapshot.Lines))
		forEachLine(lines.Spans, len(drop), func(line int) {
			if committed.Attributions[line] == uncommitted {
				drop[line] = true
				return
			}
			snapshot.Attributions[line] = committed.Attributions[line]
		})
		kept := engine.Snapshot{}
		for line, dropped := range drop {
			if !dropped {
				kept.Lines = append(kept.Lines, snapshot.Lines[line])
				kept.Attributions = append(kept.Attributions, snapshot.Attributions[line])
			}
		}
		if len(kept.Lines) == 0 {
			// A file the command created has nothing left to keep.
			if _, exists, err := repo.BlobID(head, path); err != nil {
				return nil, err
			} else if !exists {
				continue
			}
		}
		blob, err := repo.HashBytes([]byte(strings.Join(kept.Lines, "")))
		if err != nil {
			return nil, err
		}
		ranges, err := kept.Ranges()
		if err != nil {
			return nil, fmt.Errorf("pending %s: %w", path, err)
		}
		explained[path] = model.PendingFile{Blob: blob, Ranges: ranges}
	}
	return explained, nil
}

func pendingSnapshots(files map[string]model.PendingFile) []model.Snapshot {
	snapshots := make([]model.Snapshot, 0, len(files))
	for path, file := range files {
		snapshots = append(snapshots, model.Snapshot{Path: path, Exists: true, Blob: file.Blob})
	}
	sort.Slice(snapshots, func(i, j int) bool { return snapshots[i].Path < snapshots[j].Path })
	return snapshots
}
