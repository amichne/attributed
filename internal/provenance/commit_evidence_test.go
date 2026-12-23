package provenance

import (
	"crypto/sha256"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
	"github.com/amichne/attributed/internal/preset"
	"github.com/amichne/attributed/internal/store"
)

// evidenceRepo drives one repository the way the installed hooks do, so a
// test reads as the commands a person and an agent ran.
type evidenceRepo struct {
	t    *testing.T
	root string
	repo *gitcmd.Repo
	now  time.Time
}

const evidenceFile = "file.txt"

func newEvidenceRepo(t *testing.T) *evidenceRepo {
	t.Helper()
	root := testRepo(t)
	repo, err := gitcmd.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	flow := &evidenceRepo{t: t, root: root, repo: repo, now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	flow.write(evidenceFile, "base\n")
	flow.commit("base")
	return flow
}

func (flow *evidenceRepo) write(path, content string) { write(flow.t, flow.root, path, content) }

func (flow *evidenceRepo) capture(event preset.Event) CaptureResult {
	flow.t.Helper()
	flow.now = flow.now.Add(time.Second)
	result, err := Capture(flow.repo, event, flow.now)
	if err != nil {
		flow.t.Fatal(err)
	}
	return result
}

// agentEdits records an edit tool call that writes content to path.
func (flow *evidenceRepo) agentEdits(path, content string) {
	flow.t.Helper()
	flow.capture(preset.Event{Type: model.AuthorHuman, Paths: []string{path}})
	flow.write(path, content)
	flow.capture(presetAI("s1", path))
}

func (flow *evidenceRepo) openShell(id string) {
	flow.t.Helper()
	flow.capture(preset.Event{Type: model.AuthorHuman, Kind: model.CheckpointKindShellPre, EventID: id})
}

func (flow *evidenceRepo) closeShell(id string) CaptureResult {
	flow.t.Helper()
	return flow.capture(preset.Event{
		Type: model.AuthorAI, Agent: "droid", Model: "model", Session: "s1",
		Kind: model.CheckpointKindShellPost, EventID: id,
	})
}

func (flow *evidenceRepo) head() string {
	flow.t.Helper()
	head, err := flow.repo.Head()
	if err != nil {
		flow.t.Fatal(err)
	}
	return head
}

// commit runs git commit -a with extra arguments and then the hooks Git
// runs for it: reference-transaction, post-commit, and for an amend
// post-rewrite. It returns the warnings of the hooks.
func (flow *evidenceRepo) commit(message string, args ...string) []string {
	flow.t.Helper()
	git(flow.t, flow.root, "add", "-A")
	return flow.commitStaged(message, args...)
}

func (flow *evidenceRepo) commitStaged(message string, args ...string) []string {
	flow.t.Helper()
	old := flow.head()
	git(flow.t, flow.root, append([]string{"commit", "-m", message}, args...)...)
	head := flow.head()
	before := old
	if before == "" {
		before = strings.Repeat("0", len(head))
	}
	branch := strings.TrimSpace(git(flow.t, flow.root, "symbolic-ref", "HEAD"))
	var warnings []string
	add := func(name string, more []string, err error) {
		flow.t.Helper()
		if err != nil {
			flow.t.Fatalf("%s: %v", name, err)
		}
		warnings = append(warnings, more...)
	}
	moved, err := HandleReferenceTransaction(flow.repo,
		strings.NewReader(fmt.Sprintf("%s %s %s\n", before, head, branch)), "committed")
	add("reference-transaction", moved.Warnings, err)
	merged, err := HandlePostMerge(flow.repo)
	add("post-commit rewrite", merged.Warnings, err)
	annotated, err := Annotate(flow.repo)
	add("post-commit annotate", annotated.Warnings, err)
	for _, arg := range args {
		if arg == "--amend" {
			rewritten, err := HandlePostRewrite(flow.repo, strings.NewReader(old+" "+head+"\n"))
			add("post-rewrite", rewritten.Warnings, err)
		}
	}
	return warnings
}

func (flow *evidenceRepo) note(commit string) model.Note {
	flow.t.Helper()
	data, found, err := flow.repo.ReadNote(commit)
	if err != nil || !found {
		flow.t.Fatalf("note of %s = %t, %v", commit, found, err)
	}
	note, err := notes.Decode(data)
	if err != nil {
		flow.t.Fatal(err)
	}
	return note
}

// wantLines compares the author of every line of path in the note of HEAD.
func (flow *evidenceRepo) wantLines(path string, want ...model.Author) {
	flow.t.Helper()
	flow.wantLinesAt(flow.head(), path, want...)
}

func (flow *evidenceRepo) wantLinesAt(commit, path string, want ...model.Author) {
	flow.t.Helper()
	var got []model.Author
	for _, value := range flow.note(commit).Files[path].Ranges {
		for line := value.Start; line <= value.End; line++ {
			got = append(got, value.Author)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		flow.t.Fatalf("%s at %.8s = %v, want %v", path, commit, got, want)
	}
}

// wantCounts compares the counts of the only session in the note of HEAD.
func (flow *evidenceRepo) wantCounts(added, deleted, accepted int) {
	flow.t.Helper()
	sessions := flow.note(flow.head()).Sessions
	if len(sessions) != 1 {
		flow.t.Fatalf("sessions = %+v, want one", sessions)
	}
	for _, session := range sessions {
		if session.Added != added || session.Deleted != deleted || session.Accepted != accepted {
			flow.t.Fatalf("added %d, deleted %d, accepted %d; want %d, %d, %d",
				session.Added, session.Deleted, session.Accepted, added, deleted, accepted)
		}
	}
}

func (flow *evidenceRepo) wantNoWindowCommits() {
	flow.t.Helper()
	state, err := store.New(flow.repo.GitDir).ReadState()
	if err != nil {
		flow.t.Fatal(err)
	}
	if len(state.WindowCommits) != 0 {
		flow.t.Fatalf("window commits remain: %+v", state.WindowCommits)
	}
}

const (
	human = model.AuthorHuman
	agent = model.AuthorAI
)

func TestAmendAppliesEditsRecordedSinceTheAmendedCommit(t *testing.T) {
	t.Parallel()
	t.Run("agent edit joins an annotated commit", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\none\n")
		flow.commit("work")
		flow.agentEdits(evidenceFile, "base\none\ntwo\n")
		if warnings := flow.commit("work", "--amend"); len(warnings) != 0 {
			t.Fatalf("amend warnings = %q", warnings)
		}
		flow.wantLines(evidenceFile, human, agent, agent)
		session := flow.note(flow.head()).Sessions["droid::s1"]
		if session.Added != 2 || session.Accepted != 2 {
			t.Fatalf("session = %+v, want 2 added and 2 accepted", session)
		}
	})
	t.Run("the root commit", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\none\n")
		flow.commit("base", "--amend")
		flow.wantLines(evidenceFile, human, agent)
	})
	t.Run("a person's line stays human", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\none\n")
		flow.commit("work")
		flow.write(evidenceFile, "base\none\nperson\n")
		flow.commit("work", "--amend")
		flow.wantLines(evidenceFile, human, agent, human)
	})
	t.Run("an agent edit left uncommitted joins later", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.write("other.txt", "other\n")
		flow.agentEdits(evidenceFile, "base\none\n")
		git(t, flow.root, "add", "other.txt")
		flow.commitStaged("other")
		flow.commit("both", "--amend")
		flow.wantLines(evidenceFile, human, agent)
		flow.wantLines("other.txt", human)
	})
	t.Run("a commit without a note", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.write(evidenceFile, "base\nforge\n")
		commit(t, flow.root, "made while no hook ran")
		flow.agentEdits(evidenceFile, "base\nforge\none\n")
		flow.commit("work", "--amend")
		flow.wantLines(evidenceFile, human, human, agent)
	})
	t.Run("a change taken out of the commit stays pending", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\none\n")
		flow.write("other.txt", "other\n")
		flow.commit("both")
		git(t, flow.root, "reset", "-q", "HEAD~", "--", evidenceFile)
		flow.commitStaged("only other", "--amend")
		if _, found := flow.note(flow.head()).Files[evidenceFile]; found {
			t.Fatal("the amended commit still notes the file it no longer changes")
		}
		flow.commit("the rest")
		flow.wantLines(evidenceFile, human, agent)
	})
}

