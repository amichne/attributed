package app

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchNotesCommand(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appWrite(t, root, "app.txt", "base\n")
	appCommit(t, root, "base")

	for _, args := range [][]string{
		{"fetch-notes", "extra"},
		{"fetch-notes", "--unknown"},
		// Without --remote, the branch must track a remote.
		{"fetch-notes"},
	} {
		code, stdout, _, err := appRun(root, zeroAppTime(), nil, args...)
		if code != ExitUsage || err == nil || stdout != "" {
			t.Fatalf("%v = %d, %q, %v; want a usage error", args, code, stdout, err)
		}
	}
	// The hooks' form never fails and stays quiet when nothing is tracked.
	code, stdout, stderr, err := appRun(root, zeroAppTime(), nil, "fetch-notes", "--if-missing")
	if code != ExitSuccess || err != nil || stdout != "" || stderr != "" {
		t.Fatalf("fetch-notes --if-missing = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	// A failed fetch is reported, and fails only outside the hooks.
	code, _, stderr, err = appRun(root, zeroAppTime(), nil, "fetch-notes", "--remote", "missing")
	if code != ExitFailure || err == nil || !strings.Contains(stderr, "fetch attribution notes from missing") {
		t.Fatalf("fetch-notes --remote missing = %d, %q, %v", code, stderr, err)
	}
	// A remote nobody has pushed notes to yet is not a failure, and the
	// hooks' form says nothing about it.
	remote := filepath.Join(t.TempDir(), "remote.git")
	appGit(t, root, "init", "-q", "--bare", "-b", "main", remote)
	appGit(t, root, "remote", "add", "origin", remote)
	appGit(t, root, "push", "-q", "-u", "origin", "main")
	code, stdout, stderr, err = appRun(root, zeroAppTime(), nil, "fetch-notes", "--if-missing")
	if code != ExitSuccess || err != nil || stdout != "" || stderr != "" {
		t.Fatalf("fetch-notes --if-missing without remote notes = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	code, stdout, stderr, err = appRun(root, zeroAppTime(), nil, "fetch-notes")
	if code != ExitSuccess || err != nil || stderr != "" ||
		stdout != "git-attributed: origin has no attribution notes yet\n" {
		t.Fatalf("fetch-notes without remote notes = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	code, stdout, _, err = appRun(root, zeroAppTime(), nil, "fetch-notes", "--help")
	if code != ExitSuccess || err != nil || !strings.Contains(stdout, "Usage: git-attributed fetch-notes") {
		t.Fatalf("fetch-notes --help = %d, %q, %v", code, stdout, err)
	}
}
