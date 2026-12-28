//go:build unix

package gitcmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// networkRepo returns a repository with one note whose origin goes through
// a fake ssh that runs script. The name ssh keeps Git from probing it with
// -G first, so the script receives the connection.
func networkRepo(t *testing.T, script string) (string, *Repo) {
	t.Helper()
	root := initRepository(t)
	writeFile(t, root, "file.txt", "base\n")
	commit := commitAll(t, root, "base")
	runGit(t, root, "notes", "--ref="+testNotesRef, "add", "-m", "note", commit)
	runGit(t, root, "remote", "add", "origin", "ssh://example.invalid/repo.git")
	fakeSSH := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(fakeSSH, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", fakeSSH)
	repo, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, repo
}

func shortNetworkTimeout(t *testing.T) {
	t.Helper()
	previous := networkTimeout
	networkTimeout = 500 * time.Millisecond
	t.Cleanup(func() { networkTimeout = previous })
}

// A transport child that outlives Git, like an ssh waiting for a passphrase
// or an agent approval, still holds Git's stderr. The timeout must stop the
// fetch anyway, or the Git hook that runs it never returns.
func TestNetworkCommandsStopAtTimeoutWhenTransportOutlivesGit(t *testing.T) {
	shortNetworkTimeout(t)
	for name, run := range map[string]func(*Repo) error{
		"fetch": func(repo *Repo) error { return repo.FetchNotes("origin", NotesOnRef) },
		"push":  func(repo *Repo) error { _, err := repo.PushNotes("origin", NotesOnRef); return err },
	} {
		t.Run(name, func(t *testing.T) {
			_, repo := networkRepo(t, "sleep 30\n")
			done := make(chan error, 1)
			go func() { done <- run(repo) }()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "timed out") {
					t.Fatalf("err = %v, want a timeout", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("network command still running 10s after a 500ms timeout")
			}
		})
	}
}

// Agents such as Copilot run shell commands in a terminal nobody answers.
// A transport prompt there, from ssh or a credential helper, would wait
// forever, so network commands run without a controlling terminal.
func TestNetworkCommandsRunWithoutControllingTerminal(t *testing.T) {
	tty, err := os.Open("/dev/tty")
	if err != nil {
		t.Skip("the test process has no controlling terminal to withhold")
	}
	_ = tty.Close()
	marker := filepath.Join(t.TempDir(), "marker")
	_, repo := networkRepo(t, "if (exec 3</dev/tty) 2>/dev/null; then echo tty; else echo none; fi >'"+marker+"'\nexit 1\n")
	if err := repo.FetchNotes("origin", NotesOnRef); err == nil {
		t.Fatal("fetch through a failing transport succeeded")
	}
	data, err := os.ReadFile(marker)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != "none" {
		t.Fatalf("transport terminal = %q, want none", got)
	}
}
