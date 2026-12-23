package provenance

import (
	"fmt"
	"slices"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/lock"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/store"
)

// A checkpoint describes worktree content and names the branch that was
// checked out. Git carries uncommitted files along when it switches between
// two branches at the same commit, and git stash carries them to wherever
// the stash is popped. The checkpoints of those files must move with them:
// an agent often edits first and creates the branch when it commits.

// HandleBranchCheckout follows a branch switch: it reprojects pending
// attribution, and on a switch that keeps HEAD's commit it moves the
// checkpoints of uncommitted files to the branch that is now checked out.
func HandleBranchCheckout(repo *gitcmd.Repo, oldCommit, newCommit string) (RewriteResult, error) {
	result, err := HandlePostCheckout(repo, oldCommit, newCommit)
	if err != nil || newCommit == "" || oldCommit != newCommit {
		return result, err
	}
	last, switched, err := repo.LastSwitch()
	if err != nil || !switched {
		return result, err
	}
	return result, followWorktree(repo, last.Source, newCommit, func(records []model.Checkpoint) bool {
		return recordedAfter(records, last.At)
	})
}

// followStash moves the checkpoints of a popped stash from the branch it was
// made on to the branch that is checked out.
func followStash(repo *gitcmd.Repo, stash string) error {
	base, err := repo.Parent(stash)
	if err != nil {
		return err
	}
	source, named, err := repo.StashedFrom(stash)
	if err != nil || !named {
		return err
	}
	return followWorktree(repo, source, base, func([]model.Checkpoint) bool { return false })
}

// recordedAfter reports whether a checkpoint is newer than moment. No
// checkpoint is newer than a switch that just happened, so one shows that
// Git reported an earlier switch again. What is left on its source branch
// was not in the worktree then and must stay. Git logs whole seconds.
func recordedAfter(records []model.Checkpoint, moment time.Time) bool {
	return slices.ContainsFunc(records, func(record model.Checkpoint) bool {
		recorded, err := time.Parse(time.RFC3339Nano, record.TS)
		return err == nil && recorded.Truncate(time.Second).After(moment)
	})
}

// followWorktree moves the unconsumed checkpoints recorded on source at base
// to the current branch when the worktree holds what they describe. It does
// nothing unless base is HEAD: on another base the committed lines under the
// edits can differ. followed reports whether the log shows that the move was
// already made.
func followWorktree(
	repo *gitcmd.Repo,
	source, base string,
	followed func([]model.Checkpoint) bool,
) error {
	dataStore := store.New(repo.GitDir)
	held, err := lock.Acquire(dataStore.LockPath(), lockTimeout)
	if err != nil {
		return err
	}
	defer held.Release()
	head, err := repo.Head()
	if err != nil {
		return err
	}
	branchRef, _, err := repo.CurrentBranchRef()
	if err != nil {
		return err
	}
	if head != base || branchRef == source {
		return nil
	}
	state, err := dataStore.ReadState()
	if err != nil {
		return err
	}
	records, _, err := dataStore.ReadCheckpoints()
	if err != nil {
		return err
	}
	var left []model.Checkpoint
	for _, record := range records {
		if !checkpointConsumed(record, state) && recordMatchesContext(record, source, base) {
			left = append(left, record)
		}
	}
	if len(left) == 0 || followed(records) {
		return nil
	}
	dirty, err := dirtyPathSet(repo)
	if err != nil {
		return err
	}
	open := map[uint64]bool{}
	for _, record := range unpairedShellPre(records) {
		open[record.Seq] = true
	}
	_, stashes, err := repo.RefValue(stashRef)
	if err != nil {
		return err
	}
	if stashes && slices.ContainsFunc(left, func(record model.Checkpoint) bool {
		carried, stayed := splitByDirty(record, dirty)
		return len(stayed) > 0 && (len(carried) > 0 || open[record.Seq])
	}) {
		next := max(state.LastCheckpointSeq, records[len(records)-1].Seq) + 1
		return splitCheckpoints(dataStore, state, source, branchRef, left, dirty, next)
	}
	moves := map[uint64]store.CheckpointMove{}
	for _, record := range left {
		if !open[record.Seq] && !describesWorktree(record, dirty) {
			continue
		}
		moves[record.Seq] = store.CheckpointMove{
			BaseCommit: base,
			BranchRef:  branchRef,
			LaneID:     laneOnBranch(record, branchRef, state),
		}
	}
	if err := dataStore.MoveCheckpoints(source, moves); err != nil {
		return fmt.Errorf("move checkpoints to the checked out branch: %w", err)
	}
	return nil
}

