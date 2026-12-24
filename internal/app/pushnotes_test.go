package app

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
)

func TestPushNotesCommand(t *testing.T) {
	const branch = "refs/heads/git-attributed/notes"
	pushRepo := func(t *testing.T) (root, remote string, commits []string) {
		t.Helper()
		root, commits = mergeNotesRepo(t)
		remote = filepath.Join(t.TempDir(), "remote.git")
		appGit(t, root, "init", "-q", "--bare", remote)
		appGit(t, root, "remote", "add", "origin", remote)
		addNote(t, root, "refs/notes/attributed", commits[1], "local")
		return root, remote, commits
	}
	t.Run("pushes and merges", func(t *testing.T) {
		root, remote, commits := pushRepo(t)
		addNote(t, root, sideNotesRef, commits[2], "remote")
		appGit(t, root, "push", "-q", "origin", sideNotesRef+":refs/notes/attributed")
		code, stdout, stderr, err := appRun(root, time.Time{}, nil, "push-notes", "--remote", "origin", "--url", remote, "--notes-branch")
		if code != ExitSuccess || err != nil || stderr != "" ||
			stdout != "git-attributed: merged remote attribution notes, 1 added\n" {
			t.Fatalf("push-notes = %d, %q, %q, %v", code, stdout, stderr, err)
		}
		if got, want := appGit(t, remote, "rev-parse", branch), appGit(t, root, "rev-parse", "refs/notes/attributed"); got != want {
			t.Fatalf("remote notes branch = %q, want %q", got, want)
		}
	})
	t.Run("conflict on the branch", func(t *testing.T) {
		root, _, commits := pushRepo(t)
		addNote(t, root, sideNotesRef, commits[1], "remote")
		appGit(t, root, "push", "-q", "origin", sideNotesRef+":"+branch)
		code, _, stderr, err := appRun(root, time.Time{}, nil, "push-notes", "--remote", "origin", "--notes-branch")
		if code != ExitFailure || !errors.Is(err, gitcmd.ErrNotesConflict) ||
			!strings.Contains(stderr, `"$(git remote get-url --push origin)" +`+branch+":refs/notes/attributed-remote\n") {
			t.Fatalf("push-notes = %d, %q, %v", code, stderr, err)
		}
	})
	t.Run("credentials stay out of messages", func(t *testing.T) {
		root, _, _ := pushRepo(t)
		code, _, stderr, err := appRun(root, time.Time{}, nil,
			"push-notes", "--remote", "origin", "--url", "nosuchscheme://user:secret-token@example.invalid/repo.git")
		if code != ExitFailure || err == nil || strings.Contains(stderr+err.Error(), "secret-token") {
			t.Fatalf("push-notes = %d, %q, %v", code, stderr, err)
		}
	})
	t.Run("usage", func(t *testing.T) {
		for _, args := range [][]string{{}, {"--remote", "origin", "extra"}, {"--bad"}} {
			if code, _, stderr, err := appRun(t.TempDir(), time.Time{}, nil, append([]string{"push-notes"}, args...)...); code != ExitUsage || err == nil || stderr == "" {
				t.Fatalf("push-notes %v = %d, %q, %v", args, code, stderr, err)
			}
		}
	})
}