func TestShellWindowOwnsTheCommitsItMakes(t *testing.T) {
	t.Parallel()
	t.Run("an amend in the same command keeps the counts", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "one\n")
		flow.commit("work")
		flow.commit("reworded", "--amend")
		flow.closeShell("b1")
		flow.wantLines(evidenceFile, agent)
		flow.wantCounts(1, 1, 1)
	})
	t.Run("deleted lines count without a line to claim", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.write("emptied.txt", "one\n")
		flow.write("removed.txt", "one\ntwo\n")
		flow.commit("more files")
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.write("emptied.txt", "")
		git(t, flow.root, "rm", "-q", "removed.txt")
		flow.commit("work")
		flow.closeShell("b1")
		flow.wantCounts(1, 3, 1)
	})
	t.Run("lines left out of a commit are not deleted", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.agentEdits(evidenceFile, "base\none\n")
		git(t, flow.root, "add", evidenceFile)
		flow.agentEdits(evidenceFile, "base\none\ntwo\n")
		flow.openShell("b1")
		flow.commitStaged("part")
		flow.closeShell("b1")
		flow.wantCounts(2, 0, 1)
	})
	t.Run("commits on several branches", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.switchTo("-b", "topic")
		flow.write(evidenceFile, "base\none\n")
		flow.commit("on topic")
		topic := flow.head()
		flow.switchTo("main")
		flow.write("new.txt", "two\n")
		flow.commit("on main")
		main := flow.head()
		flow.switchTo("topic")
		flow.write(evidenceFile, "base\none\nthree\n")
		flow.commit("on topic again")
		flow.closeShell("b1")
		flow.wantLinesAt(topic, evidenceFile, human, agent)
		flow.wantLinesAt(main, "new.txt", agent)
		flow.wantLines(evidenceFile, human, agent, agent)
		flow.wantNoWindowCommits()
	})
	t.Run("a line is counted in one commit only", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\none\n")
		git(t, flow.root, "add", evidenceFile)
		flow.write(evidenceFile, "base\none\ntwo\n")
		flow.commitStaged("first")
		flow.closeShell("b1")
		first := flow.head()
		flow.commit("rest")
		flow.wantLines(evidenceFile, human, agent, agent)
		for _, commit := range []string{first, flow.head()} {
			for _, session := range flow.note(commit).Sessions {
				if session.Added != 1 {
					t.Fatalf("%.8s counts %d added lines, want 1", commit, session.Added)
				}
			}
			if len(flow.note(commit).Sessions) != 1 {
				t.Fatalf("%.8s sessions = %+v, want one", commit, flow.note(commit).Sessions)
			}
		}
	})
	t.Run("write and commit", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.write("new.txt", "agent\n")
		flow.commit("work")
		if result := flow.closeShell("b1"); len(result.Warnings) != 0 {
			t.Fatalf("warnings = %q", result.Warnings)
		}
		flow.wantLines(evidenceFile, human, agent)
		flow.wantLines("new.txt", agent)
		session := flow.note(flow.head()).Sessions["droid::s1"]
		if session.Added != 2 || session.Accepted != 2 {
			t.Fatalf("session = %+v, want 2 added and 2 accepted", session)
		}
		flow.wantNoWindowCommits()
	})
	t.Run("a person's uncommitted line stays human", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.write(evidenceFile, "base\nperson\n")
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nperson\nagent\n")
		flow.commit("work")
		flow.closeShell("b1")
		flow.wantLines(evidenceFile, human, human, agent)
	})
	t.Run("two commits and a write after them", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\none\n")
		flow.commit("one")
		first := flow.head()
		flow.write(evidenceFile, "base\none\ntwo\n")
		flow.commit("two")
		flow.write(evidenceFile, "base\none\ntwo\nthree\n")
		flow.closeShell("b1")
		flow.wantLinesAt(first, evidenceFile, human, agent)
		flow.wantLines(evidenceFile, human, agent, agent)
		flow.commit("three")
		flow.wantLines(evidenceFile, human, agent, agent, agent)
	})
	t.Run("a write left uncommitted by the commit", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.write("later.txt", "agent\n")
		git(t, flow.root, "add", evidenceFile)
		flow.commitStaged("one")
		flow.closeShell("b1")
		flow.commit("later")
		flow.wantLines("later.txt", agent)
	})
	t.Run("write and amend", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.write(evidenceFile, "base\nperson\n")
		flow.commit("work")
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nperson\nagent\n")
		flow.commit("work", "--amend")
		flow.closeShell("b1")
		flow.wantLines(evidenceFile, human, human, agent)
	})
	t.Run("write, commit, and amend", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.commit("work")
		flow.commit("reworded", "--amend")
		flow.closeShell("b1")
		flow.wantLines(evidenceFile, human, agent)
	})
	t.Run("commit, then leave the branch", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		git(t, flow.root, "branch", "other")
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.commit("work")
		work := flow.head()
		git(t, flow.root, "checkout", "-q", "other")
		if result := flow.closeShell("b1"); len(result.Warnings) != 0 {
			t.Fatalf("warnings = %q", result.Warnings)
		}
		flow.wantLinesAt(work, evidenceFile, human, agent)
	})
	t.Run("a commit on a branch the command creates", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.write(evidenceFile, "base\nperson\n")
		flow.openShell("b1")
		git(t, flow.root, "checkout", "-q", "-b", "topic")
		flow.write(evidenceFile, "base\nperson\nagent\n")
		flow.commit("work")
		flow.closeShell("b1")
		flow.wantLines(evidenceFile, human, human, agent)
	})
}

