package provenance

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
)

// Commits made before the first attribution note cannot be forge merges of
// noted work, so the backfill walk stops at them instead of trying up to
// maxBackfillCommits commits from before the team adopted Attributed.
func TestUnnotedFirstParentsStopsBeforeTheFirstNote(t *testing.T) {
	t.Parallel()
	root := testRepo(t)
	repo, err := gitcmd.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	month := time.Now().Add(-30 * 24 * time.Hour)
	write(t, root, "file.txt", "one\n")
	commitAtTime(t, root, "legacy one", month)
	write(t, root, "file.txt", "two\n")
	commitAtTime(t, root, "legacy two", month.Add(time.Hour))
	write(t, root, "file.txt", "three\n")
	recent := commit(t, root, "after adoption")

	if commits, err := unnotedFirstParents(repo, recent); err != nil || len(commits) != 0 {
		t.Fatalf("unnotedFirstParents() without notes = %v, %v; want none", commits, err)
	}

	// The first note lands on a side branch, as on a pull request.
	git(t, root, "switch", "-q", "-c", "feature")
	write(t, root, "feature.txt", "feature\n")
	feature := commit(t, root, "feature")
	git(t, root, "notes", "--ref="+attributionNotesRef, "add", "-m", "note", feature)
	git(t, root, "switch", "-q", "main")

	commits, err := unnotedFirstParents(repo, recent)
	if want := []string{recent}; err != nil || !reflect.DeepEqual(commits, want) {
		t.Fatalf("unnotedFirstParents() = %v, %v; want only the commit after adoption %v", commits, err, want)
	}
}

// In a treeless clone, the backfill after a pull resolves what the clone
// already holds and downloads nothing; commits whose trees are missing get
// no note and no error.
func TestBackfillNotesDownloadsNothingInATreelessClone(t *testing.T) {
	t.Parallel()
	author := testRepo(t)
	write(t, author, "file.txt", "base\n")
	base := commit(t, author, "base")
	git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-m", "base note", base)
	remote := filepath.Join(t.TempDir(), "remote.git")
	git(t, author, "init", "-q", "--bare", "-b", "main", remote)
	git(t, remote, "config", "uploadpack.allowFilter", "true")
	git(t, author, "remote", "add", "origin", remote)
	git(t, author, "push", "-q", "origin", "main", attributionNotesRef)

	clone := filepath.Join(t.TempDir(), "clone")
	git(t, author, "clone", "-q", "--filter=tree:0", "file://"+remote, clone)
	git(t, clone, "config", "user.name", "Clone User")
	git(t, clone, "config", "user.email", "clone@example.invalid")
	repo, err := gitcmd.Discover(clone)
	if err != nil {
		t.Fatal(err)
	}
	if major, minor, err := repo.Version(); err != nil || major < 2 || (major == 2 && minor < 44) {
		t.Skipf("Git %d.%d has no GIT_NO_LAZY_FETCH", major, minor)
	}

	// The forge squash-merges a noted pull request, and main moves on.
	squash, _ := squashMergedFeature(t, author)
	write(t, author, "other.txt", "other\n")
	tip := commit(t, author, "main moves")
	git(t, author, "push", "-q", "origin", "main")
	git(t, clone, "pull", "-q", "--ff-only")
	git(t, clone, "fetch", "-q", "--no-filter", "origin", "+"+attributionNotesRef+":"+attributionNotesRef)
	if _, found, err := repo.ReadNote(squash); err != nil || found {
		t.Fatalf("squash note before the backfill = %t, %v", found, err)
	}

	before := countObjects(t, clone)
	result, err := BackfillNotes(repo, tip)
	if err != nil || len(result.Commits) != 0 {
		t.Fatalf("BackfillNotes() = %+v, %v; want no notes and no error", result, err)
	}
	if after := countObjects(t, clone); after != before {
		t.Fatalf("objects after the backfill = %d, want %d", after, before)
	}
}

// A squash commit may also carry an image or another file that attribution
// does not cover. Such a file gets no entry in any note, so it must not keep
// the text files next to it from their note.
func TestBackfillNotesLeavesOutFilesAttributionCannotCover(t *testing.T) {
	t.Parallel()
	author := testRepo(t)
	write(t, author, "file.txt", "base\n")
	base := commit(t, author, "base")
	git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-m", "base note", base)
	remote := filepath.Join(t.TempDir(), "remote.git")
	git(t, author, "init", "-q", "--bare", "-b", "main", remote)
	git(t, author, "remote", "add", "origin", remote)
	_, file := squashMergedFeature(t, author)
	write(t, author, "logo.png", "\x89PNG\x00\x01")
	git(t, author, "add", "-A")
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
	if got := backfilledFiles(t, repo, squash); !reflect.DeepEqual(got, map[string]model.NoteFile{"file.txt": file}) {
		t.Fatalf("squash commit note files = %+v, want only the text file", got)
	}

	// A text file that nothing explains still keeps the commit without a note.
	write(t, author, "logo.png", "\x89PNG\x00\x02")
	write(t, author, "unknown.txt", "unknown\n")
	unknown := commit(t, author, "without attribution")
	if result, err := BackfillNotes(repo, unknown); err != nil || len(result.Commits) != 0 {
		t.Fatalf("BackfillNotes() = %+v, %v; want no note", result, err)
	}
}

func backfilledFiles(t *testing.T, repo *gitcmd.Repo, commit string) map[string]model.NoteFile {
	t.Helper()
	data, found, err := repo.ReadNote(commit)
	if err != nil || !found {
		t.Fatalf("note on %s = %t, %v", commit, found, err)
	}
	note, err := notes.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return note.Files
}

func commitAtTime(t *testing.T, root, message string, when time.Time) string {
	t.Helper()
	git(t, root, "add", "-A")
	command := exec.Command("git", "commit", "-q", "-m", message)
	command.Dir = root
	date := when.Format(time.RFC3339)
	command.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_DATE="+date,
		"GIT_COMMITTER_DATE="+date,
	)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	return strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
}

func countObjects(t *testing.T, root string) int {
	t.Helper()
	total := 0
	for _, line := range strings.Split(git(t, root, "count-objects", "-v"), "\n") {
		name, value, _ := strings.Cut(line, ": ")
		if name == "count" || name == "in-pack" {
			count, err := strconv.Atoi(value)
			if err != nil {
				t.Fatal(err)
			}
			total += count
		}
	}
	return total
}
