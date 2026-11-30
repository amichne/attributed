package forge

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
)

func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = root
	command.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// commitLines writes app.txt and commits it. When ai is true the commit
// gets a note that attributes every line after the first to an agent, the
// note a developer's hooks would have written.
func commitLines(t *testing.T, repo *gitcmd.Repo, root string, lines []string, ai bool) string {
	t.Helper()
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(root, "app.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "app.txt")
	git(t, root, "commit", "-qm", lines[len(lines)-1])
	commit := git(t, root, "rev-parse", "HEAD")
	if !ai {
		return commit
	}
	blob := git(t, root, "rev-parse", commit+":app.txt")
	ranges := []model.Range{{Start: 1, End: 1, Attribution: model.Attribution{Author: model.AuthorHuman, Identity: "dev"}}}
	if len(lines) > 1 {
		ranges = append(ranges, model.Range{Start: 2, End: len(lines), Attribution: model.Attribution{
			Author: model.AuthorAI, Agent: "claude", Model: "forge-model", Session: "s1",
		}})
	}
	data, err := notes.Encode(model.Note{
		Version: model.NoteVersion,
		Files:   map[string]model.NoteFile{"app.txt": {Blob: blob, Ranges: ranges}},
		Sessions: map[string]model.NoteSession{
			model.NoteSessionKey("claude", "s1"): {Agent: "claude", Model: "forge-model", Added: 1, Accepted: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.WriteNote(commit, data); err != nil {
		t.Fatal(err)
	}
	return commit
}

// mergedRepo builds main with one human commit and a two-commit feature
// branch whose notes mark its new lines as AI, then merges it on main the
// way a forge does for method, without writing any note.
func mergedRepo(t *testing.T, method string) (*gitcmd.Repo, string, string, string) {
	t.Helper()
	return buildMergedRepo(t, method, false)
}

// teammateLine is the line main gains while the pull request is open, in a
// commit whose note gives it to a teammate.
const teammateLine = "teammate line"

func buildMergedRepo(t *testing.T, method string, mainMoves bool) (*gitcmd.Repo, string, string, string) {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "config", "user.name", "Forge Test")
	git(t, root, "config", "user.email", "forge@example.invalid")
	repo, err := gitcmd.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	commitLines(t, repo, root, []string{"human base"}, false)
	git(t, root, "switch", "-q", "-c", "feature")
	commitLines(t, repo, root, []string{"human base", "ai one"}, true)
	source := commitLines(t, repo, root, []string{"human base", "ai one", "ai two"}, true)
	git(t, root, "switch", "-q", "main")
	if mainMoves {
		moved := commitLines(t, repo, root, []string{teammateLine, "human base"}, false)
		writeNote(t, repo, moved, []model.Range{
			{Start: 1, End: 1, Attribution: model.Attribution{Author: model.AuthorHuman, Identity: "teammate"}},
			{Start: 2, End: 2, Attribution: model.Attribution{Author: model.AuthorHuman, Identity: "dev"}},
		})
	}
	switch method {
	case ModeSquash:
		git(t, root, "merge", "-q", "--squash", "feature")
		git(t, root, "commit", "-qm", "feature (#1)")
	case ModeRebase:
		// GitHub commits a rebase merge as itself, so the replayed commits
		// differ from the source even when main has not moved.
		git(t, root, "config", "user.name", "Forge Rebase")
		git(t, root, "switch", "-q", "-c", "rebased", "feature")
		git(t, root, "rebase", "-q", "--force-rebase", "main")
		git(t, root, "switch", "-q", "main")
		git(t, root, "merge", "-q", "--ff-only", "rebased")
	case ModeMerge:
		git(t, root, "merge", "-q", "--no-ff", "-m", "Merge pull request #1", "feature")
	}
	return repo, root, source, git(t, root, "rev-parse", "HEAD")
}

func writeNote(t *testing.T, repo *gitcmd.Repo, commit string, ranges []model.Range) {
	t.Helper()
	blob, exists, err := repo.BlobID(commit, "app.txt")
	if err != nil || !exists {
		t.Fatalf("BlobID(%s) = %t, %v", commit, exists, err)
	}
	data, err := notes.Encode(model.Note{
		Version: model.NoteVersion,
		Files:   map[string]model.NoteFile{"app.txt": {Blob: blob, Ranges: ranges}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.WriteNote(commit, data); err != nil {
		t.Fatal(err)
	}
}

func readNote(t *testing.T, repo *gitcmd.Repo, commit string) model.Note {
	t.Helper()
	data, found, err := repo.ReadNote(commit)
	if err != nil || !found {
		t.Fatalf("ReadNote(%s) = %t, %v", commit, found, err)
	}
	note, err := notes.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return note
}

func assertAILines(t *testing.T, note model.Note) {
	t.Helper()
	ranges := note.Files["app.txt"].Ranges
	if len(ranges) != 2 || ranges[0].Author != model.AuthorHuman ||
		ranges[1].Start != 2 || ranges[1].End != 3 ||
		ranges[1].Author != model.AuthorAI || ranges[1].Agent != "claude" || ranges[1].Model != "forge-model" {
		t.Fatalf("ranges = %+v, want line 1 human and lines 2-3 from claude", ranges)
	}
}

func TestReconstructDetectsEachMergeMethod(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		method        string
		targetCommits int
	}{
		{ModeSquash, 1},
		{ModeRebase, 2},
		{ModeMerge, 1},
	} {
		test := test
		t.Run(test.method, func(t *testing.T) {
			t.Parallel()
			repo, _, source, target := mergedRepo(t, test.method)
			result, err := Reconstruct(repo, Options{Source: source, Target: target})
			if err != nil {
				t.Fatal(err)
			}
			if result.Mode != test.method || result.SourceCommits != 2 ||
				result.TargetCommits != test.targetCommits || result.Written != test.targetCommits {
				t.Fatalf("Reconstruct() = %+v", result)
			}
			assertAILines(t, readNote(t, repo, target))
			if _, err := os.Stat(filepath.Join(repo.GitDir, "attributed", "state.json")); !os.IsNotExist(err) {
				t.Fatalf("Reconstruct touched worktree state: %v", err)
			}
		})
	}
}

// While the pull request was open, main added a line next to the lines the
// pull request changed. The commits GitHub creates hold both, and the
// teammate's line keeps the attribution main's note gave it.
func TestReconstructKeepsLinesMainChangedAlongside(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		method        string
		targetCommits int
	}{
		{ModeSquash, 1},
		{ModeRebase, 2},
		{ModeMerge, 1},
	} {
		test := test
		t.Run(test.method, func(t *testing.T) {
			t.Parallel()
			repo, root, source, target := buildMergedRepo(t, test.method, true)
			result, err := Reconstruct(repo, Options{Source: source, Target: target})
			if err != nil {
				t.Fatal(err)
			}
			if result.Mode != test.method || result.Written != test.targetCommits {
				t.Fatalf("Reconstruct() = %+v", result)
			}
			want := []model.Range{
				{Start: 1, End: 1, Attribution: model.Attribution{Author: model.AuthorHuman, Identity: "teammate"}},
				{Start: 2, End: 2, Attribution: model.Attribution{Author: model.AuthorHuman, Identity: "dev"}},
				{Start: 3, End: 4, Attribution: model.Attribution{
					Author: model.AuthorAI, Agent: "claude", Model: "forge-model", Session: "s1",
				}},
			}
			if got := readNote(t, repo, target).Files["app.txt"].Ranges; !reflect.DeepEqual(got, want) {
				t.Fatalf("target ranges = %+v, want %+v", got, want)
			}
			if test.method != ModeRebase {
				return
			}
			// The first rebased commit's note is written in the same run, and
			// the second one builds on it.
			first := readNote(t, repo, git(t, root, "rev-parse", target+"~1")).Files["app.txt"].Ranges
			if !reflect.DeepEqual(first, []model.Range{want[0], want[1], {Start: 3, End: 3, Attribution: want[2].Attribution}}) {
				t.Fatalf("first rebased commit ranges = %+v", first)
			}
		})
	}
}

func TestReconstructRebaseWritesEachRebasedCommit(t *testing.T) {
	t.Parallel()
	repo, root, source, target := mergedRepo(t, ModeRebase)
	if _, err := Reconstruct(repo, Options{Source: source, Target: target}); err != nil {
		t.Fatal(err)
	}
	first := readNote(t, repo, git(t, root, "rev-parse", target+"~1"))
	ranges := first.Files["app.txt"].Ranges
	if len(ranges) != 2 || ranges[1].Start != 2 || ranges[1].End != 2 || ranges[1].Author != model.AuthorAI {
		t.Fatalf("first rebased commit ranges = %+v", ranges)
	}
}

func TestReconstructHonorsAnExplicitMode(t *testing.T) {
	t.Parallel()
	repo, _, source, target := mergedRepo(t, ModeRebase)
	result, err := Reconstruct(repo, Options{Source: source, Target: target, Mode: ModeSquash})
	if err != nil {
		t.Fatal(err)
	}
	if result.Mode != ModeSquash || result.Written != 1 {
		t.Fatalf("Reconstruct(squash) = %+v", result)
	}
}

func TestReconstructSkipsASourceAlreadyInHistory(t *testing.T) {
	t.Parallel()
	repo, root, _, _ := mergedRepo(t, ModeMerge)
	result, err := Reconstruct(repo, Options{Source: git(t, root, "rev-parse", "main~1"), Target: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Written != 0 || len(result.Warnings) != 1 ||
		!strings.Contains(result.Warnings[0], "already in the target's first-parent history") {
		t.Fatalf("Reconstruct(ancestor) = %+v", result)
	}
}

func TestReconstructNeverReplacesADifferentNote(t *testing.T) {
	t.Parallel()
	repo, root, source, target := mergedRepo(t, ModeSquash)
	blob := git(t, root, "rev-parse", target+":app.txt")
	existing, err := notes.Encode(model.Note{
		Version: model.NoteVersion,
		Files: map[string]model.NoteFile{"app.txt": {Blob: blob, Ranges: []model.Range{
			{Start: 1, End: 3, Attribution: model.Attribution{Author: model.AuthorUntracked}},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.WriteNote(target, existing); err != nil {
		t.Fatal(err)
	}
	result, err := Reconstruct(repo, Options{Source: source, Target: target})
	if err != nil {
		t.Fatal(err)
	}
	if result.Written != 0 || !strings.Contains(strings.Join(result.Warnings, "\n"), "skipped different attribution note") {
		t.Fatalf("Reconstruct() = %+v", result)
	}
	if note := readNote(t, repo, target); note.Files["app.txt"].Ranges[0].Author != model.AuthorUntracked {
		t.Fatalf("existing note replaced: %+v", note)
	}
}

func TestReconstructRejectsBadInput(t *testing.T) {
	t.Parallel()
	repo, root, source, target := mergedRepo(t, ModeSquash)
	root0 := git(t, root, "rev-list", "--max-parents=0", "HEAD")
	for _, test := range []struct {
		name    string
		options Options
		want    string
	}{
		{"mode", Options{Source: source, Target: target, Mode: "octopus"}, "unsupported merge mode"},
		{"source", Options{Source: "no-such-ref", Target: target}, "source"},
		{"target", Options{Source: source, Target: "no-such-ref"}, "target"},
		{"root target", Options{Source: source, Target: root0}, "root commit"},
	} {
		if _, err := Reconstruct(repo, test.options); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%s: Reconstruct() error = %v, want %q", test.name, err, test.want)
		}
	}
	if _, err := Reconstruct(nil, Options{}); err == nil {
		t.Fatal("Reconstruct(nil) succeeded")
	}
}
