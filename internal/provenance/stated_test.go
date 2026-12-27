package provenance

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
	"github.com/amichne/attributed/internal/trailer"
)

// statedAuthors names one attribution per letter, so a test writes the
// attribution of a file as one letter per line.
var statedAuthors = map[byte]model.Attribution{
	'h': {Author: model.AuthorHuman, Identity: "ada"},
	'a': {Author: model.AuthorAI, Agent: "claude", Model: "m", Session: "s"},
	'm': {Author: model.AuthorHuman, Identity: "mallory"},
	'-': {Author: model.AuthorUntracked},
}

func statedRanges(letters string) []model.Range {
	var ranges []model.Range
	for index := range letters {
		if last := len(ranges) - 1; last >= 0 && letters[index] == letters[index-1] {
			ranges[last].End++
			continue
		}
		ranges = append(ranges, model.Range{Start: index + 1, End: index + 1, Attribution: statedAuthors[letters[index]]})
	}
	return ranges
}

// backfilledLetters returns the note on commit as letters per path, or nil
// without a note.
func backfilledLetters(t *testing.T, repo *gitcmd.Repo, commit string) map[string]string {
	t.Helper()
	if _, found, err := repo.ReadNote(commit); err != nil {
		t.Fatal(err)
	} else if !found {
		return nil
	}
	letters := map[string]string{}
	for path, file := range backfilledFiles(t, repo, commit) {
		letters[path] = ""
		for _, value := range file.Ranges {
			for letter, author := range statedAuthors {
				if value.Attribution == author {
					letters[path] += strings.Repeat(string(letter), value.End-value.Start+1)
				}
			}
		}
	}
	return letters
}

func statingMessage(t *testing.T, subject string, note model.Note, limit int) string {
	t.Helper()
	block, _, err := trailer.Encode(note, limit)
	if err != nil {
		t.Fatal(err)
	}
	return subject + "\n\nCo-Authored-By: A <a@example.invalid>\n" + block
}

// statingCommit commits the index with a message that attributes files.
func statingCommit(t *testing.T, root, subject string, files map[string]string) string {
	t.Helper()
	git(t, root, "add", "-A")
	note := model.Note{Version: model.NoteVersion, Files: map[string]model.NoteFile{}}
	for path, letters := range files {
		note.Files[path] = model.NoteFile{
			Blob:   strings.TrimSpace(git(t, root, "rev-parse", ":"+path)),
			Ranges: statedRanges(letters),
		}
	}
	return commit(t, root, statingMessage(t, subject, note, 4096))
}

// forgeSquash merges branch into main the way GitHub does with the setting
// that keeps commit messages.
func forgeSquash(t *testing.T, root, branch string) string {
	t.Helper()
	var message strings.Builder
	message.WriteString("squashed (#1)\n")
	for _, id := range strings.Fields(git(t, root, "rev-list", "--reverse", "main.."+branch)) {
		message.WriteString("\n* " + strings.TrimSpace(git(t, root, "show", "-s", "--format=%B", id)) + "\n")
	}
	git(t, root, "switch", "-q", "main")
	git(t, root, "merge", "-q", "--squash", branch)
	return commit(t, root, message.String())
}

const base = "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\n"

