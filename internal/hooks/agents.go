package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/amichne/attributed/internal/preset"
)

// SelectAgents parses an --agent value: one agent, a comma-separated list,
// all, or none.
func SelectAgents(value string) ([]string, error) {
	switch value {
	case "all":
		return slices.Clone(preset.Agents), nil
	case "none":
		return nil, nil
	}
	var agents []string
	for _, name := range strings.Split(value, ",") {
		name = strings.TrimSpace(name)
		if !slices.Contains(preset.Agents, name) {
			return nil, fmt.Errorf("unsupported agent %q: use %s, all, or none", name, strings.Join(preset.Agents, ", "))
		}
		if !slices.Contains(agents, name) {
			agents = append(agents, name)
		}
	}
	return agents, nil
}

func selectedAgents(value string) []string {
	agents, err := SelectAgents(value)
	if err != nil {
		return nil
	}
	return agents
}

// agentFile is where and how one agent reads its hooks.
type agentFile struct {
	path string
	// nested puts the events under a top-level "hooks" key.
	nested bool
	// copilot uses Copilot's versioned format with flat entries.
	copilot bool
	// owned files belong to git-attributed alone and are removed when
	// uninstall leaves no hooks in them.
	owned bool
}

func agentConfigFile(root, agent string, user bool) (agentFile, error) {
	base := root
	if user {
		home, err := os.UserHomeDir()
		if err != nil {
			return agentFile{}, fmt.Errorf("resolve home directory: %w", err)
		}
		base = home
	}
	var path string
	switch agent {
	case "droid":
		path = filepath.Join(base, ".factory", "hooks.json")
	case "claude":
		path = filepath.Join(base, ".claude", "settings.json")
	case "codex":
		if user {
			base = homeOverride(base, "CODEX_HOME", ".codex")
		} else {
			base = filepath.Join(base, ".codex")
		}
		path = filepath.Join(base, "hooks.json")
	case "copilot":
		if user {
			base = filepath.Join(homeOverride(base, "COPILOT_HOME", ".copilot"), "hooks")
		} else {
			base = filepath.Join(base, ".github", "hooks")
		}
		path = filepath.Join(base, "git-attributed.json")
	case "devin":
		if user {
			config := filepath.Join(base, ".config")
			if xdg := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(xdg) {
				config = xdg
			}
			path = filepath.Join(config, "devin", "config.json")
			base = config
		} else {
			path = filepath.Join(base, ".devin", "hooks.v1.json")
		}
	default:
		return agentFile{}, fmt.Errorf("unsupported agent %q", agent)
	}
	if err := rejectSymlinkPath(base, filepath.Dir(path)); err != nil {
		return agentFile{}, err
	}
	return agentFileAt(path, agent, user)
}

// agentFileAt describes the hook file at path in the format agent reads
// at the given scope.
func agentFileAt(path, agent string, user bool) (agentFile, error) {
	switch agent {
	case "droid":
		return agentFile{path: path}, nil
	case "claude", "codex":
		return agentFile{path: path, nested: true}, nil
	case "copilot":
		return agentFile{path: path, nested: true, copilot: true, owned: true}, nil
	case "devin":
		// Devin's user config.json nests hooks; its project hooks.v1.json
		// holds the events at the top level.
		return agentFile{path: path, nested: user}, nil
	}
	return agentFile{}, fmt.Errorf("unsupported agent %q", agent)
}

// homeOverride returns the directory an agent's *_HOME variable names, or
// dir under home.
func homeOverride(home, variable, dir string) string {
	if value := os.Getenv(variable); filepath.IsAbs(value) {
		return value
	}
	return filepath.Join(home, dir)
}

// agentEvents names an agent's tool events and the tools its hooks match.
// An edit tool names the files it changes. Any other tool that can change
// files, such as a shell or an MCP tool, is captured by snapshotting the
// worktree before and after it runs.
type agentEvents struct {
	pre, post string
	// failure is the event the agent sends in place of post when a tool
	// call fails, or "" when it sends none.
	failure string
	// editMatchers match tools whose input names the files they change.
	editMatchers []string
	// windowMatchers match tools whose changes are found by comparing the
	// worktree before and after the call.
	windowMatchers []string
	// onFailure ends every hook command of the agent.
	onFailure failureStatus
}