// splitCheckpoints divides records that describe both files the worktree
// holds and files that a stash holds. Sequence numbers are unique in the
// log, so what stays on source is recorded again as edits at its end. All of
// it is, in its first order, because a file's snapshots replay in sequence.
// Shell records keep their identity and move even when no file is left in
// them, so a start and its end stay a pair.
func splitCheckpoints(
	dataStore store.Store,
	state model.State,
	source, branchRef string,
	left []model.Checkpoint,
	dirty map[string]bool,
	next uint64,
) error {
	lane := model.CheckpointLaneID(next)
	moves := map[uint64]store.CheckpointMove{}
	drop := map[uint64]bool{}
	for _, record := range left {
		carried, stayed := splitByDirty(record, dirty)
		if len(stayed) > 0 {
			again := record
			again.Seq = next
			again.LaneID = lane
			again.Kind = model.CheckpointKindEdit
			again.EventID = ""
			again.Files = stayed
			if err := dataStore.AppendCheckpoint(again); err != nil {
				return fmt.Errorf("keep stashed files of checkpoint %d: %w", record.Seq, err)
			}
			next++
		}
		if len(carried) == 0 && record.Kind == model.CheckpointKindEdit {
			drop[record.Seq] = true
			continue
		}
		moves[record.Seq] = store.CheckpointMove{
			BaseCommit: record.BaseCommit,
			BranchRef:  branchRef,
			LaneID:     laneOnBranch(record, branchRef, state),
			Files:      carried,
		}
	}
	if err := dataStore.MoveCheckpoints(source, moves); err != nil {
		return fmt.Errorf("move checkpoints to the checked out branch: %w", err)
	}
	if len(drop) == 0 {
		return nil
	}
	if _, err := dataStore.DropCheckpointRecords(drop); err != nil {
		return fmt.Errorf("drop checkpoints recorded again: %w", err)
	}
	return nil
}

// splitByDirty separates the files of record that the worktree holds
// uncommitted from the others. Neither result is nil.
func splitByDirty(record model.Checkpoint, dirty map[string]bool) (carried, stayed []model.Snapshot) {
	carried, stayed = []model.Snapshot{}, []model.Snapshot{}
	for _, file := range record.Files {
		if dirty[file.Path] {
			carried = append(carried, file)
		} else {
			stayed = append(stayed, file)
		}
	}
	return carried, stayed
}

// describesWorktree reports whether record can explain an uncommitted file.
// One whose files are all clean describes edits that stayed behind, for
// example in a stash. One without files marks a shell command that started
// in a clean worktree.
func describesWorktree(record model.Checkpoint, dirty map[string]bool) bool {
	return len(record.Files) == 0 ||
		slices.ContainsFunc(record.Files, func(file model.Snapshot) bool { return dirty[file.Path] })
}

// laneOnBranch keeps the lane of a moved record unless branchRef already
// consumed that lane past it. The record then opens a lane of its own.
func laneOnBranch(record model.Checkpoint, branchRef string, state model.State) string {
	record.BranchRef = branchRef
	if checkpointConsumed(record, state) {
		return model.CheckpointLaneID(record.Seq)
	}
	return record.LaneID
}
