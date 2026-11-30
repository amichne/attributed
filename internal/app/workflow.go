package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/amichne/attributed/internal/gitcmd"
)

// actionVersion is the release of the GitHub Action that the setup
// workflow runs. release-please moves it with each release.
const actionVersion = "v0.4.1" // x-release-please-version

// workflowPath is where setup writes the workflow, relative to the
// repository root.
const workflowPath = ".github/workflows/attribution.yml"

const workflowDocsURL = "https://attributed.michne.com/git#merges-on-github"

const workflowTemplate = `name: Attribution

# GitHub runs no Git hooks when it squashes or rebases a pull request, so
# the commits it creates get no attribution note. This workflow writes them
# from the pull request's own notes after each merge.

on:
  pull_request:
    types: [closed]

permissions:
  contents: write

concurrency:
  group: attributed-notes
  cancel-in-progress: false

jobs:
  notes:
    if: github.event.pull_request.merged
    runs-on: ubuntu-latest
    steps:
      - uses: amichne/attributed@%s
`

// workflowContent returns the workflow that setup writes.
func workflowContent() []byte {
	return fmt.Appendf(nil, workflowTemplate, actionVersion)
}

// Outcomes of writeWorkflow.
const (
	workflowCreated   = "created"
	workflowUnchanged = "unchanged"
	workflowKept      = "kept"
)

// writeWorkflow writes the attribution workflow into the repository at
// root. A file already at the path is never replaced: the repository owns
// it once it exists.
func writeWorkflow(root string) (string, string, error) {
	path := filepath.Join(root, filepath.FromSlash(workflowPath))
	content := workflowContent()
	existing, err := os.ReadFile(path)
	if err == nil {
		if bytes.Equal(existing, content) {
			return path, workflowUnchanged, nil
		}
		return path, workflowKept, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return path, "", fmt.Errorf("read %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, "", fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return path, "", fmt.Errorf("create %s: %w", path, err)
	}
	_, writeErr := file.Write(content)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return path, "", fmt.Errorf("write %s: %w", path, err)
	}
	return path, workflowCreated, nil
}

// hasGitHubRemote reports whether any remote of repo points at GitHub.
func hasGitHubRemote(repo *gitcmd.Repo) bool {
	urls, err := repo.RemoteURLs()
	if err != nil {
		return false
	}
	for _, url := range urls {
		if strings.Contains(strings.ToLower(url), "github.com") {
			return true
		}
	}
	return false
}
