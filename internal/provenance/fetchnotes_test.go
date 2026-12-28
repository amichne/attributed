package provenance

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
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

// squashMergedFeature has the author push a noted feature branch and then
// squash-merge it into main the way a forge does, with no note on the squash
// commit. It returns the squash commit and the feature note's file entry.
func squashMergedFeature(t *testing.T, author string) (string, model.NoteFile) {
	t.Helper()
	git(t, author, "switch", "-q", "-c", "feature")
	write(t, author, "file.txt", "base\nai\n")
	feature := commit(t, author, "feature")
	blob := strings.TrimSpace(git(t, author, "rev-parse", feature+":file.txt"))
	file := model.NoteFile{Blob: blob, Ranges: []model.Range{
		{Start: 1, End: 1, Attribution: model.Attribution{Author: model.AuthorHuman}},
		{Start: 2, End: 2, Attribution: model.Attribution{Author: model.AuthorAI, Agent: "claude", Model: "m", Session: "s"}},
	}}
	data, err := notes.Encode(model.Note{Version: model.NoteVersion, Files: map[string]model.NoteFile{"file.txt": file}})
	if err != nil {
		t.Fatal(err)
	}
	git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-m", string(data), feature)
	git(t, author, "push", "-q", "origin", "feature", attributionNotesRef)
	git(t, author, "switch", "-q", "main")
	git(t, author, "merge", "-q", "--squash", "feature")
	squash := commit(t, author, "feature (#1)")
	git(t, author, "push", "-q", "origin", "main")
	return squash, file
}

// A forge squash-merges a noted pull request without writing a note. The
// fetch after the pull brings the pull request's notes, writes the squash
// commit's note from them, and pushes it, so later commits stop fetching
// for it and other clones fetch the note.
func TestFetchNotesBackfillsAndPushesTheForgeCommitNote(t *testing.T) {
	t.Parallel()
	author, clone, repo := pulledClone(t)
	squash, file := squashMergedFeature(t, author)
	git(t, clone, "pull", "-q", "--ff-only")

	start := time.Now()
	result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: start})
	if err != nil || result.Skipped != "" || result.Merge.Added != 1 ||
		!reflect.DeepEqual(result.Backfill.Commits, []string{squash}) || !result.Pushed {
		t.Fatalf("first FetchNotes() = %+v, %v", result, err)
	}
	data, found, err := repo.ReadNote(squash)
	if err != nil || !found {
		t.Fatalf("squash commit note = %t, %v", found, err)
	}
	note, err := notes.Decode(data)
	if err != nil || !reflect.DeepEqual(note.Files, map[string]model.NoteFile{"file.txt": file}) {
		t.Fatalf("squash commit note = %+v, %v; want the feature note's file", note, err)
	}
	remote := strings.TrimSpace(git(t, clone, "remote", "get-url", "origin"))
	if got := git(t, remote, "notes", "--ref="+attributionNotesRef, "show", squash); got != string(data) {
		t.Fatalf("remote squash note = %q, want %q", got, data)
	}
	result, err = FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: start.Add(2 * time.Minute)})
	if err != nil || result.Skipped != "upstream already has a note" {
		t.Fatalf("FetchNotes() after the backfill = %+v, %v", result, err)
	}
}

// A cloud session can push notes only to a branch. Another clone merges them
// after its pull and shares them on the notes ref, and a clone that also
// shares through the branch pushes its backfilled note there.
func TestFetchNotesReadsTheNotesBranch(t *testing.T) {
	t.Parallel()
	branch := gitcmd.NotesOnBranch.Ref()
	for name, test := range map[string]struct {
		onBranch       bool
		pushed, stayed string
	}{
		"clone that shares the ref":    {pushed: attributionNotesRef},
		"clone that shares the branch": {onBranch: true, pushed: branch, stayed: attributionNotesRef},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			author, clone, repo := pulledClone(t)
			before := strings.TrimSpace(git(t, author, "rev-parse", attributionNotesRef))
			squash, file := squashMergedFeature(t, author)
			git(t, author, "push", "-q", "origin", attributionNotesRef+":"+branch, "+"+before+":"+attributionNotesRef)
			remote := strings.TrimSpace(git(t, clone, "remote", "get-url", "origin"))
			stayed := ""
			if test.stayed != "" {
				stayed = git(t, remote, "rev-parse", test.stayed)
			}
			git(t, clone, "pull", "-q", "--ff-only")

			result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, OnBranch: test.onBranch, Now: time.Now()})
			if err != nil || result.Merge.Added != 1 || !result.Pushed ||
				!reflect.DeepEqual(result.Backfill.Commits, []string{squash}) {
				t.Fatalf("FetchNotes() = %+v, %v", result, err)
			}
			data, _, err := repo.ReadNote(squash)
			if err != nil {
				t.Fatal(err)
			}
			note, err := notes.Decode(data)
			if err != nil || !reflect.DeepEqual(note.Files, map[string]model.NoteFile{"file.txt": file}) {
				t.Fatalf("squash commit note = %+v, %v; want the feature note's file", note, err)
			}
			if got, want := git(t, remote, "rev-parse", test.pushed), git(t, clone, "rev-parse", attributionNotesRef); got != want {
				t.Fatalf("remote %s = %q, want %q", test.pushed, got, want)
			}
			if test.stayed == "" {
				if got := git(t, remote, "for-each-ref", branch); got != "" {
					t.Fatalf("remote still has the notes branch: %q", got)
				}
			} else if got := git(t, remote, "rev-parse", test.stayed); got != stayed {
				t.Fatalf("remote %s moved to %q", test.stayed, got)
			}
		})
	}
}