// failureStatus is the shell clause that sets a hook's exit status when the
// checkpoint fails. The binary's own status must not reach the agent: 2
// blocks the tool call in most agents, and a usage error, a release that
// does not know the command line, and a damaged binary that the shell tries
// to run as a script all exit 2. The error on stderr stays.
type failureStatus string

const (
	// reportFailure exits 1, which these agents show without blocking.
	reportFailure failureStatus = " || exit 1"
	// allowDespiteFailure exits 0, because Copilot denies the tool call on
	// every other status.
	allowDespiteFailure failureStatus = " || exit 0"
	// reportFailureOutsideCopilot is for a hook file that Copilot also runs.
	// Copilot sets COPILOT_CLI for its hooks, and test fails without an
	// argument.
	reportFailureOutsideCopilot failureStatus = " || test ${COPILOT_CLI:+copilot} || exit 1"
)

// cutFailureStatus returns the command without its failure clause, or the
// command unchanged when an earlier release wrote it without one.
func cutFailureStatus(command string) string {
	// The longer clause ends like reportFailure, so it is cut first.
	for _, clause := range []failureStatus{reportFailureOutsideCopilot, reportFailure, allowDespiteFailure} {
		if inner, ok := strings.CutSuffix(command, string(clause)); ok {
			return inner
		}
	}
	return command
}

func eventsFor(agent string) agentEvents {
	switch agent {
	case "droid":
		return agentEvents{
			pre: "PreToolUse", post: "PostToolUse",
			editMatchers:   []string{"Edit|Create|ApplyPatch"},
			windowMatchers: []string{claudeShellMatcher},
			onFailure:      reportFailure,
		}
	case "claude":
		// A Bash command that exits non-zero ends in PostToolUseFailure, not
		// PostToolUse, after it may already have written files.
		return agentEvents{
			pre: "PreToolUse", post: "PostToolUse", failure: "PostToolUseFailure",
			editMatchers:   []string{"Write|Edit|MultiEdit", "NotebookEdit"},
			windowMatchers: []string{claudeShellMatcher, mcpMatcher},
			onFailure:      reportFailureOutsideCopilot,
		}
	case "codex":
		// Codex matchers are regular expressions on tool_name.
		return agentEvents{
			pre: "PreToolUse", post: "PostToolUse",
			editMatchers:   []string{"^apply_patch$"},
			windowMatchers: []string{"^Bash$", mcpMatcher},
			onFailure:      reportFailure,
		}
	case "copilot":
		// Copilot anchors its matchers to the whole tool name.
		return agentEvents{
			pre: "preToolUse", post: "postToolUse",
			editMatchers:   []string{"apply_patch|create|edit|write|str_replace_editor"},
			windowMatchers: []string{"bash|powershell"},
			onFailure:      allowDespiteFailure,
		}
	case "devin":
		// Devin matchers are unanchored regular expressions on tool_name.
		return agentEvents{
			pre: "PreToolUse", post: "PostToolUse",
			editMatchers:   []string{"^(edit|write|apply_patch|notebook_edit)$"},
			windowMatchers: []string{"^exec$"},
			onFailure:      reportFailure,
		}
	}
	return agentEvents{}
}

// claudeShellMatcher holds only exact-name characters, so Claude Code
// compares each alternative with the whole tool name.
const claudeShellMatcher = "Bash|Shell|RunCommand|run_command|Execute|execute_command|Terminal"

// mcpMatcher is a regular expression for every MCP tool, which Claude Code
// and Codex both name mcp__<server>__<tool>. It stays a separate entry:
// joined with an exact-name list it would turn the whole list into an
// unanchored regular expression.
const mcpMatcher = "^mcp__"
