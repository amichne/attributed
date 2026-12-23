package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCheckpointRecordsEditsInTheRepositoryThatHoldsTheFile runs the hook
// from a session folder that does not hold the edited file: a plain folder
// with several clones in it, or another repository.
func TestCheckpointRecordsEditsInTheRepositoryThatHoldsTheFile(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name    string
		session func(t *testing.T) string
	}{
		{"session folder outside every repository", appResolvedDir},
		{"session folder in another repository", func(t *testing.T) string {
			other := appRepo(t)
			appWrite(t, other, "other.txt", "other\n")
			appCommit(t, other, "other")
			return other
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			session := test.session(t)
			root := appRepo(t)
			appWrite(t, root, "file.txt", "base\n")
			appCommit(t, root, "base")
			payload := claudeEditPayload(t, session, filepath.Join(root, "file.txt"))

			stdout := runCheckpointBlameFlowFrom(t, session, root, now, "claude", payload, payload)
			if !strings.Contains(stdout, "ai:claude/") {
				t.Fatalf("blame %q does not attribute the line to Claude Code", stdout)
			}
			assertNoCheckpointLog(t, session)
		})
	}
}

// TestCheckpointSplitsOneEditAcrossRepositories records each file of one
// event in its own repository, and only there.
func TestCheckpointSplitsOneEditAcrossRepositories(t *testing.T) {
	t.Parallel()
	session := appResolvedDir(t)
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	roots := []string{appRepo(t), appRepo(t)}
	for _, root := range roots {
		appWrite(t, root, "file.txt", "base\n")
		appCommit(t, root, "base")
	}
	payload := agentPayload(t, map[string]any{
		"session_id": "s1", "model": "sim-model", "tool_name": "Edit",
		"file_paths": []string{filepath.Join(roots[0], "file.txt"), filepath.Join(roots[1], "file.txt")},
	})
	code, _, stderr, err := appRun(session, now, strings.NewReader(payload),
		"checkpoint", "portable-factory", "--type", "ai", "--hook-input", "stdin")
	if code != ExitSuccess || err != nil || stderr != "" {
		t.Fatalf("checkpoint = %d, %q, %v", code, stderr, err)
	}
	for _, root := range roots {
		log, err := os.ReadFile(filepath.Join(root, ".git", "attributed", "checkpoints.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		if records := strings.Count(string(log), "\n"); records != 1 || strings.Count(string(log), `"path":"file.txt"`) != 1 {
			t.Fatalf("checkpoint log of %s = %q, want one record of file.txt", root, log)
		}
	}
}

// TestCheckpointIgnoresEditsNoRepositoryHolds covers a file in a plain
// folder and a file in a Git directory, which no worktree holds. A session
// outside every repository has nothing to record and says nothing.
func TestCheckpointIgnoresEditsNoRepositoryHolds(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	root := appRepo(t)
	appWrite(t, root, "file.txt", "base\n")
	appCommit(t, root, "base")
	for name, path := range map[string]string{
		"plain folder":  filepath.Join(appResolvedDir(t), "missing", "notes.md"),
		"Git directory": filepath.Join(root, ".git", "config"),
	} {
		t.Run(name, func(t *testing.T) {
			session := appResolvedDir(t)
			code, _, stderr, err := appRun(session, now, strings.NewReader(claudeEditPayload(t, session, path)),
				"checkpoint", "claude", "--type", "ai", "--hook-input", "stdin")
			if code != ExitSuccess || err != nil || stderr != "" {
				t.Fatalf("checkpoint = %d, %q, %v; want silence", code, stderr, err)
			}
			assertNoCheckpointLog(t, root)
		})
	}
}

func claudeEditPayload(t *testing.T, cwd, path string) string {
	t.Helper()
	return agentPayload(t, map[string]any{
		"session_id": "s1", "transcript_path": filepath.Join(cwd, "absent.jsonl"), "cwd": cwd,
		"tool_name": "Edit", "tool_use_id": "toolu_1", "tool_input": map[string]any{"file_path": path},
	})
}

func assertNoCheckpointLog(t *testing.T, root string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, ".git", "attributed", "checkpoints.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("checkpoint log in %s: %v, want none", root, err)
	}
}
