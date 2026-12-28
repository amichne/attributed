package provenance

import (
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/preset"
)

// A tree records a submodule as the ID of a commit in another repository. It
// has no lines, so no note names it, and it must not keep the text files next
// to it from their attribution.
func TestAnnotateLeavesOutSubmodules(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		before func(t *testing.T, root, base string)
		change func(t *testing.T, root, base string)
	}{
		{name: "added", change: stageSubmodule("sub")},
		{name: "updated", before: stageSubmodule("sub"), change: func(t *testing.T, root, _ string) {
			stageSubmodule("sub")(t, root, strings.TrimSpace(git(t, root, "rev-parse", "HEAD")))
		}},
		{name: "removed", before: stageSubmodule("sub"), change: unstage("sub")},
		{name: "replaces a file", before: func(t *testing.T, root, _ string) {
			write(t, root, "sub", "text\n")
			git(t, root, "add", "sub")
		}, change: stageSubmodule("sub")},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			root, repo := submoduleRepo(t, test.before)
			captureLine(t, repo, root)
			git(t, root, "add", "file.txt")
			test.change(t, root, strings.TrimSpace(git(t, root, "rev-parse", "HEAD~1")))
			git(t, root, "commit", "-q", "-m", "with submodule")

			annotateAgentLine(t, repo)
		})
	}
}

// The parent commit holds the submodule at a path where the commit holds a
// text file, so that file starts without earlier content.
func TestAnnotateAttributesAFileThatReplacesASubmodule(t *testing.T) {
	t.Parallel()
	root, repo := submoduleRepo(t, stageSubmodule("sub"))
	unstage("sub")(t, root, "")
	write(t, root, "sub", "ai\n")
	captureAI(t, repo, "s", "sub")
	git(t, root, "add", "sub")
	git(t, root, "commit", "-q", "-m", "submodule to file")

	if _, err := Annotate(repo); err != nil {
		t.Fatalf("Annotate() = %v", err)
	}
	ranges := headNoteFiles(t, repo)["sub"].Ranges
	if len(ranges) != 1 || ranges[0].Attribution.Author != model.AuthorAI {
		t.Fatalf("sub ranges = %+v, want one agent line", ranges)
	}
}

// The merged branch holds a submodule at a path where the merge commit holds a
// text file, so the branch has no lines for that file.
func TestAnnotateMergesABranchWithASubmodule(t *testing.T) {
	t.Parallel()
	root, repo := submoduleRepo(t, nil)
	git(t, root, "switch", "-q", "-c", "feature")
	stageSubmodule("sub")(t, root, strings.TrimSpace(git(t, root, "rev-parse", "HEAD")))
	git(t, root, "commit", "-q", "-m", "submodule")
	unstage("sub")(t, root, "")
	git(t, root, "switch", "-q", "main")
	write(t, root, "main.txt", "main\n")
	commit(t, root, "main")
	git(t, root, "merge", "-q", "--no-commit", "-s", "ours", "feature")
	write(t, root, "sub", "text\n")
	git(t, root, "add", "sub")
	git(t, root, "commit", "-q", "-m", "merge")

	if _, err := Annotate(repo); err != nil {
		t.Fatalf("Annotate() = %v", err)
	}
	if _, noted := headNoteFiles(t, repo)["sub"]; !noted {
		t.Fatal("merge note leaves out the text file")
	}
}

// A shell checkpoint records every dirty path, so an agent command that
// follows git rm names the submodule as a deleted file.
func TestAnnotateAcceptsAShellCheckpointOfARemovedSubmodule(t *testing.T) {
	t.Parallel()
	root, repo := submoduleRepo(t, stageSubmodule("sub"))
	unstage("sub")(t, root, "")
	if _, err := Capture(repo, preset.Event{
		Kind: model.CheckpointKindShellPre, Type: model.AuthorHuman, EventID: "event",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	captureLine(t, repo, root)
	git(t, root, "add", "file.txt")
	git(t, root, "commit", "-q", "-m", "remove submodule")

	annotateAgentLine(t, repo)
}

func TestBackfillNotesLeavesOutSubmodules(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ name, path string }{
		{name: "added", path: "sub"},
		{name: "replaces a file", path: "old.txt"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			author := testRepo(t)
			write(t, author, "file.txt", "base\n")
			write(t, author, "old.txt", "old\n")
			base := commit(t, author, "base")
			git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-m", "base note", base)
			remote := filepath.Join(t.TempDir(), "remote.git")
			git(t, author, "init", "-q", "--bare", "-b", "main", remote)
			git(t, author, "remote", "add", "origin", remote)
			_, file := squashMergedFeature(t, author)
			stageSubmodule(test.path)(t, author, base)
			git(t, author, "commit", "-q", "--amend", "--no-edit")
			squash := strings.TrimSpace(git(t, author, "rev-parse", "HEAD"))
			repo, err := gitcmd.Discover(author)
			if err != nil {
				t.Fatal(err)
			}

			result, err := BackfillNotes(repo, squash)
			if err != nil || !reflect.DeepEqual(result.Commits, []string{squash}) {
				t.Fatalf("BackfillNotes() = %+v, %v; want a note on the squash commit", result, err)
			}
			if got := headNoteFiles(t, repo); !reflect.DeepEqual(got, map[string]model.NoteFile{"file.txt": file}) {
				t.Fatalf("squash commit note files = %+v, want only the text file", got)
			}
		})
	}
}