// branchedNotes puts a second note on the notes branch only, and lets clone
// see that branch the way a pull does while its upstream already has a note.
func branchedNotes(t *testing.T, author, clone string) (remote, tip string) {
	t.Helper()
	head := strings.TrimSpace(git(t, author, "rev-parse", "HEAD"))
	other := strings.TrimSpace(git(t, author, "commit-tree", head+"^{tree}", "-p", head, "-m", "cloud"))
	git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-m", "cloud note", other)
	git(t, author, "push", "-q", "origin", attributionNotesRef+":"+gitcmd.NotesOnBranch.Ref())
	git(t, clone, "fetch", "-q", "origin")
	return strings.TrimSpace(git(t, clone, "remote", "get-url", "origin")),
		strings.TrimSpace(git(t, author, "rev-parse", attributionNotesRef))
}

func TestFetchNotesRetiresTheNotesBranch(t *testing.T) {
	t.Parallel()
	branch := gitcmd.NotesOnBranch.Ref()
	t.Run("after its notes reached the notes ref", func(t *testing.T) {
		t.Parallel()
		author, clone, repo := pulledClone(t)
		remote, tip := branchedNotes(t, author, clone)
		result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: time.Now()})
		if err != nil || !result.Pushed || result.Merge.Added != 1 || len(result.Backfill.Commits) != 0 {
			t.Fatalf("FetchNotes() = %+v, %v", result, err)
		}
		git(t, remote, "merge-base", "--is-ancestor", tip, attributionNotesRef)
		if got := git(t, remote, "for-each-ref", branch); got != "" {
			t.Fatalf("remote still has the notes branch: %q", got)
		}
	})
	t.Run("only while the merged notes are its tip", func(t *testing.T) {
		t.Parallel()
		author, clone, repo := pulledClone(t)
		remote, _ := branchedNotes(t, author, clone)
		git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-f", "-m", "raced note", "HEAD^{tree}")
		raced := strings.TrimSpace(git(t, author, "rev-parse", attributionNotesRef))
		git(t, author, "push", "-q", "origin", attributionNotesRef+":refs/heads/raced-objects")
		// The raced push lands with the notes push, before the delete
		// connects, so only the lease can tell that the branch moved.
		hook := "#!/bin/sh\nunset GIT_QUARANTINE_PATH\nread -r _ new ref\n" +
			"[ \"$ref\" != " + attributionNotesRef + " ] || git update-ref " + branch + " " + raced + "\n"
		if err := os.WriteFile(filepath.Join(remote, "hooks", "pre-receive"), []byte(hook), 0o755); err != nil {
			t.Fatal(err)
		}
		result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: time.Now()})
		if err != nil || !result.Pushed {
			t.Fatalf("FetchNotes() = %+v, %v", result, err)
		}
		if got := strings.TrimSpace(git(t, remote, "rev-parse", branch)); got != raced {
			t.Fatalf("notes branch = %q, want the raced push %q", got, raced)
		}
	})
	t.Run("not when the pushed notes lack its tip", func(t *testing.T) {
		t.Parallel()
		author, clone, repo := pulledClone(t)
		remote, tip := branchedNotes(t, author, clone)
		// Another notes command replaced the fetched ref, so this one
		// merged and pushed notes without the branch's.
		pushed, err := repo.PushNotes("origin", gitcmd.NotesOnRef)
		if err != nil {
			t.Fatal(err)
		}
		retireNotesBranch(repo, "origin", tip, pushed)
		if got := strings.TrimSpace(git(t, remote, "rev-parse", branch)); got != tip {
			t.Fatalf("notes branch = %q, want %q", got, tip)
		}
	})
	t.Run("not when the remote refuses the notes ref", func(t *testing.T) {
		t.Parallel()
		author, clone, repo := pulledClone(t)
		remote, tip := branchedNotes(t, author, clone)
		hook := "#!/bin/sh\ncase $1 in refs/notes/*) exit 1 ;; esac\n"
		if err := os.WriteFile(filepath.Join(remote, "hooks", "update"), []byte(hook), 0o755); err != nil {
			t.Fatal(err)
		}
		result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: time.Now()})
		if err != nil || result.Pushed || len(result.Backfill.Warnings) != 0 {
			t.Fatalf("FetchNotes() = %+v, %v", result, err)
		}
		if got := strings.TrimSpace(git(t, remote, "rev-parse", branch)); got != tip {
			t.Fatalf("notes branch = %q, want %q", got, tip)
		}
	})
	t.Run("not from a clone that shares the branch", func(t *testing.T) {
		t.Parallel()
		author, clone, repo := pulledClone(t)
		remote, tip := branchedNotes(t, author, clone)
		result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, OnBranch: true, Now: time.Now()})
		if err != nil || result.Skipped != "upstream already has a note" {
			t.Fatalf("FetchNotes() = %+v, %v", result, err)
		}
		if got := strings.TrimSpace(git(t, remote, "rev-parse", branch)); got != tip {
			t.Fatalf("notes branch = %q, want %q", got, tip)
		}
	})
	t.Run("once when another clone deleted it", func(t *testing.T) {
		t.Parallel()
		author, clone, repo := pulledClone(t)
		remote, _ := branchedNotes(t, author, clone)
		git(t, remote, "update-ref", "-d", branch)
		now := time.Now()
		if result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: now}); err != nil || result.Skipped != "" || result.Pushed {
			t.Fatalf("first FetchNotes() = %+v, %v", result, err)
		}
		if result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: now.Add(time.Hour)}); err != nil || result.Skipped == "" {
			t.Fatalf("second FetchNotes() = %+v, %v", result, err)
		}
	})
}