// TestShellWindowProvesNothingUntilItsCommandReturns covers the commits that
// must stay human: no shell_post vouches for their lines, or the lines came
// from somewhere else.
func TestShellWindowProvesNothingUntilItsCommandReturns(t *testing.T) {
	t.Parallel()
	t.Run("a denied command", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("denied")
		flow.write(evidenceFile, "base\nperson\n")
		flow.commit("work")
		flow.openShell("b2")
		flow.write(evidenceFile, "base\nperson\nagent\n")
		flow.commit("more")
		flow.closeShell("b2")
		flow.wantLines(evidenceFile, human, human, agent)
	})
	t.Run("a person's change right after the command", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.commit("work")
		flow.closeShell("b1")
		flow.write(evidenceFile, "base\nagent\nperson\n")
		flow.openShell("b2")
		flow.write("new.txt", "agent\n")
		flow.commit("more")
		flow.closeShell("b2")
		flow.wantLines(evidenceFile, human, agent, human)
		flow.wantLines("new.txt", agent)
	})
	t.Run("a cherry-picked commit without a note", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		git(t, flow.root, "checkout", "-q", "-b", "side")
		flow.write("side.txt", "person\n")
		side := commit(t, flow.root, "made while no hook ran")
		git(t, flow.root, "checkout", "-q", "main")
		flow.openShell("b1")
		git(t, flow.root, "cherry-pick", side)
		if _, err := HandlePostMerge(flow.repo); err != nil {
			t.Fatal(err)
		}
		if _, err := Annotate(flow.repo); err != nil {
			t.Fatal(err)
		}
		flow.closeShell("b1")
		flow.wantLines("side.txt", human)
	})
	t.Run("a commit that was already pushed", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\nagent\n")
		flow.commit("work")
		git(t, flow.root, "update-ref", "refs/remotes/origin/main", "HEAD")
		result := flow.closeShell("b1")
		if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "already pushed") {
			t.Fatalf("warnings = %q, want one that names the push", result.Warnings)
		}
		flow.wantLines(evidenceFile, human, human)
		flow.wantNoWindowCommits()
	})
	t.Run("many commits after a denied command", func(t *testing.T) {
		t.Parallel()
		flow := newEvidenceRepo(t)
		flow.openShell("denied")
		for index := range maxWindowCommits + 2 {
			flow.write(evidenceFile, fmt.Sprintf("base\n%d\n", index))
			flow.commit(fmt.Sprint(index))
		}
		flow.wantNoWindowCommits()
	})
}