// Every repository here has no note at all: the attribution comes only from
// commit messages.
func TestBackfillNotesReadsCommitMessages(t *testing.T) {
	t.Parallel()
	type want map[string]map[string]string
	for name, scenario := range map[string]func(t *testing.T, root string) (string, want){
		"plain commits": func(t *testing.T, root string) (string, want) {
			write(t, root, "file.txt", base+"ai\n")
			first := statingCommit(t, root, "one", map[string]string{"file.txt": "hhhhhhhha"})
			write(t, root, "file.txt", base+"ai\nmore\n")
			second := statingCommit(t, root, "two", map[string]string{"file.txt": "hhhhhhhhah"})
			return second, want{
				first:  {"file.txt": "hhhhhhhha"},
				second: {"file.txt": "hhhhhhhhah"},
			}
		},
		"squash of commits that change one file": func(t *testing.T, root string) (string, want) {
			git(t, root, "switch", "-q", "-c", "feature")
			write(t, root, "file.txt", "zero\n"+base)
			statingCommit(t, root, "one", map[string]string{"file.txt": "ahhhhhhhh"})
			write(t, root, "file.txt", "zero\n"+base+"nine\n")
			statingCommit(t, root, "two", map[string]string{"file.txt": "ahhhhhhhhh"})
			write(t, root, "file.txt", "zero\n"+base+"nine\nten\n")
			write(t, root, "new.txt", "new\n")
			statingCommit(t, root, "three", map[string]string{"file.txt": "ahhhhhhhhha", "new.txt": "a"})
			squash := forgeSquash(t, root, "feature")
			return squash, want{squash: {"file.txt": "ahhhhhhhhha", "new.txt": "a"}}
		},
		"squash after main changed the file": func(t *testing.T, root string) (string, want) {
			git(t, root, "switch", "-q", "-c", "feature")
			write(t, root, "file.txt", base+"ai\n")
			statingCommit(t, root, "one", map[string]string{"file.txt": "hhhhhhhha"})
			git(t, root, "switch", "-q", "main")
			write(t, root, "file.txt", "main\n"+base)
			moved := statingCommit(t, root, "main moves", map[string]string{"file.txt": "ahhhhhhhh"})
			squash := forgeSquash(t, root, "feature")
			return squash, want{
				moved:  {"file.txt": "ahhhhhhhh"},
				squash: {"file.txt": "ahhhhhhhha"},
			}
		},
		"squash after main renamed the file": func(t *testing.T, root string) (string, want) {
			git(t, root, "switch", "-q", "-c", "feature")
			write(t, root, "file.txt", base+"ai\n")
			statingCommit(t, root, "one", map[string]string{"file.txt": "hhhhhhhha"})
			git(t, root, "switch", "-q", "main")
			git(t, root, "mv", "file.txt", "renamed.txt")
			statingCommit(t, root, "main renames", map[string]string{"renamed.txt": "hhhhhhhh"})
			squash := forgeSquash(t, root, "feature")
			return squash, want{squash: {"renamed.txt": "hhhhhhhha"}}
		},
		"rebase merge after main changed the file": func(t *testing.T, root string) (string, want) {
			git(t, root, "switch", "-q", "-c", "feature")
			write(t, root, "file.txt", base+"ai\n")
			statingCommit(t, root, "one", map[string]string{"file.txt": "hhhhhhhha"})
			write(t, root, "file.txt", base+"ai\nmore\n")
			statingCommit(t, root, "two", map[string]string{"file.txt": "hhhhhhhhaa"})
			git(t, root, "switch", "-q", "main")
			write(t, root, "file.txt", "main\n"+base)
			statingCommit(t, root, "main moves", map[string]string{"file.txt": "hhhhhhhhh"})
			git(t, root, "rebase", "-q", "main", "feature")
			tip := strings.TrimSpace(git(t, root, "rev-parse", "feature"))
			return tip, want{
				strings.TrimSpace(git(t, root, "rev-parse", "feature~")): {"file.txt": "hhhhhhhhha"},
				tip: {"file.txt": "hhhhhhhhhaa"},
			}
		},
		"fixup without a statement of its own": func(t *testing.T, root string) (string, want) {
			write(t, root, "file.txt", base+"ai\n")
			write(t, root, "kept.txt", "kept\n")
			stating := statingCommit(t, root, "one", map[string]string{"file.txt": "hhhhhhhha", "kept.txt": "a"})
			message := git(t, root, "show", "-s", "--format=%B", stating)
			write(t, root, "file.txt", base+"changed later\n")
			git(t, root, "add", "-A")
			git(t, root, "commit", "-q", "--amend", "-m", message)
			fixed := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
			return fixed, want{fixed: {"file.txt": "hhhhhhhh-", "kept.txt": "a"}}
		},
		"ranges left out for size": func(t *testing.T, root string) (string, want) {
			write(t, root, "file.txt", base+"ai\n")
			write(t, root, "new.txt", "new\n")
			git(t, root, "add", "-A")
			files := map[string]model.NoteFile{}
			for path, letters := range map[string]string{"file.txt": "hhhhhhhha", "new.txt": "a"} {
				files[path] = model.NoteFile{
					Blob:   strings.TrimSpace(git(t, root, "rev-parse", ":"+path)),
					Ranges: statedRanges(letters),
				}
			}
			note := model.Note{Version: model.NoteVersion, Files: files}
			whole, _, err := trailer.Encode(note, 4096)
			if err != nil {
				t.Fatal(err)
			}
			limited := commit(t, root, statingMessage(t, "large", note, len(whole)-1))
			return limited, want{limited: {"file.txt": "hhhhhhhh-", "new.txt": "a"}}
		},
		"false author for unchanged lines": func(t *testing.T, root string) (string, want) {
			write(t, root, "file.txt", base+"mine\n")
			forged := statingCommit(t, root, "one", map[string]string{"file.txt": "mmmmmmmmm"})
			return forged, want{forged: {"file.txt": "hhhhhhhhm"}}
		},
		"ranges that do not fit the content": func(t *testing.T, root string) (string, want) {
			write(t, root, "file.txt", base+"mine\n")
			forged := statingCommit(t, root, "one", map[string]string{"file.txt": "mm"})
			return forged, want{forged: {"file.txt": "hhhhhhhh-"}}
		},
		"file the message does not name": func(t *testing.T, root string) (string, want) {
			write(t, root, "file.txt", base+"ai\n")
			write(t, root, "other.txt", "other\n")
			partial := statingCommit(t, root, "one", map[string]string{"file.txt": "hhhhhhhha"})
			return partial, want{partial: nil}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := testRepo(t)
			write(t, root, "file.txt", base)
			first := statingCommit(t, root, "base", map[string]string{"file.txt": "hhhhhhhh"})
			tip, want := scenario(t, root)
			repo, err := gitcmd.Discover(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := BackfillNotes(repo, tip); err != nil {
				t.Fatal(err)
			}
			want[first] = map[string]string{"file.txt": "hhhhhhhh"}
			for id, files := range want {
				if got := backfilledLetters(t, repo, id); !reflect.DeepEqual(got, files) {
					t.Errorf("note on %s = %v, want %v", git(t, root, "show", "-s", "--format=%s", id), got, files)
				}
			}
		})
	}
}

