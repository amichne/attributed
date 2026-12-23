package gitcmd

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestPathHistoryFollowsRenamesNewestFirst(t *testing.T) {
	t.Parallel()
	root := initRepository(t)
	repo, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	lines := "one\ntwo\nthree\nfour\nfive\n"
	writeFile(t, root, "f[1].txt", lines)
	first := commitAll(t, root, "first")
	writeFile(t, root, "other.txt", "x\n")
	commitAll(t, root, "other")
	writeFile(t, root, "f[1].txt", lines+"six\n")
	second := commitAll(t, root, "second")
	runGit(t, root, "mv", "f[1].txt", "ré named.txt")
	writeFile(t, root, "ré named.txt", lines+"six\nseven\n")
	third := commitAll(t, root, "rename")

	got, err := repo.PathHistory(third, "ré named.txt", 5)
	want := []PathVersion{
		{Commit: third, Path: "ré named.txt"},
		{Commit: second, Path: "f[1].txt"},
		{Commit: first, Path: "f[1].txt", Added: true},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("PathHistory() = %+v, %v, want %+v", got, err, want)
	}
	// A copy starts a new file.
	writeFile(t, root, "copy.txt", lines+"six\nseven\n")
	copied := commitAll(t, root, "copy")
	got, err = repo.PathHistory(copied, "copy.txt", 5)
	if err != nil || !reflect.DeepEqual(got, []PathVersion{{Commit: copied, Path: "copy.txt", Added: true}}) {
		t.Fatalf("PathHistory(copy) = %+v, %v", got, err)
	}
	if got, err := repo.PathHistory(third, "ré named.txt", 1); err != nil || !reflect.DeepEqual(got, want[:1]) {
		t.Fatalf("PathHistory(limit 1) = %+v, %v", got, err)
	}
	if got, err := repo.PathHistory(third, "ré named.txt", 0); err != nil || got != nil {
		t.Fatalf("PathHistory(limit 0) = %v, %v", got, err)
	}
	if _, err := repo.PathHistory("HEAD", "f[1].txt", 1); err == nil {
		t.Fatal("PathHistory accepted a revision that is not an object ID")
	}
	if _, err := repo.PathHistory(third, "../outside", 1); err == nil {
		t.Fatal("PathHistory accepted a path outside the repository")
	}
}

func TestStreamNoteBlobsReadsInOrderAndReportsUnreadableNotes(t *testing.T) {
	t.Parallel()
	root := initRepository(t)
	repo, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "f.txt", "x\n")
	commit := commitAll(t, root, "first")
	first, err := repo.HashBytes([]byte("first note\n"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.HashBytes([]byte("second note\n"))
	if err != nil {
		t.Fatal(err)
	}
	missing := strings.Repeat("1", len(first))
	var got []string
	err = repo.StreamNoteBlobs([]string{second, missing, commit, first}, func(oid string, data []byte, err error) error {
		switch {
		case errors.Is(err, ErrNoteUnavailable):
			got = append(got, "unavailable")
		case err != nil:
			return err
		default:
			got = append(got, string(data))
		}
		return nil
	})
	want := []string{"second note\n", "unavailable", "unavailable", "first note\n"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("StreamNoteBlobs() = %q, %v, want %q", got, err, want)
	}
	stop := errors.New("stop")
	calls := 0
	err = repo.StreamNoteBlobs([]string{first, second}, func(string, []byte, error) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("StreamNoteBlobs(stopping) = %v after %d visits", err, calls)
	}
	if err := repo.StreamNoteBlobs([]string{"HEAD"}, nil); err == nil {
		t.Fatal("StreamNoteBlobs accepted a revision that is not an object ID")
	}
}

func TestParsePathHistoryRejectsMalformedOutput(t *testing.T) {
	t.Parallel()
	commit := strings.Repeat("a", 40)
	for _, out := range []string{
		"\nM\x00f.txt\x00",
		commit + "\x00",
		commit + "\x00\nR100\x00old.txt\x00",
		"not-a-commit\x00",
	} {
		if got, err := parsePathHistory(out); err == nil {
			t.Errorf("parsePathHistory(%q) = %+v, want an error", out, got)
		}
	}
}

// Git 2.43 takes object IDs in merge-file but rejects --diff-algorithm.
func TestMergeFileArgsNamesTheAlgorithmOnlyWhereGitAcceptsIt(t *testing.T) {
	t.Parallel()
	plain := []string{"merge-file", "--object-id", "-p", "current", "base", "other"}
	histogram := []string{"merge-file", "--object-id", "-p", "--diff-algorithm=histogram", "current", "base", "other"}
	for _, test := range []struct {
		major, minor int
		want         []string
	}{
		{2, 43, plain},
		{2, 44, histogram},
		{3, 0, histogram},
	} {
		if got := mergeFileArgs(test.major, test.minor, "current", "base", "other"); !reflect.DeepEqual(got, test.want) {
			t.Errorf("mergeFileArgs(%d.%d) = %q, want %q", test.major, test.minor, got, test.want)
		}
	}
}

func TestMergeBlobsAppliesOneSideOrReportsAConflict(t *testing.T) {
	t.Parallel()
	root := initRepository(t)
	repo, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if !repo.CanMergeBlobs() {
		t.Skip("this Git's merge-file does not take object IDs")
	}
	blob := func(content string) string {
		t.Helper()
		oid, err := repo.HashBytes([]byte(content))
		if err != nil {
			t.Fatal(err)
		}
		return oid
	}
	base := blob("a\nb\nc\n")
	current := blob("a\nb\nc\nd\n")
	other := blob("A\nb\nc\n")
	merged, clean, err := repo.MergeBlobs(current, base, other)
	if err != nil || !clean || string(merged) != "A\nb\nc\nd\n" {
		t.Fatalf("MergeBlobs(clean) = %q, %t, %v", merged, clean, err)
	}
	conflicting := blob("a\nb\nc\nD\n")
	merged, clean, err = repo.MergeBlobs(current, base, conflicting)
	if err != nil || clean || merged != nil {
		t.Fatalf("MergeBlobs(conflict) = %q, %t, %v", merged, clean, err)
	}
	if _, _, err := repo.MergeBlobs("HEAD", base, other); err == nil {
		t.Fatal("MergeBlobs accepted a revision that is not an object ID")
	}
	missing := strings.Repeat("1", len(base))
	if _, _, err := repo.MergeBlobs(current, base, missing); err == nil {
		t.Fatal("MergeBlobs accepted a missing object")
	}
}