// TestCommitsAfterAMergeKeepTheMergedAttribution merges a branch with an
// agent's line. Neither an amend of the merge nor the next commit may lose
// what the merge note already records.
func TestCommitsAfterAMergeKeepTheMergedAttribution(t *testing.T) {
	t.Parallel()
	merged := func(t *testing.T) *evidenceRepo {
		flow := newEvidenceRepo(t)
		git(t, flow.root, "checkout", "-q", "-b", "topic")
		flow.agentEdits(evidenceFile, "base\none\n")
		flow.commit("work")
		git(t, flow.root, "checkout", "-q", "main")
		if _, err := HandlePostCheckout(flow.repo, "", flow.head()); err != nil {
			t.Fatal(err)
		}
		git(t, flow.root, "merge", "-q", "--no-ff", "-m", "merge", "topic")
		if _, err := Annotate(flow.repo); err != nil {
			t.Fatal(err)
		}
		flow.wantLines(evidenceFile, human, agent)
		return flow
	}
	t.Run("reworded merge", func(t *testing.T) {
		t.Parallel()
		flow := merged(t)
		flow.commit("reworded", "--amend")
		flow.wantLines(evidenceFile, human, agent)
	})
	t.Run("shell command amends the merge", func(t *testing.T) {
		t.Parallel()
		flow := merged(t)
		flow.openShell("b1")
		flow.write(evidenceFile, "base\none\ntwo\n")
		flow.commit("merge", "--amend")
		flow.closeShell("b1")
		flow.wantLines(evidenceFile, human, agent, agent)
	})
	t.Run("person amends the merge", func(t *testing.T) {
		t.Parallel()
		flow := merged(t)
		flow.write(evidenceFile, "base\none\ntwo\n")
		flow.commit("merge", "--amend")
		flow.wantLines(evidenceFile, human, agent, human)
	})
	t.Run("agent edit joins the merge", func(t *testing.T) {
		t.Parallel()
		flow := merged(t)
		flow.agentEdits(evidenceFile, "base\none\ntwo\n")
		flow.commit("merge", "--amend")
		flow.wantLines(evidenceFile, human, agent, agent)
	})
	t.Run("next commit", func(t *testing.T) {
		t.Parallel()
		flow := merged(t)
		flow.write(evidenceFile, "base\none\nperson\n")
		flow.commit("next")
		flow.wantLines(evidenceFile, human, agent, human)
	})
}

