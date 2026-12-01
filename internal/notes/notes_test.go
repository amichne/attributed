package notes

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/model"
)

func TestEncodeDecode(t *testing.T) {
	t.Parallel()
	note := model.Note{
		Version: model.NoteVersion,
		Files: map[string]model.NoteFile{
			"b.go": {Blob: "bbbb", Ranges: []model.Range{{
				Start: 1, End: 1,
				Attribution: model.Attribution{Author: model.AuthorHuman},
			}}},
			"a.go": {Blob: "aaaa"},
		},
		Sessions: map[string]model.NoteSession{
			"droid::session-1": {
				Agent: "droid", Model: "model",
				FirstTS: "2026-01-02T03:04:05Z", LastTS: "2026-01-02T03:04:06Z",
				Added: 2, Deleted: 1, Accepted: 1, Overridden: 1,
			},
		},
	}
	first, err := Encode(note)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Encode(note)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) || !strings.HasSuffix(string(first), "\n") {
		t.Fatalf("encoding is not canonical: %q and %q", first, second)
	}
	if strings.Index(string(first), `"a.go"`) > strings.Index(string(first), `"b.go"`) {
		t.Fatalf("map keys are not sorted: %s", first)
	}
	got, err := Decode(first)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != note.Version || len(got.Files) != 2 || len(got.Sessions) != 1 {
		t.Fatalf("Decode() = %+v", got)
	}
}

func TestUpgradeBylineGoldenVersions(t *testing.T) {
	t.Parallel()
	for _, version := range []int{1, 2, 3} {
		data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("note-v%d.json", version)))
		if err != nil {
			t.Fatalf("read v%d fixture: %v", version, err)
		}
		if _, err := Decode(data); err == nil ||
			!strings.Contains(err.Error(), "import --format byline") {
			t.Fatalf("Decode(v%d) error = %v, want an import hint", version, err)
		}
		note, err := UpgradeByline(data)
		if err != nil {
			t.Fatalf("UpgradeByline(v%d) = %v", version, err)
		}
		if note.Version != model.NoteVersion || len(note.Files) != 1 || note.Sessions == nil {
			t.Fatalf("UpgradeByline(v%d) = %+v", version, note)
		}
		file, ok := note.Files["src/example.go"]
		if !ok || len(file.Ranges) == 0 || file.Ranges[0].Author != model.AuthorAI {
			t.Fatalf("UpgradeByline(v%d) files = %+v", version, note.Files)
		}
		if version >= 2 && note.Sessions["droid::session-1"].Accepted != 1 {
			t.Fatalf("UpgradeByline(v%d) sessions = %+v", version, note.Sessions)
		}
		encoded, err := Encode(note)
		if err != nil {
			t.Fatalf("Encode(upgraded v%d) = %v", version, err)
		}
		if _, err := Decode(encoded); err != nil {
			t.Fatalf("Decode(upgraded v%d) = %v", version, err)
		}
	}
}

func TestUpgradeBylineRejectsUnknownVersion(t *testing.T) {
	t.Parallel()
	if _, err := UpgradeByline([]byte(`{"version":5,"files":{},"sessions":{}}`)); err == nil ||
		!strings.Contains(err.Error(), "unsupported git-byline note version 5") {
		t.Fatalf("UpgradeByline(v5) error = %v", err)
	}
}

func TestSessionKeysIncludeAgent(t *testing.T) {
	t.Parallel()
	note := model.Note{
		Version: model.NoteVersion,
		Sessions: map[string]model.NoteSession{
			model.NoteSessionKey("droid", "shared"):  {Agent: "droid", Model: "model-a"},
			model.NoteSessionKey("claude", "shared"): {Agent: "claude", Model: "model-b"},
		},
	}
	data, err := Encode(note)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sessions) != 2 ||
		got.Sessions[model.NoteSessionKey("droid", "shared")].Model != "model-a" ||
		got.Sessions[model.NoteSessionKey("claude", "shared")].Model != "model-b" {
		t.Fatalf("session keys = %+v", got.Sessions)
	}
}

func TestEncodeCurrentVersionGolden(t *testing.T) {
	t.Parallel()
	path := filepath.Join("testdata", "note-v4.json")
	fixture, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	note, err := Decode(fixture)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := Encode(note)
	if err != nil {
		t.Fatal(err)
	}
	var compactFixture bytes.Buffer
	if err := json.Compact(&compactFixture, fixture); err != nil {
		t.Fatal(err)
	}
	compactFixture.WriteByte('\n')
	if string(encoded) != compactFixture.String() {
		t.Fatalf("Encode() differs from %s:\n%s", path, encoded)
	}
}

func TestUpgradeBylineOlderVersionsCarryNoIdentity(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"note-v1.json", "note-v2.json"} {
		name := name
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fixture, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			note, err := UpgradeByline(fixture)
			if err != nil {
				t.Fatal(err)
			}
			for path, file := range note.Files {
				for _, value := range file.Ranges {
					if value.Identity != "" {
						t.Fatalf("%s %s carries identity %q", name, path, value.Identity)
					}
				}
			}
		})
	}
}

func TestUpgradeBylineRejectsIdentityBeforeVersion3(t *testing.T) {
	t.Parallel()
	data := []byte(`{"version":2,"files":{"a.go":{"blob":"abcd1234",` +
		`"ranges":[{"start":1,"end":1,"author":"human","identity":"john.doe"}]}},` +
		`"sessions":{}}`)
	if _, err := UpgradeByline(data); err == nil ||
		!strings.Contains(err.Error(), "requires version 3") {
		t.Fatalf("UpgradeByline(v2 with identity) error = %v", err)
	}
}

