package hooks

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The inventory and RemoveEverywhere look only at gitHookNames, so the list
// must name every hook file install writes.
func TestGitHookNamesMatchInstalledHooks(t *testing.T) {
	t.Parallel()
	root := hookRepo(t)
	if _, err := Install(root, Options{Agent: "none", Git: true}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(root, ".git", "hooks"))
	if err != nil {
		t.Fatal(err)
	}
	var installed []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".sample") {
			installed = append(installed, entry.Name())
		}
	}
	want := slices.Clone(gitHookNames[:])
	slices.Sort(want)
	if !slices.Equal(installed, want) {
		t.Fatalf("installed hooks = %v, gitHookNames = %v", installed, want)
	}
	changed, err := removeGitHooksAt(filepath.Join(root, ".git", "hooks"))
	if err != nil || len(changed) != len(want) {
		t.Fatalf("removeGitHooksAt = %v, %v", changed, err)
	}
	if present, err := gitHooksPresent(filepath.Join(root, ".git", "hooks")); err != nil || present {
		t.Fatalf("gitHooksPresent after removal = %t, %v", present, err)
	}
}
