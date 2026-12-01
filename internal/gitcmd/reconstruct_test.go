package gitcmd

import (
	"strings"
	"testing"
)

func TestPathChangesListsFirstParentChangesNewestFirst(t *testing.T) {
	t.Parallel()
	root := initRepository(t)
	repo, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "f[1].txt", "one\n")
	first := commitAll(t, root, "first")
	writeFile(t, root, "other.txt", "x\n")
	commitAll(t, root, "other")
	writeFile(t, root, "f[1].txt", "two\n")
	second := commitAll(t, root, "second")

	got, err := repo.PathChanges(second, "f[1].txt", 5)
	if err != nil || strings.Join(got, ",") != second+","+first {
		t.Fatalf("PathChanges() = %v, %v, want [%s %s]", got, err, second, first)
	}
	if got, err := repo.PathChanges(second, "f[1].txt", 1); err != nil || len(got) != 1 || got[0] != second {
		t.Fatalf("PathChanges(limit 1) = %v, %v", got, err)
	}
	if got, err := repo.PathChanges(second, "f[1].txt", 0); err != nil || got != nil {
		t.Fatalf("PathChanges(limit 0) = %v, %v", got, err)
	}
	if _, err := repo.PathChanges("HEAD", "f[1].txt", 1); err == nil {
		t.Fatal("PathChanges accepted a revision that is not an object ID")
	}
	if _, err := repo.PathChanges(second, "../outside", 1); err == nil {
		t.Fatal("PathChanges accepted a path outside the repository")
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
