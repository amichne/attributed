package hooks

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/amichne/attributed/internal/preset"
)

// TestAgentHooksNeverBlockOnAFailingBinary runs every managed agent hook
// against a binary that cannot do its work. Claude Code, Factory, Codex, and
// Devin block a tool call when a hook exits 2 and only report any other
// failure. Copilot denies the call on every failure, and it also runs the
// Claude Code hooks.
func TestAgentHooksNeverBlockOnAFailingBinary(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell hooks")
	}
	const reported, allowed = 1, 0
	binaries := []struct{ name, content string }{
		// A shell runs a file the kernel cannot execute as a script.
		{"a damaged file", "damaged )\n"},
		{"a release that rejects the command line", "#!/bin/sh\necho 'unknown flag' >&2\nexit 2\n"},
		{"an operational failure", "#!/bin/sh\necho 'cannot read' >&2\nexit 1\n"},
	}
	statuses := map[string]struct{ own, inCopilot int }{
		"claude":  {reported, allowed},
		"codex":   {reported, reported},
		"copilot": {allowed, allowed},
		"devin":   {reported, reported},
		"droid":   {reported, reported},
	}
	for _, binary := range binaries {
		executable := filepath.Join(t.TempDir(), "git-attributed")
		if err := os.WriteFile(executable, []byte(binary.content), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, agent := range preset.Agents {
			want, ok := statuses[agent]
			if !ok {
				t.Fatalf("no expected hook status for agent %q", agent)
			}
			for event, specs := range agentSpecs(agent, executable) {
				for _, spec := range specs {
					for _, host := range []struct {
						name string
						env  []string
						want int
					}{
						{"its own agent", []string{"COPILOT_CLI="}, want.own},
						{"Copilot", []string{"COPILOT_CLI=1"}, want.inCopilot},
					} {
						status, stderr := runHookCommand(t, spec.command, host.env)
						if status != host.want || stderr == "" {
							t.Errorf("%s %s hook in %s with %s = status %d, stderr %q; want status %d and the error",
								agent, event, host.name, binary.name, status, stderr, host.want)
						}
					}
				}
			}
		}
	}
}

// TestAgentHookFromAnEarlierReleaseIsUpgradedAndRemoved covers the guarded
// command that passed the binary's own exit status to the agent.
func TestAgentHookFromAnEarlierReleaseIsUpgradedAndRemoved(t *testing.T) {
	t.Parallel()
	for _, agent := range preset.Agents {
		for event, specs := range agentSpecs(agent, productName) {
			for _, spec := range specs {
				if earlier := cutFailureStatus(spec.command); !managedAgentCommand(earlier, spec) || earlier == spec.command {
					t.Errorf("%s %s hook %q is not recognized as an earlier form of %q", agent, event, earlier, spec.command)
				}
			}
		}
	}
}

func runHookCommand(t *testing.T, command string, env []string) (status int, stderr string) {
	t.Helper()
	var output strings.Builder
	run := exec.Command("sh", "-c", command)
	run.Env = append(os.Environ(), env...)
	run.Stdin = strings.NewReader("{}")
	run.Stderr = &output
	err := run.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return run.ProcessState.ExitCode(), output.String()
}