// TestRandomCommandSequencesKeepEveryAuthor runs fixed random sequences of
// edits, shell commands, denied commands, partial commits, amends, switches at
// the same commit, and stashes, and compares every committed line with the
// author that wrote it.
func TestRandomCommandSequencesKeepEveryAuthor(t *testing.T) {
	t.Parallel()
	for seed := range 24 {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewSource(int64(seed)))
			flow := newEvidenceRepo(t)
			files := []string{evidenceFile, "b.txt"}
			author := map[string]model.Author{"base": human}
			var trace []string
			log := func(f string, a ...any) { trace = append(trace, fmt.Sprintf(f, a...)) }
			n := 0
			insert := func(path string, who model.Author) string {
				data, _ := os.ReadFile(filepath.Join(flow.root, path))
				var lines []string
				if len(data) > 0 {
					lines = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
				}
				n++
				line := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(seed, n))))[:24]
				author[line] = who
				at := r.Intn(len(lines) + 1)
				lines = append(lines[:at:at], append([]string{line}, lines[at:]...)...)
				return strings.Join(lines, "\n") + "\n"
			}
			dirty := func() bool { return strings.TrimSpace(git(t, flow.root, "status", "--porcelain")) != "" }
			doCommit := func(where string) {
				if !dirty() {
					return
				}
				args := []string{}
				if r.Intn(3) == 0 {
					args = append(args, "--amend")
				}
				partial := r.Intn(3) == 0
				log("%scommit %v partial=%v", where, args, partial)
				if partial {
					git(t, flow.root, "add", files[r.Intn(2)])
					if git(t, flow.root, "diff", "--cached", "--name-only") == "" {
						return
					}
					flow.commitStaged("m", args...)
				} else {
					flow.commit("m", args...)
				}
			}
			flow.write("b.txt", "base\n")
			flow.commit("b")
			ids := 0
			branches := []string{"main"}
			doSwitch := func(where string) {
				if r.Intn(2) == 0 {
					branches = append(branches, fmt.Sprint("topic", len(branches)))
					log("%snew branch", where)
					flow.switchTo("-b", branches[len(branches)-1])
					return
				}
				log("%sdetach and branch", where)
				branches = append(branches, fmt.Sprint("topic", len(branches)))
				flow.switchTo("--detach")
				git(t, flow.root, "branch", branches[len(branches)-1])
				flow.switchTo(branches[len(branches)-1])
			}
			for range 14 {
				path := files[r.Intn(2)]
				switch r.Intn(8) {
				case 0:
					log("agent edit %s", path)
					flow.agentEdits(path, insert(path, agent))
				case 1:
					log("person %s", path)
					flow.write(path, insert(path, human))
				case 2:
					ids++
					id := fmt.Sprint("b", ids)
					log("shell {")
					flow.openShell(id)
					for range 1 + r.Intn(4) {
						if r.Intn(6) == 0 {
							doSwitch("  ")
						} else if r.Intn(2) == 0 {
							p := files[r.Intn(2)]
							log("  write %s", p)
							flow.write(p, insert(p, agent))
						} else {
							doCommit("  ")
						}
					}
					log("}")
					flow.closeShell(id)
				case 3:
					ids++
					log("denied")
					flow.openShell(fmt.Sprint("denied", ids))
				case 4:
					doSwitch("")
				case 5:
					if !dirty() {
						continue
					}
					log("stash {")
					flow.stash()
					if r.Intn(3) > 0 {
						doSwitch("  ")
					}
					log("} pop")
					flow.popStash()
				default:
					doCommit("")
				}
			}
			flow.commit("last", "--allow-empty")
			for _, path := range files {
				blame, err := Blame(flow.repo, path)
				if err != nil {
					t.Fatal(err)
				}
				for _, line := range blame.Lines {
					text := strings.TrimSpace(line.Content)
					if line.Attribution.Author != author[text] {
						t.Errorf("%s: %s is %s, want %s\n%s", path, text[:min(8, len(text))], line.Attribution.Author, author[text], strings.Join(trace, "\n"))
						return
					}
				}
			}
		})
	}
}
