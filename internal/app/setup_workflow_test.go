package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupWorkflowFlagWritesTheWorkflowOnce(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	path := filepath.Join(root, ".github", "workflows", "attribution.yml")
	code, stdout, stderr, err := setupRun(root, "", false, nil, "--agent", "none", "--workflow")
	if code != ExitSuccess || err != nil || !strings.Contains(stdout, "wrote "+path) {
		t.Fatalf("setup --workflow = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"types: [closed]",
		"contents: write",
		"if: github.event.pull_request.merged",
		"uses: amichne/attributed@" + actionVersion + "\n",
	} {
		if !strings.Contains(string(content), want) {
			t.Fatalf("workflow lacks %q:\n%s", want, content)
		}
	}
	code, stdout, _, err = setupRun(root, "", false, nil, "--agent", "none", "--workflow")
	if code != ExitSuccess || err != nil || !strings.Contains(stdout, "already runs the attribution action") {
		t.Fatalf("second setup --workflow = %d, %q, %v", code, stdout, err)
	}
	// The repository owns the file once it exists.
	edited := strings.Replace(string(content), "ubuntu-latest", "self-hosted", 1)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, _, err = setupRun(root, "", false, nil, "--agent", "none", "--workflow")
	if code != ExitSuccess || err != nil || !strings.Contains(stdout, "kept the existing "+path) {
		t.Fatalf("setup --workflow over an edited file = %d, %q, %v", code, stdout, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != edited {
		t.Fatalf("edited workflow changed to %q, %v", got, err)
	}
}

func TestSetupOffersTheWorkflowForAGitHubRemote(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appGit(t, root, "remote", "add", "origin", "https://github.com/example/project.git")
	path := filepath.Join(root, ".github", "workflows", "attribution.yml")
	// Accept the selection, project scope, note sharing, and the workflow,
	// then install.
	code, stdout, stderr, err := setupRun(root, "\n\n\n\nyes\n", true, nil)
	if code != ExitSuccess || err != nil {
		t.Fatalf("setup = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	for _, want := range []string{
		"GitHub runs no hooks when it squashes or rebases a pull request.",
		"Add a workflow that writes notes for merges on GitHub?",
		"--workflow",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("workflow after accepting the offer: %v", err)
	}
}

func TestSetupSkipsTheWorkflowOfferWithoutSharedNotes(t *testing.T) {
	t.Parallel()
	root := appRepo(t)
	appGit(t, root, "remote", "add", "origin", "git@github.com:example/project.git")
	// Accept the selection and project scope, keep notes local, install.
	code, stdout, stderr, err := setupRun(root, "\n\nn\nyes\n", true, nil)
	if code != ExitSuccess || err != nil {
		t.Fatalf("setup = %d, %q, %q, %v", code, stdout, stderr, err)
	}
	if strings.Contains(stderr, "Add a workflow") {
		t.Fatalf("offered the workflow with local notes:\n%s", stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".github", "workflows", "attribution.yml")); !os.IsNotExist(err) {
		t.Fatalf("workflow written with local notes: %v", err)
	}
}
