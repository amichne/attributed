package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func agentPayload(t *testing.T, fields map[string]any) string {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const updateFilePatch = "*** Begin Patch\n*** Update File: file.txt\n@@\n-base\n+base\n+ai\n*** End Patch"

func TestCodexCheckpointFlow(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appWrite(t, root, "file.txt", "base\n")
	appCommit(t, root, "base")
	payload := func(event string) string {
		return agentPayload(t, map[string]any{
			"session_id": "thr_1", "cwd": root, "hook_event_name": event, "model": "gpt-6.2-sol",
			"tool_name": "apply_patch", "tool_use_id": "exec-1", "tool_input": map[string]any{"command": updateFilePatch},
		})
	}
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	stdout := runCheckpointBlameFlow(t, root, now, "codex", payload("PreToolUse"), payload("PostToolUse"))
	if !strings.Contains(stdout, "ai:codex/gpt-6.2-sol") {
		t.Fatalf("blame %q does not attribute the line to Codex", stdout)
	}
}

func TestCopilotCheckpointFlow(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appWrite(t, root, "file.txt", "base\n")
	appCommit(t, root, "base")
	// Copilot runs hooks in the session directory and sends the patch bare.
	payload := agentPayload(t, map[string]any{
		"sessionId": "s-1", "cwd": root, "toolName": "apply_patch", "toolCallId": "call-1", "toolArgs": updateFilePatch,
	})
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	stdout := runCheckpointBlameFlow(t, root, now, "copilot", payload, payload)
	if !strings.Contains(stdout, "ai:copilot/unknown") {
		t.Fatalf("blame %q does not attribute the line to Copilot", stdout)
	}
}

// Copilot hook input names no model; the session's events log, which
// Copilot writes before it runs the tool's hooks, does.
func TestCopilotCheckpointFlowReadsModelFromSessionLog(t *testing.T) {
	copilotHome := t.TempDir()
	t.Setenv("COPILOT_HOME", copilotHome)
	sessionDir := filepath.Join(copilotHome, "session-state", "s-1")
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	log := strings.Join([]string{
		`{"type":"session.model_change","data":{"newModel":"auto"}}`,
		`{"type":"tool.execution_start","data":{"toolCallId":"call-0","toolName":"view","model":"other-model"}}`,
		`{"type":"tool.execution_start","data":{"toolCallId":"call-1","toolName":"apply_patch","model":"mai-code-2-flash"}}`,
		`{"type":"tool.execution_start","data":{"toolCallId":"call-2","toolName":"view","model":"later-model"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(sessionDir, "events.jsonl"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, preset := range []string{"copilot", "portable-copilot"} {
		t.Run(preset, func(t *testing.T) {
			root := appRepo(t)
			appWrite(t, root, "file.txt", "base\n")
			appCommit(t, root, "base")
			payload := agentPayload(t, map[string]any{
				"sessionId": "s-1", "cwd": root, "toolName": "edit", "toolCallId": "call-1",
				"toolArgs": map[string]any{"path": filepath.Join(root, "file.txt")},
			})
			now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
			stdout := runCheckpointBlameFlow(t, root, now, preset, payload, payload)
			if !strings.Contains(stdout, "ai:"+strings.TrimPrefix(preset, "portable-")+"/mai-code-2-flash") {
				t.Fatalf("blame %q does not attribute the line to the tool call's model", stdout)
			}
		})
	}
}

func TestDevinCheckpointFlow(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appWrite(t, root, "file.txt", "base\n")
	appCommit(t, root, "base")
	payload := agentPayload(t, map[string]any{
		"hook_event_name": "PostToolUse", "tool_name": "edit", "session_id": "3f8d1c2a", "prompt_id": "b71e9d40",
		"tool_input": map[string]any{"file_path": filepath.Join(root, "file.txt")},
	})
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	stdout := runCheckpointBlameFlow(t, root, now, "devin", payload, payload)
	if !strings.Contains(stdout, "ai:devin/unknown") {
		t.Fatalf("blame %q does not attribute the line to Devin", stdout)
	}
}

// Copilot runs a plugin's hooks in the plugin's folder, which can sit in a
// Git clone of its marketplace. The checkpoint must record into the
// repository the hook input's cwd names, which is also the directory its
// paths resolve against, and leave the folder it runs in alone.
func TestCheckpointRecordsIntoTheRepositoryTheHookInputNames(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		preset, agent string
		payload       func(root string) string
	}{
		{"copilot", "copilot", func(root string) string {
			return agentPayload(t, map[string]any{
				"sessionId": "4f1c", "cwd": root, "toolCallId": "call-1", "toolName": "edit",
				"toolArgs": map[string]any{"path": "file.txt", "old_str": "base", "new_str": "base\nai"},
			})
		}},
		{"codex", "codex", func(root string) string {
			return agentPayload(t, map[string]any{
				"session_id": "9b2e", "cwd": root, "model": "gpt-5.5", "tool_name": "apply_patch", "tool_use_id": "call-1",
				"tool_input": map[string]any{"command": "*** Begin Patch\n*** Update File: file.txt\n@@\n base\n+ai\n*** End Patch\n"},
			})
		}},
		{"devin", "devin", func(root string) string {
			return agentPayload(t, map[string]any{
				"hook_event_name": "PostToolUse", "tool_name": "edit", "session_id": "3f8d", "cwd": root,
				"tool_input": map[string]any{"file_path": "file.txt"},
			})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.preset, func(t *testing.T) {
			t.Parallel()
			root := appRepo(t)
			appWrite(t, root, "file.txt", "base\n")
			appCommit(t, root, "base")
			pluginClone := appRepo(t)
			appWrite(t, pluginClone, "plugin.json", "{}\n")
			appCommit(t, pluginClone, "plugin")
			payload := tc.payload(root)

			stdout := runCheckpointBlameFlowFrom(t, pluginClone, root, now, tc.preset, payload, payload)
			if !strings.Contains(stdout, "ai:"+tc.agent+"/") {
				t.Fatalf("blame %q does not attribute the line to %s", stdout, tc.agent)
			}
			code, status, _, err := appRun(pluginClone, now, nil, "status", "--json")
			if code != ExitSuccess || err != nil || !strings.Contains(status, `"pending_checkpoints":0,`) {
				t.Fatalf("status in the hook's folder = %d, %q, %v; want no checkpoints there", code, status, err)
			}
		})
	}
}

func TestCopilotCheckpointFailuresNeverDenyTheTool(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appWrite(t, root, "file.txt", "base\n")
	appCommit(t, root, "base")
	broken := `{"toolName":"apply_patch","toolArgs":"not a patch"}`
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	for _, preset := range []string{"copilot", "portable-copilot"} {
		code, _, stderr, err := appRun(root, now, strings.NewReader(broken),
			"checkpoint", preset, "--type", "human", "--hook-input", "stdin")
		if code != ExitSuccess || err != nil {
			t.Fatalf("%s checkpoint = %d, %v; Copilot would deny the tool", preset, code, err)
		}
		if !strings.HasPrefix(stderr, "git-attributed checkpoint: ") {
			t.Fatalf("%s checkpoint stderr = %q, want the parse error", preset, stderr)
		}
	}
	code, _, _, err := appRun(root, now, strings.NewReader(`{"tool_name":"apply_patch","tool_input":{"command":"not a patch"}}`),
		"checkpoint", "codex", "--type", "human", "--hook-input", "stdin")
	if code == ExitSuccess || err == nil {
		t.Fatalf("codex checkpoint = %d, %v; want the failure reported", code, err)
	}
}

func TestClaudeCheckpointIgnoresCopilotRunningItsHooks(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appWrite(t, root, "file.txt", "base\n")
	appCommit(t, root, "base")
	// Copilot runs .claude/settings.json hooks with this payload. Before, the
	// claude preset exited 1 on it, and Copilot denied the edit.
	payload := `{"hook_event_name":"PreToolUse","session_id":"s","timestamp":"2026-11-27T22:57:03.076Z","cwd":"/workspace/repo","tool_use_id":"c","tool_name":"Edit","tool_input":"*** Begin Patch\n*** Add File: hello.txt\n+hi\n*** End Patch\n"}`
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	code, stdout, stderr, err := appRun(root, now, strings.NewReader(payload),
		"checkpoint", "claude", "--type", "human", "--hook-input", "stdin")
	if code != ExitSuccess || err != nil || stdout != "" || stderr != "" {
		t.Fatalf("claude checkpoint = %d, %q, %q, %v; want a quiet skip", code, stdout, stderr, err)
	}
}

func TestStatusWarnsAboutTheLegacyVSCodeHookFile(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appWrite(t, root, "file.txt", "base\n")
	appCommit(t, root, "base")
	if err := os.MkdirAll(filepath.Join(root, ".github", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	appWrite(t, root, ".github/hooks/git-attributed-vscode.json",
		`{"hooks":{"PreToolUse":[{"type":"command","command":"command -v git-attributed >/dev/null 2>&1 || exit 0; git-attributed checkpoint portable-vscode --type human --hook-input stdin # git-attributed-hook:vscode-pre-edit"}]}}`)
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	code, _, stderr, err := appRun(root, now, nil, "status")
	if code != ExitSuccess || err != nil || !strings.Contains(stderr, "setup --project --agent copilot") {
		t.Fatalf("status = %d, %q, %v; want the legacy VS Code warning", code, stderr, err)
	}
	if code, _, _, err := appRun(root, now, nil, "install-hooks", "--project", "--agent", "copilot"); code != ExitSuccess || err != nil {
		t.Fatalf("install-hooks --project --agent copilot = %d, %v", code, err)
	}
	code, _, stderr, err = appRun(root, now, nil, "status")
	if code != ExitSuccess || err != nil || strings.Contains(stderr, "git-attributed-vscode.json") {
		t.Fatalf("status after migration = %d, %q, %v", code, stderr, err)
	}
}

func TestInstallHooksRejectsUnknownAgents(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	code, _, _, err := appRun(root, now, nil, "install-hooks", "--project", "--agent", "claude,cursor")
	if code == ExitSuccess || err == nil || !strings.Contains(err.Error(), `unsupported agent "cursor"`) {
		t.Fatalf("install-hooks --agent claude,cursor = %d, %v", code, err)
	}
}

// Tools that can write any file without naming it are captured from the
// worktree before and after the call. Each case pairs a before hook with the
// event the agent sends when the call ends.
func TestWindowedToolsAttributeTheirWrites(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, preset, end, want string
		fields                  map[string]any
	}{
		{
			// A Bash command that exits non-zero ends in PostToolUseFailure.
			name: "claude failed bash", preset: "claude", end: "PostToolUseFailure", want: "ai:claude/",
			fields: map[string]any{
				"tool_name": "Bash", "tool_input": map[string]any{"command": "python3 fix.py && go test ./..."},
				"error": "Exit code 1\nFAIL",
			},
		},
		{
			name: "claude mcp tool", preset: "claude", end: "PostToolUse", want: "ai:claude/",
			fields: map[string]any{
				"tool_name": "mcp__kast__replace_body", "tool_input": map[string]any{"symbol": "add"},
			},
		},
		{
			name: "codex mcp tool", preset: "codex", end: "PostToolUse", want: "ai:codex/gpt-6.2-sol",
			fields: map[string]any{
				"tool_name": "mcp__kast__replace_body", "tool_input": map[string]any{"symbol": "add"},
				"model": "gpt-6.2-sol",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			root := appRepo(t)
			appWrite(t, root, "file.txt", "base\n")
			appCommit(t, root, "base")
			payload := func(event string) string {
				fields := map[string]any{
					"session_id": "s-1", "cwd": root, "hook_event_name": event,
					"tool_use_id": "call-1", "transcript_path": filepath.Join(root, "missing.jsonl"),
				}
				for key, value := range test.fields {
					fields[key] = value
				}
				return agentPayload(t, fields)
			}
			now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
			stdout := runCheckpointBlameFlow(t, root, now, test.preset, payload("PreToolUse"), payload(test.end))
			if !strings.Contains(stdout, test.want) {
				t.Fatalf("blame %q does not attribute the written line to %s", stdout, test.want)
			}
		})
	}
}

func TestClaudeNotebookEditFlow(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appWrite(t, root, "file.txt", "base\n")
	appCommit(t, root, "base")
	payload := func(event string) string {
		return agentPayload(t, map[string]any{
			"session_id": "s-1", "cwd": root, "hook_event_name": event, "tool_use_id": "call-1",
			"transcript_path": filepath.Join(root, "missing.jsonl"), "tool_name": "NotebookEdit",
			"tool_input": map[string]any{"notebook_path": filepath.Join(root, "file.txt"), "new_source": "ai"},
		})
	}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	stdout := runCheckpointBlameFlow(t, root, now, "claude", payload("PreToolUse"), payload("PostToolUse"))
	if !strings.Contains(stdout, "ai:claude/") {
		t.Fatalf("blame %q does not attribute the notebook edit to Claude Code", stdout)
	}
}
