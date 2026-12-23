package app

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/hooks"
)

func setupRun(root string, args ...string) (int, string, string, error) {
	return commandRun(root, append([]string{"setup"}, args...)...)
}

func commandRun(root string, args ...string) (int, string, string, error) {
	var stdout, stderr bytes.Buffer
	env := &Env{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Dir: root}
	code, err := Run(args, env)
	return code, stdout.String(), stderr.String(), err
}

// isolateUser points every user-level location setup writes, the agent
// configurations, the Git template, the hook ledger, and the global Git
// config, at a fresh home directory. It returns the home and the XDG config directory.
func isolateUser(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	xdg := filepath.Join(home, ".config")
	if err := os.MkdirAll(filepath.Join(xdg, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "git", "config"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("CODEX_HOME", "")
	t.Setenv("COPILOT_HOME", "")
	// t.Setenv restores the variable afterward; unset, Git falls back to
	// the global config under the fresh home.
	t.Setenv("GIT_CONFIG_GLOBAL", "")
	if err := os.Unsetenv("GIT_CONFIG_GLOBAL"); err != nil {
		t.Fatal(err)
	}
	return home, xdg
}

func projectHookFiles(root string) map[string]string {
	return map[string]string{
		"claude":  filepath.Join(root, ".claude", "settings.json"),
		"droid":   filepath.Join(root, ".factory", "hooks.json"),
		"codex":   filepath.Join(root, ".codex", "hooks.json"),
		"copilot": filepath.Join(root, ".github", "hooks", "git-attributed.json"),
		"devin":   filepath.Join(root, ".devin", "hooks.v1.json"),
		"git":     filepath.Join(root, ".git", "hooks", "post-commit"),
	}
}

func userHookFiles(t *testing.T, home, xdg string) map[string]string {
	t.Helper()
	template, err := hooks.ManagedTemplateDir()
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"claude":   filepath.Join(home, ".claude", "settings.json"),
		"droid":    filepath.Join(home, ".factory", "hooks.json"),
		"codex":    filepath.Join(home, ".codex", "hooks.json"),
		"copilot":  filepath.Join(home, ".copilot", "hooks", "git-attributed.json"),
		"devin":    filepath.Join(xdg, "devin", "config.json"),
		"template": filepath.Join(template, "hooks", "post-commit"),
	}
}

func assertFiles(t *testing.T, files map[string]string, want ...string) {
	t.Helper()
	for name, path := range files {
		_, err := os.Stat(path)
		if installed := err == nil; installed != slices.Contains(want, name) {
			t.Errorf("%s installed = %t, want %t (%s)", name, installed, !installed, path)
		}
	}
}

var everyAgent = []string{"claude", "droid", "codex", "copilot", "devin"}

func TestSetupDefaultsToEveryAgentForTheUser(t *testing.T) {
	home, xdg := isolateUser(t)
	root := appRepo(t)
	code, stdout, stderr, err := setupRun(root)
	if code != ExitSuccess || err != nil || stderr != "" {
		t.Fatalf("setup = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	for _, line := range []string{
		"updated global git config init.templateDir",
		"attribution notes will be pushed automatically",
		"open /hooks in Codex",
	} {
		if !strings.Contains(stdout, line) {
			t.Errorf("setup output %q lacks %q", stdout, line)
		}
	}
	assertFiles(t, userHookFiles(t, home, xdg), append(slices.Clone(everyAgent), "template")...)
	// Agent hooks stay out of the repository; its Git hooks are installed.
	assertFiles(t, projectHookFiles(root), "git")
	if values, err := gitcmd.GlobalConfigValues("init.templateDir"); err != nil || len(values) != 1 {
		t.Fatalf("init.templateDir = %q, %v, want one value", values, err)
	}

	code, stdout, _, err = setupRun(root, "--yes")
	if code != ExitSuccess || err != nil || strings.Contains(stdout, "updated ") ||
		!strings.Contains(stdout, "hooks already installed") || strings.Contains(stdout, "/hooks") {
		t.Fatalf("setup rerun = %d, %q, %v", code, stdout, err)
	}
}

func TestSetupOutsideARepositoryInstallsUserHooks(t *testing.T) {
	home, xdg := isolateUser(t)
	code, stdout, stderr, err := setupRun(t.TempDir(), "--agent", "claude", "--local-notes")
	if code != ExitSuccess || err != nil || stderr != "" || strings.Contains(stdout, "pushed automatically") {
		t.Fatalf("setup = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	assertFiles(t, userHookFiles(t, home, xdg), "claude", "template")
}

func TestUninstallRemovesWhatSetupInstalled(t *testing.T) {
	home, xdg := isolateUser(t)
	root := appRepo(t)
	if code, _, stderr, err := setupRun(root); code != ExitSuccess || err != nil {
		t.Fatalf("setup = %d, %q, %v", code, stderr, err)
	}
	code, stdout, stderr, err := commandRun(root, "uninstall")
	if code != ExitSuccess || err != nil || stderr != "" ||
		!strings.Contains(stdout, "removed global git config init.templateDir") {
		t.Fatalf("uninstall = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	// Copilot's file belongs to git-attributed alone, so uninstall deletes it.
	assertFiles(t, userHookFiles(t, home, xdg), "claude", "droid", "codex", "devin")
	assertFiles(t, projectHookFiles(root))
	code, stdout, _, err = commandRun(root, "uninstall")
	if code != ExitSuccess || err != nil || stdout != "no managed hooks found\n" {
		t.Fatalf("uninstall rerun = %d, %q, %v", code, stdout, err)
	}
	// Uninstall forgets what it removed.
	if hooks := listHooks(t, root); len(hooks) != 0 {
		t.Fatalf("ledger after uninstall = %v, want empty", hooks)
	}
}

func TestSetupProjectScope(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	code, stdout, stderr, err := setupRun(root, "--project")
	if code != ExitSuccess || err != nil || stderr != "" ||
		strings.Contains(stdout, "init.templateDir") {
		t.Fatalf("setup --project = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	assertFiles(t, projectHookFiles(root), append(slices.Clone(everyAgent), "git")...)

	other := appRepo(t)
	code, stdout, _, err = commandRun(other, "install-hooks", "--project", "--agent", "codex", "--local-notes")
	if code != ExitSuccess || err != nil || strings.Contains(stdout, "pushed automatically") {
		t.Fatalf("install-hooks --project = %d, %q, %v", code, stdout, err)
	}
	assertFiles(t, projectHookFiles(other), "codex", "git")
}

func TestSetupUsageErrors(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"conflicting scope":        {"--user", "--project"},
		"unknown agent":            {"--agent", "cursor"},
		"nothing selected":         {"--agent", "none", "--git=false"},
		"local notes without git":  {"--git=false", "--local-notes"},
		"branch notes without git": {"--git=false", "--notes-branch"},
		"two ways to share notes":  {"--local-notes", "--notes-branch"},
		"positional argument":      {"now"},
		"removed template flag":    {"--template"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr, err := setupRun(t.TempDir(), args...)
			if code != ExitUsage || err == nil || stdout != "" ||
				!strings.Contains(stderr, "Usage: git-attributed setup") {
				t.Fatalf("setup %v = %d, %q, %q, %v", args, code, stdout, stderr, err)
			}
		})
	}
}

func TestSetupHelp(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"setup", "install-hooks"} {
		code, stdout, _, err := commandRun(t.TempDir(), name, "--help")
		if code != ExitSuccess || err != nil || !strings.Contains(stdout, "for your user, with no prompts") {
			t.Fatalf("%s --help = %d, %q, %v", name, code, stdout, err)
		}
	}
}
