package app

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amichne/attributed/internal/preset"
)

// fakeTerminal records raw-mode switches without touching a terminal.
type fakeTerminal struct {
	fail     bool
	raw      int
	restored int
}

func (terminal *fakeTerminal) MakeRaw() (func() error, error) {
	if terminal.fail {
		return nil, errors.New("no raw mode")
	}
	terminal.raw++
	return func() error {
		terminal.restored++
		return nil
	}, nil
}

func setupRun(root, input string, interactive bool, terminal RawTerminal, args ...string) (int, string, string, error) {
	var stdout, stderr bytes.Buffer
	env := &Env{
		Stdin:       strings.NewReader(input),
		Stdout:      &stdout,
		Stderr:      &stderr,
		Dir:         root,
		Interactive: interactive,
		Terminal:    terminal,
	}
	code, err := Run(append([]string{"setup"}, args...), env)
	return code, stdout.String(), stderr.String(), err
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

func assertInstalled(t *testing.T, root string, want ...string) {
	t.Helper()
	for name, path := range projectHookFiles(root) {
		_, err := os.Stat(path)
		if installed := err == nil; installed != slices.Contains(want, name) {
			t.Errorf("%s installed = %t, want %t (%s)", name, installed, !installed, path)
		}
	}
}

func TestSetupWithoutTerminalInstallsEveryHook(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	code, stdout, stderr, err := setupRun(root, "", false, nil)
	if code != ExitSuccess || err != nil || stderr != "" ||
		!strings.Contains(stdout, "attribution notes will be pushed automatically") {
		t.Fatalf("setup = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	assertInstalled(t, root, "claude", "droid", "codex", "copilot", "devin", "git")
}

func TestSetupYesSkipsPromptsOnTerminal(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	terminal := &fakeTerminal{}
	code, stdout, stderr, err := setupRun(root, "", true, terminal,
		"--yes", "--agent", "codex", "--local-notes")
	if code != ExitSuccess || err != nil || stderr != "" ||
		strings.Contains(stdout, "pushed automatically") || terminal.raw != 0 {
		t.Fatalf("setup --yes = %d, %q, %q, %v, raw %d", code, stdout, stderr, err, terminal.raw)
	}
	assertInstalled(t, root, "codex", "git")
}

func TestSetupSelectorTogglesHooks(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	terminal := &fakeTerminal{}
	// Down to Factory Droid and toggle it off, down twice with j to
	// GitHub Copilot and toggle it off, accept; keep project scope; keep
	// notes shared; install.
	input := "\x1b[B \x1bOBj \r\r\ry"
	code, stdout, stderr, err := setupRun(root, input, true, terminal)
	if code != ExitSuccess || err != nil {
		t.Fatalf("setup = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	if terminal.raw != 1 || terminal.restored != 1 {
		t.Fatalf("raw mode set %d and restored %d times", terminal.raw, terminal.restored)
	}
	for _, want := range []string{
		"Hooks to install: Claude Code, Codex, Devin, Git (commit attribution, note sharing)",
		"Agent hook scope: This project",
		"Push attribution notes with your commits? [Y/n] yes",
		"Same setup without prompts: git attributed setup --yes --agent claude,codex,devin",
		ansiShowCursor,
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stdout, "\x1b") {
		t.Errorf("stdout carries terminal control: %q", stdout)
	}
	assertInstalled(t, root, "claude", "codex", "devin", "git")
}

func TestSetupSelectorStartsFromFlags(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	// Select none, move up from Claude Code around to Codex, select it,
	// accept, keep project scope, install. Without Git there is no note
	// question.
	input := "nkkkk \r\ry"
	code, stdout, stderr, err := setupRun(root, input, true, &fakeTerminal{}, "--git=false", "--agent", "claude")
	if code != ExitSuccess || err != nil {
		t.Fatalf("setup = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	if !strings.Contains(stderr, "Hooks to install: Codex\n") ||
		strings.Contains(stderr, "Push attribution notes") ||
		!strings.Contains(stderr, "--agent codex --git=false") {
		t.Fatalf("stderr = %q", stderr)
	}
	assertInstalled(t, root, "codex")
}

func TestSetupSelectorRequiresAHook(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	input := "n\ra\r\rny"
	code, _, stderr, err := setupRun(root, input, true, &fakeTerminal{})
	if code != ExitSuccess || err != nil || !strings.Contains(stderr, "Select at least one hook.") ||
		!strings.Contains(stderr, "--local-notes") {
		t.Fatalf("setup = %d, %q, %v", code, stderr, err)
	}
	assertInstalled(t, root, "claude", "droid", "codex", "copilot", "devin", "git")
}

func TestSetupSelectorCancels(t *testing.T) {
	t.Parallel()
	for name, input := range map[string]string{
		"q":            "q",
		"ctrl-c":       "\x03",
		"end of input": "\x1b[Z",
		"decline":      "\r\r\rn",
		"scope cancel": "\rq",
		"notes cancel": "\r\r\x04",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := appRepo(t)
			terminal := &fakeTerminal{}
			code, stdout, stderr, err := setupRun(root, input, true, terminal)
			if code != ExitFailure || !errors.Is(err, errSetupCanceled) || stdout != "" ||
				!strings.Contains(stderr, "setup canceled; nothing changed") {
				t.Fatalf("setup = %d, %q, %q, %v", code, stdout, stderr, err)
			}
			if terminal.restored != terminal.raw {
				t.Fatalf("raw mode set %d and restored %d times", terminal.raw, terminal.restored)
			}
			assertInstalled(t, root)
		})
	}
}

func TestSetupAsksLineByLineWithoutRawMode(t *testing.T) {
	t.Parallel()
	for name, terminal := range map[string]RawTerminal{
		"no raw control":   nil,
		"raw mode refused": &fakeTerminal{fail: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := appRepo(t)
			input := "seven\n9\n2, 4\n\nuser?\n1\nmaybe\nn\nyes\n"
			code, stdout, stderr, err := setupRun(root, input, true, terminal)
			if code != ExitSuccess || err != nil {
				t.Fatalf("setup = %d, %q, %q, %v", code, stdout, stderr, err)
			}
			for _, want := range []string{
				"Type numbers from 1 to 6",
				"  2 [ ] Factory Droid",
				"Type a number from 1 to 2.",
				"Type y or n.",
				"--agent claude,codex,devin --local-notes",
			} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, stderr)
				}
			}
			if strings.Contains(stderr, "\x1b") {
				t.Errorf("line prompts carry terminal control: %q", stderr)
			}
			assertInstalled(t, root, "claude", "codex", "devin", "git")
		})
	}
}