// submoduleRepo returns a repository with two commits. before stages more
// content for the second one.
func submoduleRepo(t *testing.T, before func(t *testing.T, root, base string)) (string, *gitcmd.Repo) {
	t.Helper()
	root := testRepo(t)
	write(t, root, "file.txt", "base\n")
	base := commit(t, root, "base")
	write(t, root, "file.txt", "base\nsecond\n")
	git(t, root, "add", "file.txt")
	if before != nil {
		before(t, root, base)
	}
	git(t, root, "commit", "-q", "-m", "second")
	repo, err := gitcmd.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, repo
}

func stageSubmodule(path string) func(t *testing.T, root, commit string) {
	return func(t *testing.T, root, commit string) {
		t.Helper()
		git(t, root, "update-index", "--add", "--cacheinfo", "160000,"+commit+","+path)
	}
}

func unstage(path string) func(t *testing.T, root, commit string) {
	return func(t *testing.T, root, _ string) {
		t.Helper()
		git(t, root, "update-index", "--force-remove", path)
	}
}

func captureLine(t *testing.T, repo *gitcmd.Repo, root string) {
	t.Helper()
	write(t, root, "file.txt", "base\nsecond\nai\n")
	captureAI(t, repo, "s", "file.txt")
}

func annotateAgentLine(t *testing.T, repo *gitcmd.Repo) {
	t.Helper()
	if _, err := Annotate(repo); err != nil {
		t.Fatalf("Annotate() = %v", err)
	}
	assertAgentLine(t, repo)
}

// assertAgentLine checks that the note on HEAD holds only file.txt and gives
// its last line to the agent.
func assertAgentLine(t *testing.T, repo *gitcmd.Repo) {
	t.Helper()
	files := headNoteFiles(t, repo)
	if paths := slices.Collect(maps.Keys(files)); !slices.Equal(paths, []string{"file.txt"}) {
		t.Fatalf("note paths = %v, want only file.txt", paths)
	}
	ranges := files["file.txt"].Ranges
	if last := ranges[len(ranges)-1]; last.Start != 3 || last.End != 3 || last.Attribution.Author != model.AuthorAI {
		t.Fatalf("file.txt ranges = %+v, want the agent on line 3", ranges)
	}
}

func headNoteFiles(t *testing.T, repo *gitcmd.Repo) map[string]model.NoteFile {
	t.Helper()
	_, note, err := headNote(repo)
	if err != nil {
		t.Fatal(err)
	}
	return note.Files
}

// An amend replaces a noted text file with a submodule. The rewritten commit
// keeps the note of its other files.
func TestPostRewriteLeavesOutAFileThatASubmoduleReplaced(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		before func(t *testing.T, root, base string)
	}{
		{name: "file from the amended commit"},
		{name: "file from an earlier commit", before: func(t *testing.T, root, _ string) {
			write(t, root, "sub", "old\n")
			git(t, root, "add", "sub")
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			root, repo := submoduleRepo(t, test.before)
			captureLine(t, repo, root)
			write(t, root, "sub", "text\n")
			old := commit(t, root, "text file")
			if _, err := Annotate(repo); err != nil {
				t.Fatal(err)
			}
			stageSubmodule("sub")(t, root, old)
			git(t, root, "commit", "-q", "--amend", "--no-edit")
			amended := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))

			if _, err := HandlePostRewrite(repo, strings.NewReader(old+" "+amended+"\n")); err != nil {
				t.Fatalf("HandlePostRewrite() = %v", err)
			}
			assertAgentLine(t, repo)
		})
	}
}
