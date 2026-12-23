package provenance

import (
	"fmt"
	"slices"
	"strings"

	"github.com/amichne/attributed/internal/engine"
	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
)

const amendAction = "commit (amend)"

// commitOrigin names the commit whose attribution a new commit continues.
// An ordinary commit continues its first parent. An amend continues the
// commit it replaced: the edits since then were recorded on top of it.
type commitOrigin struct {
	// base is the commit whose note, pending state, and paths the replay
	// starts from.
	base string
	// deltas are the paths the new commit changes relative to base.
	deltas []gitcmd.Change
	// unnoted is the replaced commit when it has no note to start from. Its
	// content then joins the replay as the commit author's, between the
	// evidence recorded before it and the evidence recorded after it.
	unnoted string
}

// evidenceBases lists the base commits whose checkpoints explain the commit,
// oldest first.
func (origin commitOrigin) evidenceBases() []string {
	if origin.unnoted == "" {
		return []string{origin.base}
	}
	return []string{origin.base, origin.unnoted}
}

// amends reports whether the replay starts from a replaced commit's note.
func (origin commitOrigin) amends(parent string) bool {
	return origin.base != parent
}

func originOf(repo *gitcmd.Repo, head, parent, action string, changes []gitcmd.Change) (commitOrigin, error) {
	origin := commitOrigin{base: parent, deltas: changes}
	replaced, amended, err := amendedCommit(repo, head, action)
	if err != nil || !amended {
		return origin, err
	}
	if _, noted, err := repo.ReadNote(replaced); err != nil {
		return commitOrigin{}, err
	} else if !noted {
		origin.unnoted = replaced
		return origin, nil
	}
	origin.base = replaced
	origin.deltas, err = repo.Changes(head, replaced)
	return origin, err
}

// amendedCommit returns the commit that git commit --amend replaced with
// head. A rebase also amends commits while it replays them, but its reflog
// action differs, and post-rewrite maps those.
func amendedCommit(repo *gitcmd.Repo, head, action string) (string, bool, error) {
	if !strings.HasPrefix(action, amendAction) {
		return "", false, nil
	}
	previous, found, err := repo.PreviousHead()
	if err != nil || !found || previous == head {
		return "", false, err
	}
	same, err := sameParents(repo, previous, head)
	return previous, same, err
}

func sameParents(repo *gitcmd.Repo, left, right string) (bool, error) {
	leftParents, err := repo.Parents(left)
	if err != nil {
		return false, err
	}
	rightParents, err := repo.Parents(right)
	return slices.Equal(leftParents, rightParents), err
}

// replacedContent returns the content of path in a replaced commit without a
// note, as one transition of the commit author. Content that attribution
// does not support yields none.
func replacedContent(repo *gitcmd.Repo, commit, path, identity string) ([]engine.Transition, error) {
	blob, exists, err := repo.BlobID(commit, path)
	if err != nil {
		return nil, err
	}
	var content []byte
	if exists {
		if content, err = repo.ReadBlob(blob); err != nil {
			return nil, err
		}
	}
	if _, err := engine.SplitLines(content); err != nil {
		return nil, nil
	}
	return []engine.Transition{{
		Content:     content,
		Attribution: model.Attribution{Author: model.AuthorHuman, Identity: identity},
	}}, nil
}

// originTransitions returns the evidence for path in the order it was
// recorded. For an amended commit without a note, its content goes before
// the checkpoints recorded on top of it.
func originTransitions(
	repo *gitcmd.Repo,
	origin commitOrigin,
	records []model.Checkpoint,
	sourcePath, path, identity string,
) ([]engine.Transition, error) {
	var before, after []model.Checkpoint
	for _, record := range records {
		if origin.unnoted != "" && record.BaseCommit == origin.unnoted {
			after = append(after, record)
		} else {
			before = append(before, record)
		}
	}
	transitions, err := transitionsFor(repo, before, sourcePath, path, identity)
	if err != nil {
		return nil, err
	}
	later, err := transitionsFor(repo, after, sourcePath, path, identity)
	if err != nil || len(later) == 0 {
		return transitions, err
	}
	replaced, err := replacedContent(repo, origin.unnoted, path, identity)
	return slices.Concat(transitions, replaced, later), err
}

// addReplacedSessions adds the metrics of the amended commit's sessions.
// Accepted already counts every agent line of the new commit.
func addReplacedSessions(repo *gitcmd.Repo, replaced string, sessions sessionMetrics) error {
	data, found, err := repo.ReadNote(replaced)
	if err != nil || !found {
		return err
	}
	note, err := notes.Decode(data)
	if err != nil {
		return err
	}
	for key, earlier := range note.Sessions {
		earlier.Accepted = 0
		merged := map[string]model.NoteSession{}
		if current := sessions[key]; current != nil {
			// One session may switch models; the note keeps the latest.
			earlier.Model = current.Model
			merged[key] = *current
		}
		if err := addRewriteSession(merged, key, earlier); err != nil {
			return fmt.Errorf("aggregate amended session %s: %w", key, err)
		}
		session := merged[key]
		sessions[key] = &session
	}
	return nil
}
