package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Lines in the shape Copilot CLI 1.0.117 writes to
// session-state/<session>/events.jsonl, reduced to the fields read here.
const (
	copilotModelChange = `{"type":"session.model_change","data":{"newModel":"auto"}}`
	copilotAssistant   = `{"type":"assistant.message","data":{"messageId":"m1","model":"mai-code-2-flash","toolRequests":[]}}`
	copilotToolStartA  = `{"type":"tool.execution_start","data":{"toolCallId":"call_a","toolName":"apply_patch","model":"model-a"}}`
	copilotToolStartB  = `{"type":"tool.execution_start","data":{"toolCallId":"call_b","toolName":"bash","model":"model-b"}}`
	copilotHookStart   = `{"type":"hook.start","data":{"hookType":"preToolUse","input":{"sessionId":"s"}}}`
)

func TestResolveCopilotModel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		log        []string
		toolCallID string
		want       string
	}{{
		name:       "the tool call's own start event names its model",
		log:        []string{copilotModelChange, copilotAssistant, copilotToolStartA, copilotHookStart, copilotToolStartB},
		toolCallID: "call_a",
		want:       "model-a",
	}, {
		name:       "an unknown tool call takes the newest model",
		log:        []string{copilotAssistant, copilotToolStartA, copilotToolStartB},
		toolCallID: "call_z",
		want:       "model-b",
	}, {
		name: "without a tool call ID the newest model wins",
		log:  []string{copilotToolStartA, copilotAssistant},
		want: "mai-code-2-flash",
	}, {
		name:       "a model selector such as auto is never a model",
		log:        []string{copilotModelChange, copilotHookStart},
		toolCallID: "call_a",
		want:       "",
	}, {
		name:       "garbage lines are skipped",
		log:        []string{"not json", copilotToolStartA, "{"},
		toolCallID: "call_a",
		want:       "model-a",
	}}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "events.jsonl")
			if err := os.WriteFile(path, []byte(strings.Join(test.log, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ResolveCopilotModel(path, test.toolCallID)
			if err != nil {
				t.Fatalf("ResolveCopilotModel error = %v", err)
			}
			if got != test.want {
				t.Fatalf("ResolveCopilotModel = %q, want %q", got, test.want)
			}
		})
	}
}

func TestResolveCopilotModelRejectsMissingAndRelativeLogs(t *testing.T) {
	t.Parallel()
	if _, err := ResolveCopilotModel("events.jsonl", "c"); err == nil {
		t.Fatal("relative log path was accepted")
	}
	if _, err := ResolveCopilotModel(filepath.Join(t.TempDir(), "missing.jsonl"), "c"); err == nil {
		t.Fatal("missing log was accepted")
	}
}

func TestResolveCopilotModelRejectsSymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "target.jsonl")
	if err := os.WriteFile(target, []byte(copilotToolStartA+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "events.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveCopilotModel(link, "call_a"); err == nil {
		t.Fatal("symlinked log was accepted")
	}
}

func TestCopilotSessionLog(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	got, err := CopilotSessionLog(home, "04f7f19b-14ac-48c9-a645-0630a6190e5d")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, "session-state", "04f7f19b-14ac-48c9-a645-0630a6190e5d", "events.jsonl")
	if got != want {
		t.Fatalf("CopilotSessionLog = %q, want %q", got, want)
	}
	for _, id := range []string{"", ".", "..", "a/b", "../escape", string(filepath.Separator) + "abs"} {
		if _, err := CopilotSessionLog(home, id); err == nil {
			t.Fatalf("CopilotSessionLog accepted session ID %q", id)
		}
	}
	if _, err := CopilotSessionLog("relative", "s"); err == nil {
		t.Fatal("CopilotSessionLog accepted a relative home")
	}
}

func TestCopilotHome(t *testing.T) {
	override := t.TempDir()
	t.Setenv("COPILOT_HOME", override)
	if got, err := CopilotHome(); err != nil || got != override {
		t.Fatalf("CopilotHome = %q, %v; want %q", got, err, override)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("COPILOT_HOME", "relative")
	if got, err := CopilotHome(); err != nil || got != filepath.Join(home, ".copilot") {
		t.Fatalf("CopilotHome with a relative override = %q, %v; want %q", got, err, filepath.Join(home, ".copilot"))
	}
}