func TestDecodeRejectsNonIntegerTokenCounts(t *testing.T) {
	t.Parallel()
	for _, value := range []string{`-1`, `1.5`, `"120"`, `{}`} {
		value := value
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			data := []byte(`{"version":4,"files":{"a.go":{"blob":"abcd1234",` +
				`"ranges":[{"start":1,"end":1,"author":"ai","agent":"droid","model":"model","session":"s1"}]}},` +
				`"sessions":{"droid::s1":{"agent":"droid","model":"model","added":1,"deleted":0,"accepted":1,"overridden":0,` +
				`"tokens_in":` + value + `}}}`)
			if _, err := Decode(data); err == nil {
				t.Fatalf("Decode(tokens_in %s) succeeded", value)
			}
		})
	}
}

func TestUpgradeBylineRejectsUsageBeforeVersion4(t *testing.T) {
	t.Parallel()
	data := []byte(`{"version":3,"files":{"a.go":{"blob":"abcd1234",` +
		`"ranges":[{"start":1,"end":1,"author":"ai","agent":"droid","model":"model","session":"s1"}]}},` +
		`"sessions":{"droid::s1":{"agent":"droid","model":"model","added":1,"deleted":0,"accepted":1,"overridden":0,"tokens_in":120}}}`)
	if _, err := UpgradeByline(data); err == nil ||
		!strings.Contains(err.Error(), "requires version 4") {
		t.Fatalf("UpgradeByline(v3 with usage) error = %v", err)
	}
}

func TestUpgradeBylineRejectsExplicitZeroUsageBeforeVersion4(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"tokens_in", "tokens_out", "cache_read", "cache_write"} {
		field := field
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			data := []byte(`{"version":3,"files":{"a.go":{"blob":"abcd1234",` +
				`"ranges":[{"start":1,"end":1,"author":"ai","agent":"droid","model":"model","session":"s1"}]}},` +
				`"sessions":{"droid::s1":{"agent":"droid","model":"model","added":1,"deleted":0,"accepted":1,"overridden":0,"` +
				field + `":0}}}`)
			if _, err := UpgradeByline(data); err == nil ||
				!strings.Contains(err.Error(), "requires version 4") {
				t.Fatalf("UpgradeByline(v3 with explicit zero %s) error = %v", field, err)
			}
		})
	}
}

