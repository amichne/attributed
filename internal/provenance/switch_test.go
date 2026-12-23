package provenance

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/preset"
	"github.com/amichne/attributed/internal/store"
)

// switchTo runs git checkout and then the post-checkout hook.
func (flow *evidenceRepo) switchTo(args ...string) {
	flow.t.Helper()
	old := flow.head()
	git(flow.t, flow.root, append([]string{"checkout", "-q"}, args...)...)
	if _, err := HandleBranchCheckout(flow.repo, old, flow.head()); err != nil {
		flow.t.Fatal(err)
	}
}

// restore runs git checkout -- path and then the post-checkout hook.
func (flow *evidenceRepo) restore(path string) {
	flow.t.Helper()
	git(flow.t, flow.root, "checkout", "-q", "--", path)
	if _, err := HandlePostCheckout(flow.repo, flow.head(), flow.head()); err != nil {
		flow.t.Fatal(err)
	}
}

// partialCommit leaves an agent's line and then a person's line in
// evidenceFile, on top of a commit of another file.
func partialCommit(t *testing.T) *evidenceRepo {
	t.Helper()
	flow := newEvidenceRepo(t)
	flow.agentEdits(evidenceFile, "base\nagent\n")
	flow.write("other.txt", "person\n")
	git(t, flow.root, "add", "other.txt")
	flow.commitStaged("partial")
	flow.write(evidenceFile, "base\nagent\nperson\n")
	return flow
}

func (flow *evidenceRepo) stash() { flow.t.Helper(); flow.stashPaths(".") }

func (flow *evidenceRepo) stashPaths(paths ...string) {
	flow.t.Helper()
	git(flow.t, flow.root, append([]string{"stash", "push", "-q", "--include-untracked", "--"}, paths...)...)
	entry := strings.TrimSpace(git(flow.t, flow.root, "rev-parse", "refs/stash"))
	flow.stashMoved(strings.Repeat("0", len(entry)), entry)
}

func (flow *evidenceRepo) popStash() {
	flow.t.Helper()
	entry := strings.TrimSpace(git(flow.t, flow.root, "rev-parse", "refs/stash"))
	git(flow.t, flow.root, "stash", "pop", "-q")
	flow.stashMoved(entry, strings.Repeat("0", len(entry)))
}

func (flow *evidenceRepo) stashMoved(from, to string) {
	flow.t.Helper()
	update := fmt.Sprintf("%s %s refs/stash\n", from, to)
	if _, err := HandleReferenceTransaction(flow.repo, strings.NewReader(update), "committed"); err != nil {
		flow.t.Fatal(err)
	}
}

func wantNoParkedCheckpoints(t *testing.T, warnings []string) {
	t.Helper()
	for _, warning := range warnings {
		if strings.Contains(warning, "parked") {
			t.Fatalf("warnings = %q, want no parked checkpoints", warnings)
		}
	}
}

