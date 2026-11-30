package provenance

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
)

// pulledClone returns an author repository, a clone of it through a bare
// remote, and the clone's Repo. The author pushes a branch and its notes;
// the clone tracks origin/main.
func pulledClone(t *testing.T) (author, clone string, repo *gitcmd.Repo) {
	t.Helper()
	author = testRepo(t)
	write(t, author, "file.txt", "base\n")
	base := commit(t, author, "base")
	git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-m", "base note", base)
	remote := filepath.Join(t.TempDir(), "remote.git")
	git(t, author, "init", "-q", "--bare", "-b", "main", remote)
	git(t, author, "remote", "add", "origin", remote)
	git(t, author, "push", "-q", "origin", "main", attributionNotesRef)
	clone = filepath.Join(t.TempDir(), "clone")
	git(t, author, "clone", "-q", remote, clone)
	git(t, clone, "config", "user.name", "Clone User")
	git(t, clone, "config", "user.email", "clone@example.invalid")
	git(t, clone, "fetch", "-q", "origin", attributionNotesRef+":"+attributionNotesRef)
	repo, err := gitcmd.Discover(clone)
	if err != nil {
		t.Fatal(err)
	}
	return author, clone, repo
}

// pushFromAuthor commits on the author side and pushes the commit, with
// a note when noted is true.
func pushFromAuthor(t *testing.T, author, content string, noted bool) string {
	t.Helper()
	write(t, author, "file.txt", content)
	pushed := commit(t, author, strings.TrimSpace(content))
	refs := []string{"main"}
	if noted {
		git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-m", "note for "+content, pushed)
		refs = append(refs, attributionNotesRef)
	}
	git(t, author, append([]string{"push", "-q", "origin"}, refs...)...)
	return pushed
}

func TestFetchNotesAfterPullAddsTheUpstreamNote(t *testing.T) {
	t.Parallel()
	author, clone, repo := pulledClone(t)
	pulled := pushFromAuthor(t, author, "next\n", true)
	git(t, clone, "pull", "-q", "--ff-only")
	if _, found, err := repo.ReadNote(pulled); err != nil || found {
		t.Fatalf("pulled commit note before fetch = %t, %v", found, err)
	}
	now := time.Now()
	result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: now})
	if err != nil || result.Skipped != "" || result.Remote != "origin" || result.Merge.Added != 1 {
		t.Fatalf("FetchNotes() = %+v, %v", result, err)
	}
	if got := noteText(t, clone, pulled); got != "note for next" {
		t.Fatalf("pulled commit note = %q", got)
	}
	assertFetchedRefRemoved(t, repo)
	result, err = FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: now})
	if err != nil || result.Skipped != "upstream already has a note" {
		t.Fatalf("second FetchNotes() = %+v, %v", result, err)
	}
}

// While the forge is still writing the note, later commits retry a few
// times, a minute apart, and then stop.
func TestFetchNotesRetriesAMissingNoteAFewTimes(t *testing.T) {
	t.Parallel()
	author, clone, repo := pulledClone(t)
	pushFromAuthor(t, author, "unnoted\n", false)
	git(t, clone, "pull", "-q", "--ff-only")
	start := time.Now()
	for _, step := range []struct {
		after   time.Duration
		skipped string
	}{
		{0, ""},
		{10 * time.Second, "fetched recently"},
		{2 * time.Minute, ""},
		{4 * time.Minute, ""},
		{6 * time.Minute, "upstream note still missing after retries"},
	} {
		result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: start.Add(step.after)})
		if err != nil || result.Skipped != step.skipped {
			t.Fatalf("FetchNotes() after %s = %+v, %v; want skipped %q", step.after, result, err, step.skipped)
		}
	}
	// The note arrives with the next pulled commit, which starts a new count.
	pulled := pushFromAuthor(t, author, "noted\n", true)
	git(t, clone, "pull", "-q", "--ff-only")
	result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: start.Add(7 * time.Minute)})
	if err != nil || result.Skipped != "" || result.Merge.Added != 1 {
		t.Fatalf("FetchNotes() for the next commit = %+v, %v", result, err)
	}
	if got := noteText(t, clone, pulled); got != "note for noted" {
		t.Fatalf("pulled commit note = %q", got)
	}
}

func TestFetchNotesSkipsWithoutAPulledUpstream(t *testing.T) {
	t.Parallel()
	author, clone, repo := pulledClone(t)
	pushFromAuthor(t, author, "fetched only\n", true)
	git(t, clone, "fetch", "-q", "origin")
	result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: time.Now()})
	if err != nil || result.Skipped != "upstream not in HEAD's history" {
		t.Fatalf("FetchNotes(not pulled) = %+v, %v", result, err)
	}
	git(t, clone, "switch", "-q", "--detach")
	result, err = FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: time.Now()})
	if err != nil || result.Skipped != "no upstream" {
		t.Fatalf("FetchNotes(detached) = %+v, %v", result, err)
	}
	if _, err := FetchNotes(repo, FetchNotesOptions{Now: time.Now()}); !errors.Is(err, ErrNoUpstream) {
		t.Fatalf("FetchNotes(detached, no remote) error = %v, want ErrNoUpstream", err)
	}
	// An explicit remote fetches without an upstream.
	result, err = FetchNotes(repo, FetchNotesOptions{Remote: "origin", Now: time.Now()})
	if err != nil || result.Skipped != "" || result.Merge.Added != 1 {
		t.Fatalf("FetchNotes(origin) = %+v, %v", result, err)
	}
}