// TestDecodeDropsVersion4TokenCounts reads a git-byline version 4 note with
// token counts. The counts are accepted and dropped, so encoding the note
// yields the golden note without them.
func TestDecodeDropsVersion4TokenCounts(t *testing.T) {
	t.Parallel()
	data := []byte(`{"version":4,"files":{"src/example.go":{"blob":"abcd1234","ranges":[` +
		`{"start":1,"end":1,"author":"ai","agent":"droid","model":"model","session":"session-1","ts":"2026-01-02T03:04:05Z"},` +
		`{"start":2,"end":2,"author":"human","identity":"john.doe"},` +
		`{"start":3,"end":3,"author":"human-override","identity":"john.doe","agent":"droid","model":"model","session":"session-1","ts":"2026-01-02T03:04:05Z"}]}},` +
		`"sessions":{"droid::session-1":{"agent":"droid","model":"model",` +
		`"first_ts":"2026-01-02T03:04:05Z","last_ts":"2026-01-02T03:04:05Z",` +
		`"added":1,"deleted":0,"accepted":1,"overridden":0,` +
		`"tokens_in":120,"tokens_out":34,"cache_read":56,"cache_write":78}}}`)
	note, err := Decode(data)
	if err != nil {
		t.Fatalf("Decode(v4 with token counts) error = %v", err)
	}
	encoded, err := Encode(note)
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile(filepath.Join("testdata", "note-v4.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden bytes.Buffer
	if err := json.Compact(&golden, fixture); err != nil {
		t.Fatal(err)
	}
	golden.WriteByte('\n')
	if string(encoded) != golden.String() {
		t.Fatalf("Encode() = %s, want %s", encoded, golden.String())
	}
}

func TestDecodeNoteWireErrors(t *testing.T) {
	t.Parallel()
	valid := `{"version":2,"files":{},"sessions":{}}`
	tests := []struct {
		name    string
		data    string
		version int
		want    string
	}{
		{
			name:    "multiple JSON values",
			data:    valid + ` {}`,
			version: 2,
			want:    "multiple JSON values",
		},
		{
			name:    "invalid tail",
			data:    valid + ` {`,
			version: 2,
			want:    "decode note tail",
		},
		{
			name:    "version changed",
			data:    valid,
			version: 3,
			want:    "note version changed",
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if _, err := decodeNoteWire([]byte(test.data), test.version); err == nil ||
				!strings.Contains(err.Error(), test.want) {
				t.Fatalf("decodeNoteWire() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestUpgradeBylineV2Sessions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		data string
		err  bool
	}{
		{
			name: "unknown field",
			data: `{"version":2,"files":{},"sessions":{"droid::session-1":{"agent":"droid","model":"model","first_ts":"2026-01-02T03:04:05Z","last_ts":"2026-01-02T03:04:05Z","added":1,"deleted":0,"accepted":1,"overridden":0,"extra":true}}}`,
			err:  true,
		},
		{
			name: "wrong field type",
			data: `{"version":2,"files":{},"sessions":{"droid::session-1":{"agent":"droid","model":"model","first_ts":"2026-01-02T03:04:05Z","last_ts":"2026-01-02T03:04:05Z","added":"one","deleted":0,"accepted":1,"overridden":0}}}`,
			err:  true,
		},
		{
			name: "null session",
			data: `{"version":2,"files":{},"sessions":{"droid::session-1":null}}`,
			err:  true,
		},
		{
			name: "invalid session shape",
			data: `{"version":2,"files":{},"sessions":{"droid::session-1":[]}}`,
			err:  true,
		},
		{
			name: "valid session",
			data: `{"version":2,"files":{},"sessions":{"droid::session-1":{"agent":"droid","model":"model","first_ts":"2026-01-02T03:04:05Z","last_ts":"2026-01-02T03:04:05Z","added":1,"deleted":0,"accepted":1,"overridden":0}}}`,
		},
		{
			name: "negative counter",
			data: `{"version":2,"files":{},"sessions":{"droid::session-1":{"agent":"droid","model":"model","first_ts":"2026-01-02T03:04:05Z","last_ts":"2026-01-02T03:04:05Z","added":-1,"deleted":0,"accepted":1,"overridden":0}}}`,
			err:  true,
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			_, err := UpgradeByline([]byte(test.data))
			if (err != nil) != test.err {
				t.Fatalf("UpgradeByline() error = %v, want error: %t", err, test.err)
			}
		})
	}
}

func TestEncodeDecodeErrors(t *testing.T) {
	t.Parallel()
	if _, err := Encode(model.Note{Version: 9}); err == nil {
		t.Fatal("Encode accepted unknown version")
	}
	if _, err := Encode(model.Note{
		Version: model.NoteVersion,
		Files:   map[string]model.NoteFile{"file": {Blob: "bad"}},
	}); err == nil {
		t.Fatal("Encode accepted an invalid file")
	}
	for _, data := range []string{
		`{`,
		`{"version":9}`,
		`{"version":1,"unknown":true}`,
		`{"version":2,"sessions":[]}`,
		`{"version":2,"files":{},"sessions":{"droid::":{"agent":"droid","model":"","first_ts":"","last_ts":"","added":0,"deleted":0,"accepted":0,"overridden":0}}}`,
		`{"version":1,"files":{"file":{"blob":"bad"}}}`,
		"{\"version\":1,\"files\":{\"bad\\npath\":{\"blob\":\"abcd\"}}}",
		`{"version":1,"files":{"file":{"blob":"abcd","ranges":[{"start":2,"end":2,"author":"human"}]}}}`,
		"{\"version\":1}\n{}",
	} {
		if _, err := Decode([]byte(data)); err == nil {
			t.Fatalf("Decode accepted %q", data)
		}
	}
}

func TestCheckFileCount(t *testing.T) {
	t.Parallel()
	data := []byte(`{"version":1,"files":{"a":{"blob":"aaaa"},"b":{"blob":"bbbb"}}}`)
	if err := CheckFileCount(data, 2); err != nil {
		t.Fatal(err)
	}
	if err := CheckFileCount(data, 1); err == nil {
		t.Fatal("CheckFileCount accepted too many files")
	}
	for _, data := range [][]byte{
		[]byte(`[]`),
		[]byte(`{"files":[]}`),
		[]byte(`{"files":{"a":`),
	} {
		if err := CheckFileCount(data, 2); err == nil {
			t.Fatalf("CheckFileCount accepted %s", data)
		}
	}
}

func TestNoteLimits(t *testing.T) {
	t.Parallel()
	files := make(map[string]model.NoteFile, MaxFiles+1)
	var encoded strings.Builder
	encoded.WriteString(`{"version":1,"files":{`)
	for index := 0; index <= MaxFiles; index++ {
		path := fmt.Sprintf("file-%03d", index)
		files[path] = model.NoteFile{Blob: "aaaa"}
		if index > 0 {
			encoded.WriteByte(',')
		}
		fmt.Fprintf(&encoded, "%q:{\"blob\":\"aaaa\"}", path)
	}
	encoded.WriteString("}}")
	if _, err := Encode(model.Note{Version: model.NoteVersion, Files: files}); err == nil {
		t.Fatal("Encode accepted too many files")
	}
	if _, err := Decode([]byte(encoded.String())); err == nil {
		t.Fatal("Decode accepted too many files")
	}
	largePath := strings.Repeat("a", MaxEncodedBytes)
	if _, err := Encode(model.Note{
		Version: model.NoteVersion,
		Files:   map[string]model.NoteFile{largePath: {Blob: "aaaa"}},
	}); err == nil {
		t.Fatal("Encode accepted an oversized note")
	}
	if _, err := Decode(make([]byte, MaxEncodedBytes+1)); err == nil {
		t.Fatal("Decode accepted an oversized note")
	}
}

func TestFindFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	notesGit(t, root, "init", "-b", "main")
	notesGit(t, root, "config", "user.name", "Test User")
	notesGit(t, root, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	notesGit(t, root, "add", "file")
	notesGit(t, root, "commit", "-m", "one")
	head := strings.TrimSpace(notesGit(t, root, "rev-parse", "HEAD"))
	repo, err := gitcmd.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	blob, _, err := repo.BlobID(head, "file")
	if err != nil {
		t.Fatal(err)
	}
	if _, found, warnings, err := FindFile(repo, "", "file", blob); err != nil || found || len(warnings) != 0 {
		t.Fatalf("FindFile(empty) = %t, %v, %v", found, warnings, err)
	}
	if _, found, _, err := FindFile(repo, head, "file", blob); err != nil || found {
		t.Fatalf("FindFile(no note) = %t, %v", found, err)
	}
	data, err := Encode(model.Note{
		Version: model.NoteVersion,
		Files: map[string]model.NoteFile{
			"file": {
				Blob: blob,
				Ranges: []model.Range{{
					Start: 1, End: 1,
					Attribution: model.Attribution{Author: model.AuthorHuman},
				}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.WriteNote(head, data); err != nil {
		t.Fatal(err)
	}
	note, found, warnings, err := FindFile(repo, head, "file", blob)
	if err != nil || !found || len(warnings) != 0 || note.Files["file"].Blob != blob {
		t.Fatalf("FindFile(valid) = %+v, %t, %v, %v", note, found, warnings, err)
	}
	if _, found, warnings, err := FindFile(repo, head, "file", "aaaa"); err != nil || found || len(warnings) != 1 {
		t.Fatalf("FindFile(mismatch) = %t, %v, %v", found, warnings, err)
	}
}

// finderHistory builds four commits. The first two carry notes for a and
// b, the third carries an invalid note, and the fourth has none.
func finderHistory(t *testing.T) (*gitcmd.Repo, string, map[string]string) {
	t.Helper()
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	notesGit(t, root, "init", "-b", "main")
	notesGit(t, root, "config", "user.name", "Test User")
	notesGit(t, root, "config", "user.email", "test@example.invalid")
	var commits []string
	for index, name := range []string{"a", "b", "c", "d"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		notesGit(t, root, "add", name)
		notesGit(t, root, "commit", "-m", fmt.Sprintf("commit %d", index))
		commits = append(commits, strings.TrimSpace(notesGit(t, root, "rev-parse", "HEAD")))
	}
	repo, err := gitcmd.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	head := commits[3]
	blobs := map[string]string{}
	for _, name := range []string{"a", "b"} {
		blob, _, err := repo.BlobID(head, name)
		if err != nil {
			t.Fatal(err)
		}
		blobs[name] = blob
	}
	for commit, files := range map[string][]string{commits[0]: {"a"}, commits[1]: {"a", "b"}} {
		note := model.Note{Version: model.NoteVersion, Files: map[string]model.NoteFile{}}
		for _, name := range files {
			note.Files[name] = model.NoteFile{Blob: blobs[name], Ranges: []model.Range{{
				Start: 1, End: 1,
				Attribution: model.Attribution{Author: model.AuthorHuman},
			}}}
		}
		data, err := Encode(note)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.WriteNote(commit, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.WriteNote(commits[2], []byte(`{"version":9}`)); err != nil {
		t.Fatal(err)
	}
	return repo, head, blobs
}

func TestFinderWalksPastCommitsWithoutNotes(t *testing.T) {
	t.Parallel()
	repo, head, blobs := finderHistory(t)
	finder := NewFinder(repo)
	tests := []struct {
		path  string
		blob  string
		found bool
		warns int
	}{
		{path: "a", blob: blobs["a"], found: true, warns: 1},
		{path: "b", blob: blobs["b"], found: true, warns: 1},
		{path: "a", blob: blobs["b"], warns: 2},
		{path: "d", blob: blobs["a"], warns: 1},
	}
	for _, test := range tests {
		note, found, warnings, err := finder.Find(head, test.path, test.blob)
		if err != nil || found != test.found || len(warnings) != test.warns {
			t.Fatalf("Find(%s) = %t, %v, %v", test.path, found, warnings, err)
		}
		if test.found && len(note.Files) != 2 {
			t.Fatalf("Find(%s) returned a note from the wrong commit: %+v", test.path, note)
		}
		want, wantFound, wantWarnings, wantErr := FindFile(repo, head, test.path, test.blob)
		if found != wantFound || len(warnings) != len(wantWarnings) || (wantErr == nil) != (err == nil) ||
			len(note.Files) != len(want.Files) {
			t.Fatalf("Find(%s) differs from FindFile", test.path)
		}
	}
}

func TestFinderPastCacheBudgetReadsNotesAgain(t *testing.T) {
	t.Parallel()
	repo, head, blobs := finderHistory(t)
	cached := NewFinder(repo)
	uncached := NewFinder(repo)
	uncached.cacheBudget = 0
	for _, path := range []string{"a", "b", "a"} {
		want, wantFound, wantWarnings, wantErr := cached.Find(head, path, blobs[path])
		note, found, warnings, err := uncached.Find(head, path, blobs[path])
		if err != nil || wantErr != nil || found != wantFound || !found ||
			len(warnings) != len(wantWarnings) || len(note.Files) != len(want.Files) {
			t.Fatalf("Find(%s) past the budget = %t, %v, %v, want %t, %v, %v",
				path, found, warnings, err, wantFound, wantWarnings, wantErr)
		}
	}
	if len(cached.decoded) == 0 || len(uncached.decoded) != 0 {
		t.Fatalf("decoded notes kept = %d with budget, %d without", len(cached.decoded), len(uncached.decoded))
	}
}

func TestFinderReportsUnreadableNote(t *testing.T) {
	t.Parallel()
	repo, head, blobs := finderHistory(t)
	noted, err := repo.ListNotes()
	if err != nil {
		t.Fatal(err)
	}
	// The note list still names the newest note, but its blob is gone.
	invalid := noted[strings.TrimSpace(notesGit(t, repo.Root, "rev-parse", head+"~1"))]
	object := filepath.Join(repo.GitDir, "objects", invalid[:2], invalid[2:])
	if err := os.Remove(object); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := NewFinder(repo).Find(head, "a", blobs["a"]); err == nil {
		t.Fatal("Find accepted a note blob it could not read")
	}
}

// squashHistory builds what a clone sees after a forge squash-merged a pull
// request and nothing wrote a note for the squash commit. main has a noted
// base commit that adds f and a noted commit that adds g while the pull
// request was open. The pull request's noted commit changed f and added h.
// The pull request's commits are then deleted from the clone, as in a clone
// that never fetched the pull request branch, so only their notes remain.
func squashHistory(t *testing.T) (repo *gitcmd.Repo, squash string, pr model.Note) {
	t.Helper()
	history := newNotedHistory(t)
	human := model.Attribution{Author: model.AuthorHuman}
	ai := model.Attribution{Author: model.AuthorAI, Agent: "claude", Model: "squash-model", Session: "s1"}

	history.write("f", "base\n")
	base := history.commit("base")
	history.noteOn(base, map[string][]model.Range{"f": {{Start: 1, End: 1, Attribution: human}}})

	history.git("switch", "-q", "-c", "feature")
	history.write("f", "base\nai\n")
	history.write("h", "ai\n")
	feature := history.commit("feature")
	pr = history.noteOn(feature, map[string][]model.Range{
		"f": {{Start: 1, End: 1, Attribution: human}, {Start: 2, End: 2, Attribution: ai}},
		"h": {{Start: 1, End: 1, Attribution: ai}},
	})

	history.git("switch", "-q", "main")
	history.write("g", "main moved\n")
	moved := history.commit("main moved")
	history.noteOn(moved, map[string][]model.Range{"g": {{Start: 1, End: 1, Attribution: human}}})

	squash = history.squashAway("feature", feature)
	return history.repo, squash, pr
}

// notedHistory builds a repository commit by commit with hand-written
// notes.
type notedHistory struct {
	t    *testing.T
	root string
	repo *gitcmd.Repo
}

func newNotedHistory(t *testing.T) notedHistory {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notesGit(t, root, "init", "-b", "main")
	notesGit(t, root, "config", "user.name", "Test User")
	notesGit(t, root, "config", "user.email", "test@example.invalid")
	repo, err := gitcmd.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	return notedHistory{t: t, root: root, repo: repo}
}

func (history notedHistory) git(args ...string) string {
	history.t.Helper()
	return strings.TrimSpace(notesGit(history.t, history.root, args...))
}

func (history notedHistory) write(name, content string) {
	history.t.Helper()
	if err := os.WriteFile(filepath.Join(history.root, name), []byte(content), 0o600); err != nil {
		history.t.Fatal(err)
	}
	history.git("add", name)
}

func (history notedHistory) commit(message string) string {
	history.t.Helper()
	history.git("commit", "-q", "-m", message)
	return history.git("rev-parse", "HEAD")
}

func (history notedHistory) noteOn(commit string, files map[string][]model.Range) model.Note {
	history.t.Helper()
	note := model.Note{Version: model.NoteVersion, Files: map[string]model.NoteFile{}}
	for name, ranges := range files {
		blob, _, err := history.repo.BlobID(commit, name)
		if err != nil {
			history.t.Fatal(err)
		}
		note.Files[name] = model.NoteFile{Blob: blob, Ranges: ranges}
	}
	data, err := Encode(note)
	if err != nil {
		history.t.Fatal(err)
	}
	if err := history.repo.WriteNote(commit, data); err != nil {
		history.t.Fatal(err)
	}
	return note
}

// squashAway squash-merges branch into the current branch without a note,
// like a forge, then deletes branch and its commits so only their notes
// remain.
func (history notedHistory) squashAway(branch, tip string) string {
	history.t.Helper()
	history.git("merge", "-q", "--squash", branch)
	squash := history.commit(branch + " (#1)")
	history.git("branch", "-q", "-D", branch)
	history.git("reflog", "expire", "--expire=now", "--all")
	history.git("gc", "-q", "--prune=now")
	if _, err := history.repo.ResolveCommit(tip); err == nil {
		history.t.Fatalf("pull request commit %s survived gc", tip)
	}
	return squash
}

// driftHistory is squashHistory where main also changed f while the pull
// request was open, so the squash commit holds content no note recorded.
func driftHistory(t *testing.T) (history notedHistory, squash string, mainAI, prAI model.Attribution) {
	t.Helper()
	history = newNotedHistory(t)
	human := model.Attribution{Author: model.AuthorHuman}
	mainAI = model.Attribution{Author: model.AuthorAI, Agent: "claude", Model: "main-model", Session: "main"}
	prAI = model.Attribution{Author: model.AuthorAI, Agent: "codex", Model: "pr-model", Session: "pr"}

	history.write("f", "top\nhuman base\n")
	base := history.commit("base")
	history.noteOn(base, map[string][]model.Range{"f": {{Start: 1, End: 2, Attribution: human}}})

	history.git("switch", "-q", "-c", "feature")
	history.write("f", "top\nhuman base\npr line\n")
	feature := history.commit("feature")
	history.noteOn(feature, map[string][]model.Range{
		"f": {{Start: 1, End: 2, Attribution: human}, {Start: 3, End: 3, Attribution: prAI}},
	})

	history.git("switch", "-q", "main")
	history.write("f", "main top\nhuman base\n")
	moved := history.commit("main moved")
	history.noteOn(moved, map[string][]model.Range{
		"f": {{Start: 1, End: 1, Attribution: mainAI}, {Start: 2, End: 2, Attribution: human}},
	})

	squash = history.squashAway("feature", feature)
	return history, squash, mainAI, prAI
}

func TestFinderReconstructsSquashCommitThatMainAlsoChanged(t *testing.T) {
	t.Parallel()
	history, squash, mainAI, prAI := driftHistory(t)
	blob, _, err := history.repo.BlobID(squash, "f")
	if err != nil {
		t.Fatal(err)
	}
	note, found, warnings, err := NewFinder(history.repo).Find(squash, "f", blob)
	if err != nil || !found || len(warnings) != 0 {
		t.Fatalf("Find(f) = %t, %v, %v", found, warnings, err)
	}
	want := model.NoteFile{Blob: blob, Ranges: []model.Range{
		{Start: 1, End: 1, Attribution: mainAI},
		{Start: 2, End: 2, Attribution: model.Attribution{Author: model.AuthorHuman}},
		{Start: 3, End: 3, Attribution: prAI},
	}}
	if !reflect.DeepEqual(note.Files["f"], want) {
		t.Fatalf("Find(f) = %+v, want %+v", note.Files["f"], want)
	}
}

// renameHistory has main rename old.txt to new.txt, and edit its first line
// too when mainEdits is set, while a pull request appends a line to
// old.txt. The forge's squash commit holds new.txt, a path the pull
// request's note never recorded.
func renameHistory(t *testing.T, mainEdits bool) (history notedHistory, squash string, mainAI, prAI model.Attribution) {
	t.Helper()
	history = newNotedHistory(t)
	human := model.Attribution{Author: model.AuthorHuman}
	mainAI = model.Attribution{Author: model.AuthorAI, Agent: "claude", Model: "main-model", Session: "main"}
	prAI = model.Attribution{Author: model.AuthorAI, Agent: "codex", Model: "pr-model", Session: "pr"}
	lines := "one\ntwo\nthree\nfour\nfive\n"

	history.write("old.txt", lines)
	base := history.commit("base")
	history.noteOn(base, map[string][]model.Range{"old.txt": {{Start: 1, End: 5, Attribution: human}}})

	history.git("switch", "-q", "-c", "feature")
	history.write("old.txt", lines+"pr line\n")
	feature := history.commit("feature")
	history.noteOn(feature, map[string][]model.Range{
		"old.txt": {{Start: 1, End: 5, Attribution: human}, {Start: 6, End: 6, Attribution: prAI}},
	})

	history.git("switch", "-q", "main")
	history.git("mv", "old.txt", "new.txt")
	renamed := history.commit("rename")
	history.noteOn(renamed, map[string][]model.Range{"new.txt": {{Start: 1, End: 5, Attribution: human}}})
	if mainEdits {
		history.write("new.txt", "ONE\ntwo\nthree\nfour\nfive\n")
		edited := history.commit("main edits")
		history.noteOn(edited, map[string][]model.Range{
			"new.txt": {{Start: 1, End: 1, Attribution: mainAI}, {Start: 2, End: 5, Attribution: human}},
		})
	}

	squash = history.squashAway("feature", feature)
	return history, squash, mainAI, prAI
}

func TestFinderResolvesAFileMainRenamedUnderItsEarlierName(t *testing.T) {
	t.Parallel()
	history, squash, _, prAI := renameHistory(t, false)
	blob, _, err := history.repo.BlobID(squash, "new.txt")
	if err != nil {
		t.Fatal(err)
	}
	note, found, warnings, err := NewFinder(history.repo).Find(squash, "new.txt", blob)
	if err != nil || !found || len(warnings) != 0 {
		t.Fatalf("Find(new.txt) = %t, %v, %v", found, warnings, err)
	}
	want := model.NoteFile{Blob: blob, Ranges: []model.Range{
		{Start: 1, End: 5, Attribution: model.Attribution{Author: model.AuthorHuman}},
		{Start: 6, End: 6, Attribution: prAI},
	}}
	if !reflect.DeepEqual(note.Files["new.txt"], want) {
		t.Fatalf("Find(new.txt) = %+v, want %+v", note.Files["new.txt"], want)
	}
	// The same bytes at a path that was never old.txt stay unresolved.
	history.git("switch", "-q", "-c", "copy")
	history.write("copy.txt", "one\ntwo\nthree\nfour\nfive\npr line\n")
	copied := history.commit("copy")
	if _, found, _, err := NewFinder(history.repo).Find(copied, "copy.txt", blob); err != nil || found {
		t.Fatalf("Find(copy.txt) = %t, %v; a copy is not a rename", found, err)
	}
}

func TestFinderReconstructsAFileMainRenamedAndChanged(t *testing.T) {
	t.Parallel()
	history, squash, mainAI, prAI := renameHistory(t, true)
	blob, _, err := history.repo.BlobID(squash, "new.txt")
	if err != nil {
		t.Fatal(err)
	}
	note, found, warnings, err := NewFinder(history.repo).Find(squash, "new.txt", blob)
	if err != nil || !found || len(warnings) != 0 {
		t.Fatalf("Find(new.txt) = %t, %v, %v", found, warnings, err)
	}
	want := model.NoteFile{Blob: blob, Ranges: []model.Range{
		{Start: 1, End: 1, Attribution: mainAI},
		{Start: 2, End: 5, Attribution: model.Attribution{Author: model.AuthorHuman}},
		{Start: 6, End: 6, Attribution: prAI},
	}}
	if !reflect.DeepEqual(note.Files["new.txt"], want) {
		t.Fatalf("Find(new.txt) = %+v, want %+v", note.Files["new.txt"], want)
	}
}

func TestFinderReconstructsAFileThePullRequestRenamedWhileMainChangedIt(t *testing.T) {
	t.Parallel()
	history := newNotedHistory(t)
	human := model.Attribution{Author: model.AuthorHuman}
	mainAI := model.Attribution{Author: model.AuthorAI, Agent: "claude", Model: "main-model", Session: "main"}
	prAI := model.Attribution{Author: model.AuthorAI, Agent: "codex", Model: "pr-model", Session: "pr"}
	lines := "one\ntwo\nthree\nfour\nfive\n"
	history.write("old.txt", lines)
	base := history.commit("base")
	history.noteOn(base, map[string][]model.Range{"old.txt": {{Start: 1, End: 5, Attribution: human}}})
	history.git("switch", "-q", "-c", "feature")
	history.git("mv", "old.txt", "new.txt")
	history.write("new.txt", lines+"pr line\n")
	feature := history.commit("feature")
	history.noteOn(feature, map[string][]model.Range{
		"new.txt": {{Start: 1, End: 5, Attribution: human}, {Start: 6, End: 6, Attribution: prAI}},
	})
	history.git("switch", "-q", "main")
	history.write("old.txt", "ONE\ntwo\nthree\nfour\nfive\n")
	edited := history.commit("main edits")
	history.noteOn(edited, map[string][]model.Range{
		"old.txt": {{Start: 1, End: 1, Attribution: mainAI}, {Start: 2, End: 5, Attribution: human}},
	})
	squash := history.squashAway("feature", feature)

	blob, _, err := history.repo.BlobID(squash, "new.txt")
	if err != nil {
		t.Fatal(err)
	}
	note, found, warnings, err := NewFinder(history.repo).Find(squash, "new.txt", blob)
	if err != nil || !found || len(warnings) != 0 {
		t.Fatalf("Find(new.txt) = %t, %v, %v", found, warnings, err)
	}
	want := model.NoteFile{Blob: blob, Ranges: []model.Range{
		{Start: 1, End: 1, Attribution: mainAI},
		{Start: 2, End: 5, Attribution: human},
		{Start: 6, End: 6, Attribution: prAI},
	}}
	if !reflect.DeepEqual(note.Files["new.txt"], want) {
		t.Fatalf("Find(new.txt) = %+v, want %+v", note.Files["new.txt"], want)
	}
}

func TestFinderReconstructionMustMatchARecordedBlob(t *testing.T) {
	t.Parallel()
	history, squash, _, _ := driftHistory(t)
	// Without the pull request's note, the reconstructed pull request
	// content matches nothing, so nothing resolves.
	for commit := range must(history.repo.ListNotes()) {
		data, _, err := history.repo.ReadNote(commit)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "pr-model") {
			history.git("notes", "--ref=attributed", "remove", commit)
		}
	}
	blob, _, err := history.repo.BlobID(squash, "f")
	if err != nil {
		t.Fatal(err)
	}
	if _, found, warnings, err := NewFinder(history.repo).Find(squash, "f", blob); err != nil || found || len(warnings) != 1 {
		t.Fatalf("Find(f) without the pull request note = %t, %v, %v", found, warnings, err)
	}
}

func TestContentIndexIsReusedAcrossRuns(t *testing.T) {
	t.Parallel()
	repo, squash, _ := squashHistory(t)
	f, _, err := repo.BlobID(squash, "f")
	if err != nil {
		t.Fatal(err)
	}
	if _, found, _, err := NewFinder(repo).Find(squash, "f", f); err != nil || !found {
		t.Fatalf("first Find(f) = %t, %v", found, err)
	}
	indexPath := filepath.Join(repo.CommonDir, "attributed", contentIndexName)
	if _, err := os.Stat(indexPath); err != nil {
		t.Fatalf("no content index after a lookup by content: %v", err)
	}

	// A note on a dangling commit is read only to index it. A later run
	// with the saved index must not read it again, while a run that adds a
	// note reads only that one.
	stray := strings.TrimSpace(notesGit(t, repo.Root, "commit-tree", squash+"^{tree}", "-m", "stray"))
	if err := repo.WriteNote(stray, mustEncode(t, map[string]string{"z": f})); err != nil {
		t.Fatal(err)
	}
	indexing := NewFinder(repo)
	if _, found, _, err := indexing.Find(squash, "f", f); err != nil || !found {
		t.Fatalf("Find(f) after a new note = %t, %v", found, err)
	}
	if indexing.indexReads != 1 {
		t.Fatalf("indexing read %d notes, want only the new one", indexing.indexReads)
	}
	reusing := NewFinder(repo)
	if _, found, warnings, err := reusing.Find(squash, "f", f); err != nil || !found || len(warnings) != 0 {
		t.Fatalf("Find(f) with a saved index = %t, %v, %v", found, warnings, err)
	}
	if reusing.indexReads != 0 {
		t.Fatalf("a run with a saved index read %d notes again", reusing.indexReads)
	}
	if reusing.byContent[contentKey{path: "z", blob: f}] == nil {
		t.Fatal("the saved index lost the new note's file")
	}
}

func TestContentIndexCannotForgeAttribution(t *testing.T) {
	t.Parallel()
	repo, squash, pr := squashHistory(t)
	noted, err := repo.ListNotes()
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSpace(notesGit(t, repo.Root, "rev-list", "--max-parents=0", squash))
	h := pr.Files["h"].Blob
	// The saved index claims main's base note records f at h's blob, and
	// keeps an entry for a note no longer listed.
	gone := strings.Repeat("0", len(h))
	forged := contentIndex{Version: contentIndexVersion, Notes: map[string][]indexedFile{
		noted[base]: {{Path: "f", Blob: h}},
		gone:        {{Path: "f", Blob: h}},
	}}
	data, err := json.Marshal(forged)
	if err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(repo.CommonDir, "attributed", contentIndexName)
	if err := os.MkdirAll(filepath.Dir(indexPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, found, _, err := NewFinder(repo).Find(squash, "f", h); err != nil || found {
		t.Fatalf("Find(f) at a blob only the index claims = %t, %v", found, err)
	}
	saved, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), gone) {
		t.Fatal("the saved index kept an entry for a note no longer listed")
	}
}

func mustEncode(t *testing.T, files map[string]string) []byte {
	t.Helper()
	note := model.Note{Version: model.NoteVersion, Files: map[string]model.NoteFile{}}
	for path, blob := range files {
		note.Files[path] = model.NoteFile{Blob: blob, Ranges: []model.Range{{
			Start: 1, End: 1, Attribution: model.Attribution{Author: model.AuthorHuman},
		}}}
	}
	data, err := Encode(note)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func TestFinderResolvesSquashCommitByContent(t *testing.T) {
	t.Parallel()
	repo, squash, pr := squashHistory(t)
	finder := NewFinder(repo)
	for _, path := range []string{"f", "h"} {
		blob, _, err := repo.BlobID(squash, path)
		if err != nil {
			t.Fatal(err)
		}
		note, found, warnings, err := finder.Find(squash, path, blob)
		if err != nil || !found || len(warnings) != 0 {
			t.Fatalf("Find(%s) = %t, %v, %v", path, found, warnings, err)
		}
		if !reflect.DeepEqual(note.Files[path], pr.Files[path]) {
			t.Fatalf("Find(%s) = %+v, want the pull request's %+v", path, note.Files[path], pr.Files[path])
		}
	}
	// g never changed on the pull request, so main's own note still holds.
	blob, _, err := repo.BlobID(squash, "g")
	if err != nil {
		t.Fatal(err)
	}
	if note, found, _, err := finder.Find(squash, "g", blob); err != nil || !found || note.Files["g"].Ranges[0].Author != model.AuthorHuman {
		t.Fatalf("Find(g) = %+v, %t, %v", note, found, err)
	}
}

func TestFinderContentMatchNeedsTheSamePathAndBlob(t *testing.T) {
	t.Parallel()
	repo, squash, _ := squashHistory(t)
	h, _, err := repo.BlobID(squash, "h")
	if err != nil {
		t.Fatal(err)
	}
	finder := NewFinder(repo)
	// The pull request noted h's blob under h only.
	if _, found, _, err := finder.Find(squash, "elsewhere", h); err != nil || found {
		t.Fatalf("Find(elsewhere) = %t, %v", found, err)
	}
	// f exists on main with an earlier note, and no note has this blob for f.
	if _, found, warnings, err := finder.Find(squash, "f", h); err != nil || found || len(warnings) != 1 {
		t.Fatalf("Find(f, other blob) = %t, %v, %v", found, warnings, err)
	}
}

func TestFinderRefusesDisagreeingContentMatches(t *testing.T) {
	t.Parallel()
	repo, squash, pr := squashHistory(t)
	h := pr.Files["h"]
	// A second note claims the same content with a different author, as a
	// hand-written or forged note could.
	other := model.Note{Version: model.NoteVersion, Files: map[string]model.NoteFile{
		"h": {Blob: h.Blob, Ranges: []model.Range{{Start: 1, End: 1, Attribution: model.Attribution{Author: model.AuthorHuman}}}},
	}}
	data, err := Encode(other)
	if err != nil {
		t.Fatal(err)
	}
	// The note goes on a commit no branch reaches, like another pull
	// request's commit that was squashed away.
	stray := strings.TrimSpace(notesGit(t, repo.Root, "commit-tree", squash+"^{tree}", "-m", "stray"))
	if err := repo.WriteNote(stray, data); err != nil {
		t.Fatal(err)
	}
	if _, found, warnings, err := NewFinder(repo).Find(squash, "h", h.Blob); err != nil || found || len(warnings) != 1 {
		t.Fatalf("Find(h) with disagreeing notes = %t, %v, %v", found, warnings, err)
	}
	// A second note that agrees, as a local rebase's reprojected note does,
	// still resolves.
	agreeing := model.Note{Version: model.NoteVersion, Files: map[string]model.NoteFile{"h": h}}
	if data, err = Encode(agreeing); err != nil {
		t.Fatal(err)
	}
	if err := repo.WriteNoteRef("refs/notes/attributed", stray, data); err == nil {
		t.Fatal("WriteNoteRef replaced a different note")
	}
	twin := strings.TrimSpace(notesGit(t, repo.Root, "commit-tree", squash+"^{tree}", "-m", "twin"))
	if err := repo.WriteNote(twin, data); err != nil {
		t.Fatal(err)
	}
	notesGit(t, repo.Root, "notes", "--ref=attributed", "remove", stray)
	if _, found, warnings, err := NewFinder(repo).Find(squash, "h", h.Blob); err != nil || !found || len(warnings) != 0 {
		t.Fatalf("Find(h) with agreeing notes = %t, %v, %v", found, warnings, err)
	}
}

func notesGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = root
	command.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// TestDecodeRejectsTrailingData covers the strict-tail guard: a note
// followed by a second JSON value or by malformed data is rejected.
// The header stage already enforces single-value notes, so this pins
// the rejection at whichever layer fires first.
func TestDecodeRejectsTrailingData(t *testing.T) {
	t.Parallel()
	const validNote = `{"version":3,"files":{}}`
	cases := []struct {
		name string
		data string
	}{
		{name: "second JSON value", data: validNote + " " + validNote},
		{name: "malformed tail", data: validNote + " {bad"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Decode([]byte(tc.data))
			if err == nil {
				t.Fatalf("Decode(%s) = nil error, want rejection", tc.name)
			}
		})
	}
}