// A remote may hold notes only on the branch, before any other clone shared
// them on the notes ref.
func TestFetchNotesNeedsOnlyOneSource(t *testing.T) {
	t.Parallel()
	_, clone, repo := pulledClone(t)
	remote := strings.TrimSpace(git(t, clone, "remote", "get-url", "origin"))
	git(t, remote, "update-ref", gitcmd.NotesOnBranch.Ref(), attributionNotesRef)
	git(t, remote, "update-ref", "-d", attributionNotesRef)
	git(t, clone, "update-ref", "-d", attributionNotesRef)
	result, err := FetchNotes(repo, FetchNotesOptions{Remote: "origin", Now: time.Now()})
	if err != nil || result.Merge.Added != 1 || !result.Merge.FastForwarded {
		t.Fatalf("FetchNotes(branch only) = %+v, %v", result, err)
	}
	git(t, remote, "update-ref", "-d", gitcmd.NotesOnBranch.Ref())
	if _, err := FetchNotes(repo, FetchNotesOptions{Remote: "origin", Now: time.Now()}); !errors.Is(err, gitcmd.ErrNoRemoteNotes) {
		t.Fatalf("FetchNotes(neither) error = %v, want ErrNoRemoteNotes", err)
	}
}

// A backfilled note that was not pushed yields to a different note the
// remote holds for the same commit, such as one another clone backfilled
// first, instead of failing the merge as a conflict.
func TestMergeRemoteNotesReplacesADifferentBackfilledNote(t *testing.T) {
	t.Parallel()
	author, clone, repo := pulledClone(t)
	squash, _ := squashMergedFeature(t, author)
	git(t, clone, "pull", "-q", "--ff-only")
	if _, err := FetchNotes(repo, FetchNotesOptions{Remote: "origin", Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	backfill, err := BackfillNotes(repo, squash)
	if err != nil || !reflect.DeepEqual(backfill.Commits, []string{squash}) {
		t.Fatalf("BackfillNotes() = %+v, %v", backfill, err)
	}
	git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-m", "action note", squash)
	git(t, author, "push", "-q", "origin", attributionNotesRef)

	result, err := FetchNotes(repo, FetchNotesOptions{Remote: "origin", Now: time.Now()})
	if err != nil || result.Merge.Added != 1 ||
		!reflect.DeepEqual(result.Merge.Warnings, []string{"replaced the backfilled note on " + squash + " with the remote's"}) {
		t.Fatalf("FetchNotes() = %+v, %v", result, err)
	}
	if got := noteText(t, clone, squash); got != "action note" {
		t.Fatalf("squash commit note = %q, want the remote's", got)
	}
	if ledger, err := loadBackfillLedger(repo); err != nil || len(ledger) != 0 {
		t.Fatalf("ledger after the merge = %v, %v", ledger, err)
	}
}

// A note someone else wrote on a commit stays a conflict, even when a
// backfill once wrote that commit's note.
func TestMergeRemoteNotesKeepsConflictsForNotesNoLongerBackfilled(t *testing.T) {
	t.Parallel()
	author, clone, repo := pulledClone(t)
	squash, _ := squashMergedFeature(t, author)
	git(t, clone, "pull", "-q", "--ff-only")
	if _, err := FetchNotes(repo, FetchNotesOptions{Remote: "origin", Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := BackfillNotes(repo, squash); err != nil {
		t.Fatal(err)
	}
	git(t, clone, "notes", "--ref="+attributionNotesRef, "add", "-f", "-m", "local note", squash)
	git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-m", "action note", squash)
	git(t, author, "push", "-q", "origin", attributionNotesRef)

	if _, err := FetchNotes(repo, FetchNotesOptions{Remote: "origin", Now: time.Now()}); !errors.Is(err, gitcmd.ErrNotesConflict) {
		t.Fatalf("FetchNotes() error = %v, want ErrNotesConflict", err)
	}
	if got := noteText(t, clone, squash); got != "local note" {
		t.Fatalf("squash commit note = %q, want the local one", got)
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
