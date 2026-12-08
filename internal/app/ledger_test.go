package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amichne/attributed/internal/gitcmd"
)

func listHooks(t *testing.T, dir string) []hookJSON {
	t.Helper()
	code, stdout, stderr, err := commandRun(dir, "hooks", "--json")
	if code != ExitSuccess || err != nil {
		t.Fatalf("hooks --json = %d, %q, %v", code, stderr, err)
	}
	var output inventoryOutput
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("hooks --json output %q: %v", stdout, err)
	}
	return output.Hooks
}

// hookStates renders each hook as "state kind location" for comparison.
func hookStates(hooks []hookJSON) []string {
	var states []string
	for _, hook := range hooks {
		location := hook.Path
		if hook.Kind == "git-hooks" {
			location = hook.Repository
		}
		label := string(hook.Kind)
		if hook.Agent != "" {
			label += ":" + hook.Agent + ":" + string(hook.Scope)
		}
		states = append(states, string(hook.State)+" "+label+" "+location)
	}
	slices.Sort(states)
	return states
}

func assertHookStates(t *testing.T, hooks []hookJSON, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := hookStates(hooks); !slices.Equal(got, want) {
		t.Fatalf("hooks =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// templateRepo creates a repository the way a user would after setup:
// git init with the global configuration, so the template supplies its
// Git hooks. Nothing runs them.
func templateRepo(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("git", "init", "-q", root)
	// git init runs the template's reference-transaction hook.
	command.Env = append(os.Environ(), testHookHelper+"=1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "hooks", "post-commit")); err != nil {
		t.Fatalf("the template gave the new repository no hooks: %v", err)
	}
	return root
}

func TestLedgerTracksEveryInstallAndRemovesThemAll(t *testing.T) {
	home, xdg := isolateUser(t)
	user := userHookFiles(t, home, xdg)
	setupRoot := appRepo(t)
	if code, _, stderr, err := setupRun(setupRoot); code != ExitSuccess || err != nil {
		t.Fatalf("setup = %d, %q, %v", code, stderr, err)
	}
	projectRoot := appRepo(t)
	if code, _, stderr, err := setupRun(projectRoot, "--project", "--agent", "codex"); code != ExitSuccess || err != nil {
		t.Fatalf("setup --project = %d, %q, %v", code, stderr, err)
	}
	cloned := templateRepo(t)
	template := filepath.Dir(filepath.Dir(user["template"]))
	recorded := []string{
		"installed agent-hooks:claude:user " + user["claude"],
		"installed agent-hooks:codex:user " + user["codex"],
		"installed agent-hooks:copilot:user " + user["copilot"],
		"installed agent-hooks:devin:user " + user["devin"],
		"installed agent-hooks:droid:user " + user["droid"],
		"installed agent-hooks:codex:project " + filepath.Join(projectRoot, ".codex", "hooks.json"),
		"installed git-hooks " + setupRoot,
		"installed git-hooks " + projectRoot,
		"installed git-template " + template,
	}
	assertHookStates(t, listHooks(t, setupRoot), recorded...)

	// The template's repository is unknown until one of its Git hooks
	// runs; post-checkout runs at the end of git clone.
	zero := strings.Repeat("0", 40)
	_, _, _, _ = commandRun(cloned, "rewrite", "--mode", "post-checkout", "--hook-input", "stdin", zero, zero, "1")
	recorded = append(recorded, "installed git-hooks "+cloned)
	assertHookStates(t, listHooks(t, setupRoot), recorded...)
	// Registering again changes nothing.
	_, _, _, _ = commandRun(cloned, "rewrite", "--mode", "post-merge", "--hook-input", "stdin")
	assertHookStates(t, listHooks(t, setupRoot), recorded...)

	// A deleted repository stays recorded, as missing.
	if err := os.RemoveAll(projectRoot); err != nil {
		t.Fatal(err)
	}
	code, stdout, _, err := commandRun(setupRoot, "hooks")
	if code != ExitSuccess || err != nil || !strings.Contains(stdout, "missing    codex hooks, project") ||
		!strings.Contains(stdout, "uninstall --everywhere forgets them") {
		t.Fatalf("hooks = %d, %q, %v", code, stdout, err)
	}

	// One command removes every hook, from anywhere.
	code, stdout, stderr, err := commandRun(t.TempDir(), "uninstall", "--everywhere")
	if code != ExitSuccess || err != nil || stderr != "" {
		t.Fatalf("uninstall --everywhere = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	for _, line := range []string{
		"removed Git hooks: " + cloned,
		"forgot Git hooks, already gone: " + projectRoot,
		"removed global git config init.templateDir",
	} {
		if !strings.Contains(stdout, line) {
			t.Errorf("uninstall --everywhere output %q lacks %q", stdout, line)
		}
	}
	assertHookStates(t, listHooks(t, setupRoot))
	assertFiles(t, user, "claude", "droid", "codex", "devin")
	for _, root := range []string{setupRoot, cloned} {
		assertFiles(t, projectHookFiles(root))
	}
	if values, err := gitcmd.GlobalConfigValues("init.templateDir"); err != nil || len(values) != 0 {
		t.Fatalf("init.templateDir = %q, %v; want unset", values, err)
	}
	code, stdout, _, err = commandRun(setupRoot, "uninstall", "--everywhere")
	if code != ExitSuccess || err != nil || stdout != "no managed hooks found\n" {
		t.Fatalf("uninstall --everywhere rerun = %d, %q, %v", code, stdout, err)
	}
}

// Hooks installed before the ledger existed are found in the places setup
// writes, reported as untracked, and removed with the rest.
func TestHooksFindsUntrackedInstalls(t *testing.T) {
	home, xdg := isolateUser(t)
	user := userHookFiles(t, home, xdg)
	root := appRepo(t)
	if code, _, stderr, err := setupRun(root, "--agent", "claude"); code != ExitSuccess || err != nil {
		t.Fatalf("setup = %d, %q, %v", code, stderr, err)
	}
	if err := os.RemoveAll(os.Getenv("XDG_STATE_HOME")); err != nil {
		t.Fatal(err)
	}
	untracked := []string{
		"untracked agent-hooks:claude:user " + user["claude"],
		"untracked git-hooks " + root,
		"untracked git-template " + filepath.Dir(filepath.Dir(user["template"])),
	}
	assertHookStates(t, listHooks(t, root), untracked...)
	code, stdout, _, err := commandRun(root, "hooks")
	if code != ExitSuccess || err != nil || !strings.Contains(stdout, "git attributed setup records them") {
		t.Fatalf("hooks = %d, %q, %v", code, stdout, err)
	}
	// Setup adopts them.
	if code, _, stderr, err := setupRun(root, "--agent", "claude"); code != ExitSuccess || err != nil {
		t.Fatalf("setup rerun = %d, %q, %v", code, stderr, err)
	}
	for index := range untracked {
		untracked[index] = strings.Replace(untracked[index], "untracked", "installed", 1)
	}
	assertHookStates(t, listHooks(t, root), untracked...)

	if err := os.RemoveAll(os.Getenv("XDG_STATE_HOME")); err != nil {
		t.Fatal(err)
	}
	code, _, stderr, err := commandRun(root, "uninstall", "--everywhere")
	if code != ExitSuccess || err != nil {
		t.Fatalf("uninstall --everywhere = %d, %q, %v", code, stderr, err)
	}
	assertHookStates(t, listHooks(t, root))
	assertFiles(t, projectHookFiles(root))
}

func TestHooksWithNothingInstalled(t *testing.T) {
	isolateUser(t)
	code, stdout, _, err := commandRun(t.TempDir(), "hooks")
	if code != ExitSuccess || err != nil || !strings.HasSuffix(stdout, "no hooks installed\n") ||
		!strings.HasPrefix(stdout, "Hook ledger: ") {
		t.Fatalf("hooks = %d, %q, %v", code, stdout, err)
	}
}

func TestHooksAndEverywhereUsage(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"everywhere with an agent": {"uninstall", "--everywhere", "--agent", "claude"},
		"everywhere twice":         {"uninstall", "--everywhere", "--everywhere"},
		"hooks argument":           {"hooks", "now"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, _, stderr, err := commandRun(t.TempDir(), args...)
			if code != ExitUsage || err == nil || !strings.Contains(stderr, "Usage: git-attributed "+args[0]) {
				t.Fatalf("%v = %d, %q, %v", args, code, stderr, err)
			}
		})
	}
	for _, name := range []string{"hooks", "uninstall"} {
		code, stdout, _, err := commandRun(t.TempDir(), name, "--help")
		if code != ExitSuccess || err != nil || !strings.Contains(stdout, "--everywhere") {
			t.Fatalf("%s --help = %d, %q, %v", name, code, stdout, err)
		}
	}
}