// A note is evidence from a clone with push access, so it decides before the
// message of the commit does.
func TestBackfillNotesPrefersNotesToTheMessage(t *testing.T) {
	t.Parallel()
	root := testRepo(t)
	write(t, root, "file.txt", "a\nb\n")
	git(t, root, "add", "-A")
	file := model.NoteFile{
		Blob:   strings.TrimSpace(git(t, root, "rev-parse", ":file.txt")),
		Ranges: statedRanges("ha"),
	}
	data, err := notes.Encode(model.Note{Version: model.NoteVersion, Files: map[string]model.NoteFile{"file.txt": file}})
	if err != nil {
		t.Fatal(err)
	}
	noted := commit(t, root, "noted")
	git(t, root, "notes", "--ref="+attributionNotesRef, "add", "-m", string(data), noted)
	git(t, root, "switch", "-q", "--orphan", "other")
	write(t, root, "file.txt", "a\nb\n")
	stating := statingCommit(t, root, "stating", map[string]string{"file.txt": "mm"})
	repo, err := gitcmd.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BackfillNotes(repo, stating); err != nil {
		t.Fatal(err)
	}
	if got := backfilledLetters(t, repo, stating)["file.txt"]; got != "ha" {
		t.Fatalf("note = %q, want the attribution of the existing note", got)
	}
}

// A commit from before the first note resolves from its message, and the
// later commits that build on it resolve from the note it gets.
func TestUnnotedFirstParentsKeepsOldCommitsThatStateAttribution(t *testing.T) {
	t.Parallel()
	root := testRepo(t)
	month := time.Now().Add(-30 * 24 * time.Hour)
	write(t, root, "file.txt", "one\n")
	commitAtTime(t, root, "legacy", month)
	write(t, root, "file.txt", "one\ntwo\n")
	git(t, root, "add", "-A")
	stating := commitAtTime(t, root, statingMessage(t, "stating", model.Note{
		Version: model.NoteVersion,
		Files: map[string]model.NoteFile{"file.txt": {
			Blob:   strings.TrimSpace(git(t, root, "rev-parse", ":file.txt")),
			Ranges: statedRanges("-a"),
		}},
	}, 4096), month.Add(time.Hour))
	write(t, root, "file.txt", "one\ntwo\nthree\n")
	tip := commitAtTime(t, root, "later", month.Add(2*time.Hour))
	git(t, root, "notes", "--ref="+attributionNotesRef, "add", "-m", "note", strings.TrimSpace(git(t, root, "rev-parse", "HEAD^{tree}")))
	repo, err := gitcmd.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	commits, err := unnotedFirstParents(repo, tip)
	if err != nil || len(commits) != 2 || commits[0].commit != stating || commits[1].commit != tip {
		t.Fatalf("unnotedFirstParents() = %+v, %v; want %s and %s", commits, err, stating, tip)
	}
}

// The remote holds no notes at all, because every clone so far could push
// only branches. The first clone that can push notes shares what the commit
// messages state.
func TestFetchNotesPublishesWhatCommitMessagesState(t *testing.T) {
	t.Parallel()
	author := testRepo(t)
	write(t, author, "file.txt", base)
	statingCommit(t, author, "base", map[string]string{"file.txt": "hhhhhhhh"})
	remote := filepath.Join(t.TempDir(), "remote.git")
	git(t, author, "init", "-q", "--bare", "-b", "main", remote)
	git(t, author, "remote", "add", "origin", remote)
	git(t, author, "switch", "-q", "-c", "feature")
	write(t, author, "file.txt", base+"ai\n")
	statingCommit(t, author, "feature", map[string]string{"file.txt": "hhhhhhhha"})
	squash := forgeSquash(t, author, "feature")
	git(t, author, "push", "-q", "origin", "main")
	clone := filepath.Join(t.TempDir(), "clone")
	git(t, author, "clone", "-q", remote, clone)
	git(t, clone, "config", "user.name", "Clone User")
	git(t, clone, "config", "user.email", "clone@example.invalid")
	repo, err := gitcmd.Discover(clone)
	if err != nil {
		t.Fatal(err)
	}

	result, err := FetchNotes(repo, FetchNotesOptions{IfMissing: true, Now: time.Now()})
	if err != nil || len(result.Backfill.Commits) != 2 || !result.Pushed {
		t.Fatalf("FetchNotes() = %+v, %v; want two pushed notes", result, err)
	}
	if got := backfilledLetters(t, repo, squash)["file.txt"]; got != "hhhhhhhha" {
		t.Fatalf("squash note = %q", got)
	}
	if got, want := git(t, remote, "rev-parse", attributionNotesRef), git(t, clone, "rev-parse", attributionNotesRef); got != want {
		t.Fatalf("remote notes = %q, want %q", got, want)
	}
}
