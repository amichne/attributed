package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/ledgercmd"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
)

func TestHistory(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("config", "user.name", "Ada Test")
	git("config", "user.email", "ada@example.invalid")
	repo, err := gitcmd.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	read := func(o ledgercmd.Options) []entry {
		t.Helper()
		rows, err := history(repo, o)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	o := ledgercmd.Options{Limit: 10, Filter: "all"}
	if rows := read(o); len(rows) != 0 {
		t.Fatalf("unborn: %v", rows)
	}
	path := "unit α.txt"
	commit := func(contents, msg string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "-A")
		git("commit", "-m", msg)
	}
	writeNote := func(ranges ...model.Range) {
		t.Helper()
		data, err := notes.Encode(model.Note{Version: model.NoteVersion, Files: map[string]model.NoteFile{
			path: {Blob: git("rev-parse", "HEAD:"+path), Ranges: ranges},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.WriteNote(git("rev-parse", "HEAD"), data); err != nil {
			t.Fatal(err)
		}
	}
	human := model.Attribution{Author: model.AuthorHuman}
	ai := model.Attribution{Author: model.AuthorAI, Agent: "codex", Model: "example"}
	commit("one\ntwo\nthree\n", "root commit")
	writeNote(model.Range{Start: 1, End: 3, Attribution: human})
	commit("one\n++ b/decoy\nthree\nfour\nfive\nsix\n", "mixed\x1b[2J")
	writeNote(
		model.Range{Start: 1, End: 2, Attribution: ai},
		model.Range{Start: 3, End: 4, Attribution: human},
		model.Range{Start: 5, End: 5, Attribution: model.Attribution{Author: model.AuthorHumanOverride, Agent: "codex", Model: "example"}},
		model.Range{Start: 6, End: 6, Attribution: model.Attribution{Author: model.AuthorUntracked}},
	)
	mixed := git("rev-parse", "HEAD")
	git("mv", path, "moved file")
	path = "moved file"
	git("commit", "-m", "move only")
	writeNote(model.Range{Start: 1, End: 6, Attribution: ai})
	commit("seven\n", "bad note")
	git("notes", "--ref=attributed", "add", "-m", "invalid")
	commit("eight\n", "missing note")
	rows := read(o)
	if len(rows) != 5 || rows[0].problem != "no note" || rows[1].problem != "invalid note" || rows[2].attributed() || rows[4].human != 3 {
		t.Fatalf("history: %+v", rows)
	}
	e := rows[3]
	if e.ID != mixed || strings.Contains(e.Subject, "\x1b") || e.ai != 1 || e.human != 2 || e.untracked != 1 || e.overrides != 1 ||
		e.sources[source{"codex", "example"}] != (counts{1, 1}) {
		t.Fatalf("mixed commit: %+v", e)
	}
	if s := summarize(rows); s != (summary{5, 2, 1, 5, 1}) {
		t.Fatalf("summary: %+v", s)
	}
	if rows := read(ledgercmd.Options{Limit: 2}); len(rows) != 2 || rows[1].problem != "invalid note" {
		t.Fatalf("limited history: %+v", rows)
	}
	if rows := read(ledgercmd.Options{Commit: "HEAD~3"}); len(rows) != 1 || rows[0].ID != mixed {
		t.Fatalf("specific revision: %+v", rows)
	}
	if _, err := history(repo, ledgercmd.Options{Commit: "no-such-revision"}); err == nil {
		t.Fatal("unknown revision succeeded")
	}
	var out bytes.Buffer
	o.Filter, o.Author, o.Search, o.Harness, o.Model = "attributed", "aDa", "MiXeD", "CODEX", "exam"
	if err := plain(&out, rows, o); err != nil || !strings.Contains(out.String(), "2/5 attributed (40%)") ||
		!strings.Contains(out.String(), "1 shown") || !strings.Contains(out.String(), mixed[:8]) || strings.ContainsAny(out.String(), "\x1b\r") {
		t.Fatalf("filtered output: %q %v", out.String(), err)
	}
}

func TestTallyAndSourceFilters(t *testing.T) {
	e := entry{}
	var ranges []model.Range
	for i, a := range []model.Attribution{
		{Author: model.AuthorAI, Agent: "a", Model: "one"},
		{Author: model.AuthorAI, Agent: "b", Model: "one"},
		{Author: model.AuthorAI, Agent: "a", Model: "two"},
		{Author: model.AuthorHumanOverride, Agent: "b", Model: "one"},
	} {
		ranges = append(ranges, model.Range{Start: i + 1, End: i + 1, Attribution: a})
	}
	note := model.Note{Files: map[string]model.NoteFile{"file": {Blob: "blob", Ranges: ranges}}}
	e.tally(note, []gitcmd.Addition{{Path: "file", Blob: "blob", Start: 1, Count: 4}, {Path: "missing", Start: 1, Count: 3}})
	if e.untracked != 3 || e.ai != 3 || e.human != 1 || e.overrides != 1 || !e.matches(ledgercmd.Options{Search: "two"}) ||
		e.matches(ledgercmd.Options{Harness: "b", Model: "two"}) || e.matches(ledgercmd.Options{Filter: "unattributed"}) {
		t.Fatalf("counts or filter: %+v", e)
	}
	if got := fmt.Sprint(e.groups(true)); got != "[{one {2 1}} {two {1 0}}]" {
		t.Errorf("models: %s", got)
	}
	if got := fmt.Sprint(e.groups(false)); got != "[{a {2 0}} {b {1 1}}]" {
		t.Errorf("harnesses: %s", got)
	}
	e = entry{}
	e.tally(note, []gitcmd.Addition{{Path: "file", Blob: "other", Start: 1, Count: 1}})
	if e.attributed() || e.problem != "stale note" {
		t.Fatalf("wrong blob: %+v", e)
	}
}