// TestEditsFollowTheWorktreeToABranchAtTheSameCommit covers an agent that
// edits first and creates the branch when it is ready to commit.
func TestEditsFollowTheWorktreeToABranchAtTheSameCommit(t *testing.T) {
	t.Parallel()
	t.Run("new branch before the commit", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\nagent\n")
		flow.switchTo("-b", "topic")
		wantNoParkedCheckpoints(t, flow.commit("work"))
		flow.wantLines(evidenceFile, human, agent)
	})
	t.Run("edits on both sides of the switch", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\nagent\n")
		flow.write(evidenceFile, "base\nagent\nperson\n")
		flow.switchTo("-b", "topic")
		flow.agentEdits(evidenceFile, "base\nagent\nperson\nagent again\n")
		flow.commit("work")
		flow.wantLines(evidenceFile, human, agent, human, agent)
	})
	t.Run("through a detached HEAD", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\nagent\n")
		flow.switchTo("--detach")
		flow.switchTo("-b", "topic")
		flow.commit("work")
		flow.wantLines(evidenceFile, human, agent)
	})
	t.Run("to an existing branch and back", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		git(t, flow.root, "branch", "topic")
		flow.agentEdits(evidenceFile, "base\nagent\n")
		flow.switchTo("topic")
		flow.agentEdits("new.txt", "agent\n")
		flow.switchTo("main")
		wantNoParkedCheckpoints(t, flow.commit("work"))
		flow.wantLines(evidenceFile, human, agent)
		flow.wantLines("new.txt", agent)
	})
	t.Run("rest of a partial commit", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\nagent\n")
		flow.write("other.txt", "person\n")
		git(t, flow.root, "add", "other.txt")
		flow.commitStaged("partial")
		flow.agentEdits(evidenceFile, "base\nagent\nagent again\n")
		flow.switchTo("-b", "topic")
		flow.commit("rest")
		flow.wantLines(evidenceFile, human, agent, agent)
	})
	t.Run("a person continues after a partial commit", func(t *testing.T) {
		t.Parallel()
		flow := partialCommit(t)
		flow.switchTo("-b", "topic")
		flow.commit("rest")
		flow.wantLines(evidenceFile, human, agent, human)
	})
	t.Run("a file checkout after a partial commit", func(t *testing.T) {
		t.Parallel()
		flow := partialCommit(t)
		flow.write("other.txt", "dropped\n")
		flow.restore("other.txt")
		flow.commit("rest")
		flow.wantLines(evidenceFile, human, agent, human)
	})
	t.Run("a restored file after a partial commit", func(t *testing.T) {
		t.Parallel()
		flow := partialCommit(t)
		flow.restore(evidenceFile)
		flow.write(evidenceFile, "base\nagent\n")
		flow.commit("typed by a person")
		flow.wantLines(evidenceFile, human, human)
	})
	t.Run("a denied command before the switch", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("denied")
		flow.write("other.txt", "person\n")
		flow.commit("person", "--amend")
		flow.switchTo("-b", "topic")
		flow.agentEdits(evidenceFile, "base\nagent\n")
		flow.commit("work")
		flow.wantLines(evidenceFile, human, agent)
	})
	t.Run("shell command that writes and then switches", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.switchTo("-b", "topic")
		flow.closeShell("b1")
		wantNoParkedCheckpoints(t, flow.commit("work"))
		flow.wantLines(evidenceFile, human, agent)
	})
	t.Run("shell command that ended before the switch", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.closeShell("b1")
		flow.switchTo("-b", "topic")
		wantNoParkedCheckpoints(t, flow.commit("work"))
		flow.wantLines(evidenceFile, human, agent)
	})
	t.Run("switch and commit in one command", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\nagent\n")
		flow.write(evidenceFile, "base\nagent\nperson\n")
		flow.openShell("b1")
		flow.switchTo("-b", "topic")
		flow.write(evidenceFile, "base\nagent\nperson\nshell\n")
		flow.commit("work")
		flow.closeShell("b1")
		flow.wantLines(evidenceFile, human, agent, human, agent)
	})
}