func TestSetupLinePromptSelectsAllAndNone(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	// Accept none, then all agents without Git at user scope, and decline
	// at the end, so nothing touches HOME.
	input := "none\n\nall\n6\n\n2\nN\n"
	code, stdout, stderr, err := setupRun(root, input, true, nil)
	if code != ExitFailure || !errors.Is(err, errSetupCanceled) ||
		!strings.Contains(stderr, "Select at least one hook.") ||
		!strings.Contains(stderr, "--agent all --git=false --user") {
		t.Fatalf("setup = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	if strings.Contains(stderr, "Push attribution notes") {
		t.Fatalf("asked about notes without Git hooks: %q", stderr)
	}
	assertInstalled(t, root)
}

func TestSetupLinePromptCancelsAtEndOfInput(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	code, _, stderr, err := setupRun(root, "\n", true, nil)
	if code != ExitFailure || !errors.Is(err, errSetupCanceled) {
		t.Fatalf("setup = %d, %q, %v", code, stderr, err)
	}
	assertInstalled(t, root)
}

func TestSetupUsageErrors(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"conflicting scope":         {"--user", "--project"},
		"unknown agent":             {"--agent", "cursor"},
		"nothing selected":          {"--agent", "none", "--git=false"},
		"local notes without git":   {"--git=false", "--local-notes"},
		"workflow with local notes": {"--workflow", "--local-notes"},
		"workflow without git":      {"--workflow", "--git=false"},
		"positional argument":       {"now"},
		"unknown flag":              {"--template"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr, err := setupRun(t.TempDir(), "", true, &fakeTerminal{}, args...)
			if code != ExitUsage || err == nil || stdout != "" ||
				!strings.Contains(stderr, "Usage: git-attributed setup") {
				t.Fatalf("setup %v = %d, %q, %q, %v", args, code, stdout, stderr, err)
			}
		})
	}
}

func TestSetupHelpAndInstallFailure(t *testing.T) {
	t.Parallel()
	code, stdout, _, err := setupRun(t.TempDir(), "", false, nil, "--help")
	if code != ExitSuccess || err != nil || !strings.Contains(stdout, "does not look at your system") {
		t.Fatalf("setup --help = %d, %q, %v", code, stdout, err)
	}
	code, _, stderr, err := setupRun(t.TempDir(), "", false, nil)
	if code != ExitFailure || err == nil || !strings.HasPrefix(stderr, "git-attributed setup: ") {
		t.Fatalf("setup outside a repository = %d, %q, %v", code, stderr, err)
	}
}

func TestHookChoicesCoverEveryAgent(t *testing.T) {
	t.Parallel()
	choices := hookChoices()
	if len(choices) != len(preset.Agents)+1 || choices[len(choices)-1].value != gitHookValue {
		t.Fatalf("choices = %v", choices)
	}
	labels := map[string]bool{}
	for i, agent := range preset.Agents {
		if choices[i].value != agent || choices[i].label == agent || labels[choices[i].label] {
			t.Fatalf("choice %d = %+v for agent %q", i, choices[i], agent)
		}
		labels[choices[i].label] = true
	}
}

func TestReadKeyIgnoresUnknownSequences(t *testing.T) {
	t.Parallel()
	in := bufio.NewReader(strings.NewReader("\x1b[C\x1bxz\x1b["))
	for _, want := range []keyKind{keyOther, keyOther, keyOther, keyOther, keyCancel} {
		key, err := readKey(in)
		if err != nil || key.kind != want {
			t.Fatalf("readKey = %+v, %v, want %v", key, err, want)
		}
	}
}
