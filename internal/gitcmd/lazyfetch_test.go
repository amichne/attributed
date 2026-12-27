package gitcmd

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A file nobody touched for longer than the window yields only the
// versions inside it, instead of a walk back to the file's creation.
func TestPathHistoryReadsOnlyItsWindow(t *testing.T) {
	t.Parallel()
	root := initRepository(t)
	repo, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "old.txt", "one\n")
	commitAll(t, root, "create")
	for index := range 5 {
		writeFile(t, root, "other.txt", strconv.Itoa(index)+"\n")
		commitAll(t, root, "other")
	}
	writeFile(t, root, "old.txt", "one\ntwo\n")
	changed := commitAll(t, root, "change")

	got, err := repo.pathHistory(changed, "old.txt", 5, 3)
	if want := []PathVersion{{Commit: changed, Path: "old.txt"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("pathHistory() inside a window of 3 = %+v, %v, want %+v", got, err, want)
	}
	got, err = repo.pathHistory(changed, "old.txt", 5, 100)
	if err != nil || len(got) != 2 || !got[1].Added {
		t.Fatalf("pathHistory() with a window past the root = %+v, %v, want the change and the creation", got, err)
	}
}

// In a treeless clone, AvoidLazyFetch turns a read of a tree that was
// never downloaded into ErrObjectNotLocal and downloads nothing.
func TestAvoidLazyFetchReadsOnlyLocalObjects(t *testing.T) {
	t.Parallel()
	origin := initRepository(t)
	writeFile(t, origin, "dir/file.txt", "one\n")
	old := commitAll(t, origin, "old")
	writeFile(t, origin, "dir/file.txt", "two\n")
	commitAll(t, origin, "new")
	runGit(t, origin, "config", "uploadpack.allowFilter", "true")
	clone := filepath.Join(t.TempDir(), "clone")
	runGit(t, origin, "clone", "-q", "--filter=tree:0", "file://"+origin, clone)
	repo, err := Discover(clone)
	if err != nil {
		t.Fatal(err)
	}
	if major, minor, err := repo.Version(); err != nil || major < 2 || (major == 2 && minor < 44) {
		t.Skipf("Git %d.%d has no GIT_NO_LAZY_FETCH", major, minor)
	}
	before := objectCount(t, clone)

	restore := repo.AvoidLazyFetch()
	_, err = repo.Changes(old, "")
	restore()
	if !errors.Is(err, ErrObjectNotLocal) {
		t.Fatalf("Changes() of a missing tree = %v, want ErrObjectNotLocal", err)
	}
	var commandErr *CommandError
	if !errors.As(err, &commandErr) || commandErr.ExitCode != 128 {
		t.Fatalf("Changes() error = %#v, want a CommandError with exit code 128", err)
	}
	if after := objectCount(t, clone); after != before {
		t.Fatalf("objects after the read = %d, want %d", after, before)
	}
	if repo.localOnly {
		t.Fatal("restore left lazy fetching off")
	}
}

// A failed read in a complete clone stays an ordinary error.
func TestAvoidLazyFetchKeepsErrorsOutsidePartialClones(t *testing.T) {
	t.Parallel()
	root := initRepository(t)
	writeFile(t, root, "file.txt", "one\n")
	existing := commitAll(t, root, "one")
	repo, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.AvoidLazyFetch()()
	_, err = repo.Changes(strings.Repeat("1", len(existing)), "")
	if err == nil || errors.Is(err, ErrObjectNotLocal) {
		t.Fatalf("Changes() of a missing commit = %v, want an error other than ErrObjectNotLocal", err)
	}
}

func TestNotesStartAndFirstParentTexts(t *testing.T) {
	t.Parallel()
	root := initRepository(t)
	repo, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "file.txt", "one\n")
	month := time.Now().Add(-30 * 24 * time.Hour).Truncate(time.Second)
	first := commitAt(t, root, "first", month)
	writeFile(t, root, "file.txt", "two\n")
	second := commitAll(t, root, "second")

	if _, found, err := repo.NotesStart(); err != nil || found {
		t.Fatalf("NotesStart() without notes = %t, %v", found, err)
	}
	before := time.Now().Add(-time.Minute)
	runGit(t, root, "notes", "--ref="+attributedNotesRef, "add", "-m", "note", second)
	start, found, err := repo.NotesStart()
	if err != nil || !found || start.Before(before) {
		t.Fatalf("NotesStart() = %s, %t, %v; want a time after %s", start, found, err, before)
	}

	empty := strings.TrimSpace(runGit(t, root, "commit-tree", "-p", second, "-m", "", second+"^{tree}"))
	texts, err := repo.FirstParentTexts(empty, 10)
	if err != nil || len(texts) != 3 || texts[0].Commit != empty || strings.TrimSpace(texts[0].Message) != "" ||
		texts[1].Commit != second || texts[1].Message != "second\n" ||
		texts[2].Commit != first || !texts[2].Time.Equal(month) {
		t.Fatalf("FirstParentTexts() = %+v, %v", texts, err)
	}
	if texts, err := repo.FirstParentTexts(second, 1); err != nil || len(texts) != 1 {
		t.Fatalf("FirstParentTexts() with limit 1 = %+v, %v", texts, err)
	}
}

func commitAt(t *testing.T, root, message string, when time.Time) string {
	t.Helper()
	runGit(t, root, "add", "-A")
	command := exec.Command("git", "commit", "-q", "-m", message)
	command.Dir = root
	date := when.Format(time.RFC3339)
	command.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_DATE="+date,
		"GIT_COMMITTER_DATE="+date,
	)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	return strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
}

func objectCount(t *testing.T, root string) int {
	t.Helper()
	total := 0
	for _, line := range strings.Split(runGit(t, root, "count-objects", "-v"), "\n") {
		name, value, _ := strings.Cut(line, ": ")
		if name == "count" || name == "in-pack" {
			count, err := strconv.Atoi(value)
			if err != nil {
				t.Fatal(err)
			}
			total += count
		}
	}
	return total
}
