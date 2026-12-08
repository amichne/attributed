package app

import (
	"fmt"
	"os"
	"testing"
)

// testHookHelper, set in a Git command's environment, turns this test
// binary into a git-attributed that does nothing. Hooks that setup
// installs during a test call the test binary; without the helper, a Git
// command that runs one would start this test suite again.
const testHookHelper = "ATTRIBUTED_APP_TEST_HOOK_HELPER"

// TestMain gives the tests a hook ledger of their own: setup, uninstall,
// and the Git hooks record into it, and none of that may reach the
// developer's ledger.
func TestMain(m *testing.M) {
	if os.Getenv(testHookHelper) == "1" {
		os.Exit(0)
	}
	os.Exit(runIsolated(m))
}

func runIsolated(m *testing.M) int {
	state, err := os.MkdirTemp("", "git-attributed-ledger-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(state)
	if err := os.Setenv("XDG_STATE_HOME", state); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return m.Run()
}