// TestStashedEditsStayWithTheirBranchUntilTheyArePopped keeps evidence with
// the content it describes: a switch leaves stashed files behind, and a pop
// brings them to the branch that is checked out.
func TestStashedEditsStayWithTheirBranchUntilTheyArePopped(t *testing.T) {
	t.Parallel()
	stashed := func(t *testing.T) *evidenceRepo {
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\nagent\n")
		flow.agentEdits("new.txt", "agent\n")
		flow.stash()
		return flow
	}
	t.Run("popped on the branch they came from", func(t *testing.T) {
		t.Parallel()
		flow := stashed(t)
		flow.agentEdits("other.txt", "agent\n")
		flow.switchTo("-b", "topic")
		flow.commit("other work")
		flow.wantLines("other.txt", agent)
		flow.switchTo("main")
		flow.popStash()
		flow.commit("work")
		flow.wantLines(evidenceFile, human, agent)
		flow.wantLines("new.txt", agent)
	})
	t.Run("popped on a new branch", func(t *testing.T) {
		t.Parallel()
		flow := stashed(t)
		flow.switchTo("-b", "topic")
		flow.popStash()
		wantNoParkedCheckpoints(t, flow.commit("work"))
		flow.wantLines(evidenceFile, human, agent)
		flow.wantLines("new.txt", agent)
	})
	t.Run("the rest of a partial commit", func(t *testing.T) {
		t.Parallel()
		flow := partialCommit(t)
		flow.stash()
		flow.switchTo("-b", "topic")
		flow.popStash()
		flow.commit("rest")
		flow.wantLines(evidenceFile, human, agent, human)
	})
	t.Run("one of two files that one command wrote", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.write("new.txt", "agent\n")
		flow.closeShell("b1")
		flow.write("new.txt", "agent\nperson\n")
		flow.agentEdits("new.txt", "agent\nperson\nagent again\n")
		flow.stashPaths("new.txt")
		flow.switchTo("-b", "topic")
		flow.commit("carried")
		flow.wantLines(evidenceFile, human, agent)
		flow.switchTo("main")
		flow.popStash()
		wantNoParkedCheckpoints(t, flow.commit("stashed"))
		flow.wantLines("new.txt", agent, human, agent)
	})
	t.Run("a command that stashes one file and switches", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\nagent\n")
		flow.agentEdits("new.txt", "agent\n")
		flow.openShell("")
		flow.stashPaths("new.txt")
		flow.switchTo("-b", "topic")
		flow.write(evidenceFile, "base\nagent\nshell\n")
		flow.closeShell("")
		flow.commit("carried")
		flow.wantLines(evidenceFile, human, agent, agent)
		flow.switchTo("main")
		flow.popStash()
		flow.commit("stashed")
		flow.wantLines("new.txt", agent)
	})
	t.Run("a file that was put back, not stashed", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.write("other.txt", "base\n")
		flow.commit("other")
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.write("other.txt", "base\nagent\n")
		flow.closeShell("b1")
		flow.restore("other.txt")
		flow.switchTo("-b", "topic")
		wantNoParkedCheckpoints(t, flow.commit("work"))
		flow.wantLines(evidenceFile, human, agent)
	})
	t.Run("git checkout without arguments", func(t *testing.T) {
		t.Parallel()
		flow := stashed(t)
		flow.switchTo("-b", "topic")
		flow.now = time.Now().Add(time.Minute)
		flow.agentEdits(evidenceFile, "base\nother\n")
		flow.switchTo()
		flow.commit("other work")
		flow.wantLines(evidenceFile, human, agent)
		flow.switchTo("main")
		flow.popStash()
		flow.commit("work")
		flow.wantLines(evidenceFile, human, agent)
	})
	t.Run("a person writes the same text on the other branch", func(t *testing.T) {
		t.Parallel()
		flow := stashed(t)
		flow.switchTo("-b", "topic")
		flow.write(evidenceFile, "base\nagent\n")
		flow.commit("work")
		flow.wantLines(evidenceFile, human, human)
	})
}

// TestASwitchToAnotherCommitParksCheckpoints keeps the evidence of another
// base where it was recorded.
func TestASwitchToAnotherCommitParksCheckpoints(t *testing.T) {
	t.Parallel()
	flow := newEvidenceRepo(t)
	git(t, flow.root, "branch", "old")
	flow.write("other.txt", "person\n")
	flow.commit("second")
	flow.agentEdits(evidenceFile, "base\nagent\n")
	flow.switchTo("old")
	flow.switchTo("main")
	wantNoParkedCheckpoints(t, flow.commit("work"))
	flow.wantLines(evidenceFile, human, agent)
}

// TestAMovedCheckpointIsNotAlreadyConsumed returns a checkpoint to a branch
// that consumed a later one of the same lane.
func TestAMovedCheckpointIsNotAlreadyConsumed(t *testing.T) {
	t.Parallel()
	flow := newEvidenceRepo(t)
	flow.agentEdits(evidenceFile, "base\nagent\n")
	head := flow.head()
	dataStore := store.New(flow.repo.GitDir)
	state, _, err := dataStore.ReadStateForUpdate()
	if err != nil {
		t.Fatal(err)
	}
	state.Lanes = map[string]map[string]uint64{"refs/heads/topic": {model.CheckpointLaneID(1): 9}}
	if err := dataStore.WriteState(state); err != nil {
		t.Fatal(err)
	}
	flow.switchTo("-b", "topic")
	if flow.head() != head {
		t.Fatal("the switch moved HEAD")
	}
	flow.capture(preset.Event{Type: human, Paths: []string{evidenceFile}})
	flow.commit("work")
	flow.wantLines(evidenceFile, human, agent)
}
