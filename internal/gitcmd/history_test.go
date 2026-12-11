package gitcmd

import (
	"strings"
	"testing"
)

func TestRecentCommitsAndMergeAdditions(t *testing.T) {
	root := initRepository(t)
	writeFile(t, root, "base", "one\n")
	first := commitAll(t, root, "base")
	runGit(t, root, "checkout", "-b", "topic")
	writeFile(t, root, "new file", "first\nsecond")
	writeFile(t, root, "binary", "abc\x00def")
	commitAll(t, root, "second parent")
	runGit(t, root, "checkout", "main")
	writeFile(t, root, "base", "one\ntwo\n")
	second := commitAll(t, root, "first parent")
	runGit(t, root, "merge", "--no-ff", "-m", "merge", "topic")
	merge := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
	repo, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	commits, err := repo.RecentCommits(merge, 10)
	if err != nil || len(commits) != 3 || commits[0].Parent != second || commits[1].Parent != first || commits[2].Parent != "" {
		t.Fatalf("first-parent history: %+v, %v", commits, err)
	}
	adds, err := repo.Additions(commits[0])
	blob := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD:new file"))
	if err != nil || len(adds) != 1 || adds[0] != (Addition{"new file", blob, 1, 2}) {
		t.Fatalf("additions: %+v, %v", adds, err)
	}
	// A shallow walk reports no parents for its last (non-root) commit.
	if _, err := repo.Additions(CommitSummary{ID: second}); err == nil {
		t.Fatal("a truncated history would count inherited lines as additions")
	}
}
