package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestForgeMergeUsageErrors(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	for _, args := range [][]string{
		{"forge-merge"},
		{"forge-merge", "--source", "HEAD"},
		{"forge-merge", "--source", "HEAD", "--target", "HEAD", "--mode", "octopus"},
		{"forge-merge", "--source", "HEAD", "--target", "HEAD", "extra"},
		{"forge-merge", "--unknown"},
	} {
		code, stdout, _, err := appRun(root, zeroAppTime(), nil, args...)
		if code != ExitUsage || err == nil || stdout != "" {
			t.Fatalf("%v = %d, %q, %v; want a usage error", args, code, stdout, err)
		}
	}
	code, stdout, _, err := appRun(root, zeroAppTime(), nil, "forge-merge", "--help")
	if code != ExitSuccess || err != nil || !strings.Contains(stdout, "Usage: git-attributed forge-merge") {
		t.Fatalf("forge-merge --help = %d, %q, %v", code, stdout, err)
	}
}

func TestForgeMergeReportsJSONAndFailures(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appWrite(t, root, "app.txt", "base\n")
	appCommit(t, root, "base")
	appGit(t, root, "switch", "-q", "-c", "feature")
	appWrite(t, root, "app.txt", "base\nfeature\n")
	appCommit(t, root, "feature")
	appGit(t, root, "switch", "-q", "main")
	appGit(t, root, "merge", "-q", "--squash", "feature")
	appCommit(t, root, "feature (#1)")

	code, stdout, stderr, err := appRun(root, zeroAppTime(), nil,
		"forge-merge", "--source", "feature", "--target", "main", "--json")
	if code != ExitSuccess || err != nil || stderr != "" {
		t.Fatalf("forge-merge --json = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	var result struct {
		Mode          string   `json:"mode"`
		SourceCommits int      `json:"source_commits"`
		Written       int      `json:"written"`
		Warnings      []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("forge-merge --json output %q: %v", stdout, err)
	}
	// The feature commit has no note, so there is nothing to reproject.
	if result.Mode != "squash" || result.SourceCommits != 1 || result.Written != 0 ||
		result.Warnings == nil {
		t.Fatalf("forge-merge result = %+v", result)
	}

	code, stdout, stderr, err = appRun(root, zeroAppTime(), nil,
		"forge-merge", "--source", "feature", "--target", "main")
	if code != ExitSuccess || err != nil || stdout != "squash merge: wrote 0 notes from 1 source commits\n" ||
		!strings.Contains(stderr, "warning: skipped unrelated rewrite mapping") {
		t.Fatalf("forge-merge = %d, %q, %q, %v", code, stdout, stderr, err)
	}

	code, _, stderr, err = appRun(root, zeroAppTime(), nil,
		"forge-merge", "--source", "no-such-branch", "--target", "main")
	if code != ExitFailure || err == nil || !strings.Contains(stderr, "source") {
		t.Fatalf("forge-merge with a bad source = %d, %q, %v", code, stderr, err)
	}
}
