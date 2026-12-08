package ledger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func isolate(t *testing.T) string {
	t.Helper()
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	return filepath.Join(state, productName, fileName)
}

func TestRecordForgetAndRead(t *testing.T) {
	path := isolate(t)
	if entries, err := Read(); err != nil || len(entries) != 0 {
		t.Fatalf("Read before any record = %v, %v; want empty", entries, err)
	}
	user := Entry{Kind: AgentHooks, Agent: "claude", Scope: UserScope, Path: "/home/.claude/settings.json"}
	repo := Entry{Kind: GitHooks, Path: "/code/a/.git/hooks", Repository: "/code/a"}
	template := Entry{Kind: GitTemplate, Path: "/home/.config/git-attributed/templates"}
	if err := Record(repo, user, template); err != nil {
		t.Fatal(err)
	}
	entries, err := Read()
	if err != nil || len(entries) != 3 {
		t.Fatalf("Read = %v, %v; want three entries", entries, err)
	}
	// Sorted by kind, then path.
	if entries[0].Kind != AgentHooks || entries[1].Kind != GitHooks || entries[2].Kind != GitTemplate {
		t.Fatalf("entries out of order: %v", entries)
	}
	if entries[0].Recorded.IsZero() {
		t.Fatal("Record left the time unset")
	}

	// Recording the same place again replaces the entry but keeps when it
	// was first recorded, so the file does not change.
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	moved := repo
	moved.Recorded = time.Now().Add(time.Hour)
	if err := Record(moved); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("re-recording changed the ledger:\n%s\nwant\n%s (%v)", after, before, err)
	}

	if err := Forget(repo.Key(), Key{Kind: GitHooks, Path: "/never/recorded"}); err != nil {
		t.Fatal(err)
	}
	entries, err = Read()
	if err != nil || len(entries) != 2 {
		t.Fatalf("Read after Forget = %v, %v; want two entries", entries, err)
	}
	if err := Forget(user.Key(), template.Key()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `"entries": []`) {
		t.Fatalf("empty ledger = %q, %v", data, err)
	}
}

func TestRecordRejectsIncompleteEntries(t *testing.T) {
	isolate(t)
	for name, entry := range map[string]Entry{
		"relative path":                {Kind: GitTemplate, Path: "templates"},
		"agent without scope":          {Kind: AgentHooks, Agent: "claude", Path: "/a"},
		"project agent without a repo": {Kind: AgentHooks, Agent: "claude", Scope: ProjectScope, Path: "/a"},
		"git hooks without a repo":     {Kind: GitHooks, Path: "/a/.git/hooks"},
	} {
		if err := Record(entry); err == nil {
			t.Errorf("%s: Record(%v) succeeded", name, entry)
		}
	}
}

func TestReadRejectsUnknownContent(t *testing.T) {
	path := isolate(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"newer version": `{"version":2,"entries":[]}`,
		"unknown kind":  `{"version":1,"entries":[{"kind":"cron","path":"/a"}]}`,
		"unknown scope": `{"version":1,"entries":[{"kind":"agent-hooks","agent":"claude","scope":"team","path":"/a"}]}`,
		"not JSON":      `hooks`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(); err == nil {
			t.Errorf("%s: Read accepted %s", name, content)
		}
		// An update must not overwrite a ledger it cannot read.
		if err := Record(Entry{Kind: GitTemplate, Path: "/t"}); err == nil {
			t.Errorf("%s: Record replaced an unreadable ledger", name)
		}
	}
}

func TestPathFollowsXDGStateHome(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "relative")
	if _, err := Path(); err == nil {
		t.Fatal("Path accepted a relative XDG_STATE_HOME")
	}
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", home)
	path, err := Path()
	if err != nil || path != filepath.Join(home, ".local", "state", productName, fileName) {
		t.Fatalf("Path = %q, %v", path, err)
	}
}
