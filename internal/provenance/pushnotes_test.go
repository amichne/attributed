package provenance

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
)

// racedRemote makes another clone win the race for the first races pushes
// from clone: each time, its next note reaches the notes branch after the
// fetch and right before the push.
func racedRemote(t *testing.T, author, clone string, races int) {
	t.Helper()
	remote := strings.TrimSpace(git(t, clone, "remote", "get-url", "origin"))
	dir := t.TempDir()
	var tips strings.Builder
	for i := range races {
		write(t, author, "file.txt", fmt.Sprintf("race %d\n", i))
		raced := commit(t, author, fmt.Sprintf("race %d", i))
		git(t, author, "notes", "--ref="+attributionNotesRef, "add", "-m", "raced note", raced)
		tips.WriteString(git(t, author, "rev-parse", attributionNotesRef))
	}
	git(t, author, "push", "-q", "origin", attributionNotesRef+":refs/heads/raced-objects")
	tipsFile := filepath.Join(dir, "tips")
	if err := os.WriteFile(tipsFile, []byte(tips.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	// Git starts this instead of git-receive-pack, before the remote lists
	// its refs to the push.
	script := filepath.Join(dir, "receive-pack")
	content := fmt.Sprintf(`#!/bin/sh
tip=$(head -n 1 '%[1]s')
if [ -n "$tip" ]; then
  sed 1d '%[1]s' >'%[1]s.next' && mv '%[1]s.next' '%[1]s'
  git --git-dir='%[2]s' update-ref refs/heads/git-attributed/notes "$tip" || exit 1
fi
exec git-receive-pack "$@"
`, tipsFile, remote)
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, clone, "config", "remote.origin.receivepack", script)
}

func TestPushNotesRetriesALostRace(t *testing.T) {
	t.Parallel()
	author, clone, repo := pulledClone(t)
	write(t, clone, "file.txt", "agent\n")
	mine := commit(t, clone, "agent")
	git(t, clone, "notes", "--ref="+attributionNotesRef, "add", "-m", "agent note", mine)
	racedRemote(t, author, clone, 1)

	var waits []time.Duration
	result, err := PushNotes(repo, PushNotesOptions{
		Remote: "origin", Target: gitcmd.NotesOnBranch,
		Wait: func(wait time.Duration) { waits = append(waits, wait) },
	})
	if err != nil || !result.Pushed || result.Merge.Added != 1 || !result.Merge.Merged || len(waits) != 1 {
		t.Fatalf("PushNotes() = %+v, %v after waits %v", result, err, waits)
	}
	if waits[0] < 0 || waits[0] >= pushFirstWait {
		t.Fatalf("first wait = %s, want less than %s", waits[0], pushFirstWait)
	}
	remote := strings.TrimSpace(git(t, clone, "remote", "get-url", "origin"))
	for _, commit := range []string{mine, strings.TrimSpace(git(t, author, "rev-parse", "HEAD"))} {
		if list := git(t, remote, "ls-tree", "-r", "--name-only", gitcmd.NotesOnBranch.Ref()); !strings.Contains(strings.ReplaceAll(list, "/", ""), commit) {
			t.Fatalf("remote notes %q miss %s", list, commit)
		}
	}
}

func TestPushNotesGivesUp(t *testing.T) {
	t.Parallel()
	t.Run("when the remote never stops moving", func(t *testing.T) {
		t.Parallel()
		author, clone, repo := pulledClone(t)
		write(t, clone, "file.txt", "agent\n")
		git(t, clone, "notes", "--ref="+attributionNotesRef, "add", "-m", "agent note", commit(t, clone, "agent"))
		racedRemote(t, author, clone, pushMaxAttempts+1)
		waits := 0
		result, err := PushNotes(repo, PushNotesOptions{
			Remote: "origin", Target: gitcmd.NotesOnBranch,
			Wait: func(wait time.Duration) {
				if waits++; wait >= pushLongestWait {
					t.Errorf("wait %d = %s, want less than %s", waits, wait, pushLongestWait)
				}
			},
		})
		if !errors.Is(err, gitcmd.ErrNotesMoved) || result.Pushed || waits != pushMaxAttempts-1 {
			t.Fatalf("PushNotes() = %+v, %v after %d waits", result, err, waits)
		}
	})
	t.Run("at once when the remote refuses the ref", func(t *testing.T) {
		t.Parallel()
		_, clone, repo := pulledClone(t)
		remote := strings.TrimSpace(git(t, clone, "remote", "get-url", "origin"))
		if err := os.WriteFile(filepath.Join(remote, "hooks", "update"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		result, err := PushNotes(repo, PushNotesOptions{
			Remote: "origin", Target: gitcmd.NotesOnBranch,
			Wait: func(time.Duration) { t.Error("waited for a push that cannot pass") },
		})
		if err == nil || errors.Is(err, gitcmd.ErrNotesMoved) || result.Pushed {
			t.Fatalf("PushNotes() = %+v, %v", result, err)
		}
	})
	t.Run("at once when the remote notes are malformed", func(t *testing.T) {
		t.Parallel()
		_, clone, repo := pulledClone(t)
		head := strings.TrimSpace(git(t, clone, "rev-parse", "HEAD"))
		git(t, clone, "notes", "--ref="+attributionNotesRef, "add", "-f", "-m", "local note", head)
		local := git(t, clone, "rev-parse", attributionNotesRef)
		remote := strings.TrimSpace(git(t, clone, "remote", "get-url", "origin"))
		// mktree refuses a name with a slash, so the tree is written raw.
		blob, err := hex.DecodeString(strings.TrimSpace(git(t, remote, "rev-parse", "HEAD:file.txt")))
		if err != nil {
			t.Fatal(err)
		}
		treePath := filepath.Join(t.TempDir(), "tree")
		if err := os.WriteFile(treePath, []byte("100644 "+head[:2]+"/"+head[2:]+"\x00"+string(blob)), 0o600); err != nil {
			t.Fatal(err)
		}
		tree := strings.TrimSpace(git(t, remote, "hash-object", "-t", "tree", "--literally", "-w", treePath))
		malformed := git(t, remote, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit-tree", tree, "-m", "notes")
		git(t, remote, "update-ref", attributionNotesRef, strings.TrimSpace(malformed))
		result, err := PushNotes(repo, PushNotesOptions{
			Remote: "origin", Target: gitcmd.NotesOnRef,
			Wait: func(time.Duration) { t.Error("waited for notes that cannot merge") },
		})
		if err == nil || result.Pushed || git(t, clone, "rev-parse", attributionNotesRef) != local ||
			git(t, remote, "rev-parse", attributionNotesRef) != malformed {
			t.Fatalf("PushNotes() = %+v, %v", result, err)
		}
	})
}
