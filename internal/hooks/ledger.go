package hooks

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/ledger"
)

// gitHookNames are the Git hooks git-attributed manages, in every
// repository and in the template.
var gitHookNames = [...]string{
	"post-commit",
	"pre-push",
	"post-rewrite",
	"post-merge",
	"post-checkout",
	"reference-transaction",
}

// agentMarker appears in every managed agent hook command.
const agentMarker = "--managed-by " + productName

// State is how a hook in the inventory compares with the disk.
type State string

const (
	// Installed hooks are in the ledger, and the managed hooks are in place.
	Installed State = "installed"
	// Missing hooks are in the ledger, but the managed hooks are gone, for
	// example because the file or the repository was deleted.
	Missing State = "missing"
	// Untracked hooks are managed hooks found where git-attributed installs
	// them, but not in the ledger. Installs from before the ledger existed
	// are untracked until setup runs again or a Git hook runs.
	Untracked State = "untracked"
	// Unreadable hooks could not be checked; Problem says why.
	Unreadable State = "unreadable"
)

// Hook is one place git-attributed has, or had, hooks.
type Hook struct {
	ledger.Entry
	State State
	// Problem explains an Unreadable state.
	Problem string
	// TemplateConfigured reports, for the Git template, whether the global
	// init.templateDir points at it.
	TemplateConfigured bool
}

// Inventory is every hook git-attributed knows about on this machine.
type Inventory struct {
	// Ledger is the ledger file the inventory was read from.
	Ledger string
	Hooks  []Hook
}

// ListHooks returns every hook in the ledger, checked against the disk,
// and any untracked managed hooks in the places git-attributed installs:
// the user's agent configurations, the Git template, and the Git hooks of
// the repository that contains dir, when there is one.
func ListHooks(dir string) (Inventory, error) {
	path, err := ledger.Path()
	if err != nil {
		return Inventory{}, err
	}
	entries, err := ledger.Read()
	if err != nil {
		return Inventory{}, err
	}
	inventory := Inventory{Ledger: path}
	recorded := map[ledger.Key]bool{}
	for _, entry := range entries {
		recorded[entry.Key()] = true
		inventory.Hooks = append(inventory.Hooks, inspect(entry, Installed))
	}
	candidates, err := knownLocations(dir)
	if err != nil {
		return Inventory{}, err
	}
	for _, candidate := range candidates {
		if recorded[candidate.Key()] {
			continue
		}
		if hook := inspect(candidate, Untracked); hook.State != Missing {
			inventory.Hooks = append(inventory.Hooks, hook)
		}
	}
	return inventory, nil
}

// inspect checks one entry against the disk. present is the state to
// report when the managed hooks are in place.
func inspect(entry ledger.Entry, present State) Hook {
	hook := Hook{Entry: entry, State: Missing}
	found, err := managedHooksAt(entry)
	if err != nil {
		hook.State = Unreadable
		hook.Problem = err.Error()
		return hook
	}
	if found {
		hook.State = present
	}
	if entry.Kind == ledger.GitTemplate {
		values, err := gitcmd.GlobalConfigValues(templateConfigKey)
		hook.TemplateConfigured = err == nil && slices.Contains(values, entry.Path)
		if hook.TemplateConfigured && hook.State == Missing {
			// init.templateDir still points every new repository at the
			// template, so it is not gone.
			hook.State = present
		}
	}
	return hook
}

func managedHooksAt(entry ledger.Entry) (bool, error) {
	switch entry.Kind {
	case ledger.AgentHooks:
		return fileContains(entry.Path, agentMarker)
	case ledger.GitHooks:
		return gitHooksPresent(entry.Path)
	case ledger.GitTemplate:
		return gitHooksPresent(filepath.Join(entry.Path, "hooks"))
	}
	panic(fmt.Sprintf("unknown ledger entry kind %q", entry.Kind))
}

// knownLocations lists where git-attributed installs hooks without a
// recorded path: every agent's user configuration, the managed template,
// and the Git hooks of the repository containing dir.
func knownLocations(dir string) ([]ledger.Entry, error) {
	var locations []ledger.Entry
	for _, agent := range selectedAgents("all") {
		file, err := agentConfigFile("", agent, true)
		if err != nil {
			return nil, err
		}
		locations = append(locations, ledger.Entry{
			Kind: ledger.AgentHooks, Agent: agent, Scope: ledger.UserScope, Path: file.path,
		})
	}
	template, err := ManagedTemplateDir()
	if err != nil {
		return nil, err
	}
	locations = append(locations, ledger.Entry{Kind: ledger.GitTemplate, Path: template})
	repo, err := gitcmd.Discover(dir)
	if gitcmd.IsNotRepository(err) {
		return locations, nil
	}
	if err != nil {
		return nil, err
	}
	hooksDir, err := gitHooksDir(repo)
	if err != nil {
		return nil, err
	}
	return append(locations, ledger.Entry{Kind: ledger.GitHooks, Path: hooksDir, Repository: repo.Root}), nil
}

// operationEntries lists the ledger entries an install or uninstall with
// options covers.
func operationEntries(dir string, options Options) ([]ledger.Entry, error) {
	agents := selectedAgents(options.Agent)
	repo, err := discoverHookRepo(dir, options, agents)
	if err != nil {
		return nil, err
	}
	root := ""
	if repo != nil {
		root = repo.Root
	}
	var entries []ledger.Entry
	for _, agent := range agents {
		file, err := agentConfigFile(root, agent, options.User)
		if err != nil {
			return nil, err
		}
		entry := ledger.Entry{Kind: ledger.AgentHooks, Agent: agent, Scope: ledger.ProjectScope, Path: file.path, Repository: root}
		if options.User {
			entry.Scope = ledger.UserScope
			entry.Repository = ""
		}
		entries = append(entries, entry)
	}
	if !options.Git {
		return entries, nil
	}
	if options.Template {
		template, err := ManagedTemplateDir()
		if err != nil {
			return nil, err
		}
		return append(entries, ledger.Entry{Kind: ledger.GitTemplate, Path: template}), nil
	}
	hooksDir, err := gitHooksDir(repo)
	if err != nil {
		return nil, err
	}
	return append(entries, ledger.Entry{Kind: ledger.GitHooks, Path: hooksDir, Repository: root}), nil
}

// updateLedger records what an install put in place, or forgets what an
// uninstall removed.
func updateLedger(dir string, options Options, install bool) error {
	entries, err := operationEntries(dir, options)
	if err != nil {
		return err
	}
	if install {
		return ledger.Record(entries...)
	}
	keys := make([]ledger.Key, 0, len(entries))
	for _, entry := range entries {
		keys = append(keys, entry.Key())
	}
	return ledger.Forget(keys...)
}

// RegisterRepository records the repository's Git hooks in the ledger when
// they are managed and not yet recorded. Repositories that git init and
// git clone create from the template get their hooks without setup, so
// the Git hooks call this to make them known.
func RegisterRepository(repo *gitcmd.Repo) error {
	entries, err := ledger.Read()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Kind == ledger.GitHooks && entry.Repository == repo.Root {
			return nil
		}
	}
	hooksDir, err := gitHooksDir(repo)
	if err != nil {
		return err
	}
	key := ledger.Key{Kind: ledger.GitHooks, Path: hooksDir}
	if slices.ContainsFunc(entries, func(entry ledger.Entry) bool { return entry.Key() == key }) {
		return nil
	}
	present, err := gitHooksPresent(hooksDir)
	if err != nil || !present {
		return err
	}
	return ledger.Record(ledger.Entry{Kind: ledger.GitHooks, Path: hooksDir, Repository: repo.Root})
}

// Outcome is what removal did with one hook.
type Outcome string

const (
	// Removed hooks were taken out and forgotten.
	Removed Outcome = "removed"
	// Forgotten hooks were already gone and only left the ledger.
	Forgotten Outcome = "forgotten"
	// Failed hooks could not be removed and stay in the ledger.
	Failed Outcome = "failed"
)

// Removal is the result of removing one hook.
type Removal struct {
	Hook
	Outcome Outcome
	// Changed lists the files removal changed.
	Changed []string
	// ConfigChanged reports that the global init.templateDir was removed.
	ConfigChanged bool
	Err           error
}

// RemoveEverywhere removes every hook ListHooks(dir) returns, then forgets
// them in the ledger. A hook that cannot be removed is reported and stays
// recorded; the rest are removed anyway.
func RemoveEverywhere(dir string) (Inventory, []Removal, error) {
	inventory, err := ListHooks(dir)
	if err != nil {
		return Inventory{}, nil, err
	}
	removals := make([]Removal, 0, len(inventory.Hooks))
	var done []ledger.Key
	for _, hook := range inventory.Hooks {
		removal := Removal{Hook: hook}
		switch hook.State {
		case Missing:
			removal.Outcome = Forgotten
		case Installed, Untracked, Unreadable:
			removal.Changed, removal.ConfigChanged, removal.Err = removeHook(hook.Entry)
			removal.Outcome = Removed
			if removal.Err != nil {
				removal.Outcome = Failed
			}
		}
		if removal.Outcome != Failed {
			done = append(done, hook.Key())
		}
		removals = append(removals, removal)
	}
	if err := ledger.Forget(done...); err != nil {
		return inventory, removals, fmt.Errorf("hooks removed, but the hook ledger was not updated: %w", err)
	}
	return inventory, removals, nil
}

// removeHook takes the managed hooks out of one recorded place.
func removeHook(entry ledger.Entry) ([]string, bool, error) {
	switch entry.Kind {
	case ledger.AgentHooks:
		changed, err := removeAgentHooks(entry)
		return changed, false, err
	case ledger.GitHooks:
		changed, err := removeGitHooksAt(entry.Path)
		return changed, false, err
	case ledger.GitTemplate:
		return removeTemplate(entry.Path)
	}
	panic(fmt.Sprintf("unknown ledger entry kind %q", entry.Kind))
}

func removeAgentHooks(entry ledger.Entry) ([]string, error) {
	user := entry.Scope == ledger.UserScope
	if !user {
		// A repository can change under the ledger; refuse to follow a
		// symlink it put where the hook directory was.
		if err := rejectSymlinkPath(entry.Repository, filepath.Dir(entry.Path)); err != nil {
			return nil, err
		}
	}
	file, err := agentFileAt(entry.Path, entry.Agent, user)
	if err != nil {
		return nil, err
	}
	changed, err := changeAgentFile(file, entry.Agent, productName, false)
	if err != nil || !changed {
		return nil, err
	}
	return []string{entry.Path}, nil
}

func removeGitHooksAt(dir string) ([]string, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("refuse Git hooks path %s: not a directory", dir)
	}
	var changed []string
	for _, name := range gitHookNames {
		path := filepath.Join(dir, name)
		didChange, err := changeGitHook(path, "", false)
		if err != nil {
			return changed, err
		}
		if didChange {
			changed = append(changed, path)
		}
	}
	return changed, nil
}

func removeTemplate(recorded string) ([]string, bool, error) {
	current, err := ManagedTemplateDir()
	if err != nil {
		return nil, false, err
	}
	if current != recorded {
		return nil, false, fmt.Errorf(
			"the Git template moved from %s to %s; set XDG_CONFIG_HOME back to remove it", recorded, current)
	}
	result, err := changeTemplateLocked("", Options{Agent: "none", Git: true, User: true, Template: true}, false)
	return result.Changed, result.ConfigChanged, err
}

// gitHooksDir returns the directory Git runs the repository's hooks from.
func gitHooksDir(repo *gitcmd.Repo) (string, error) {
	path, err := gitHookPath(repo, gitHookNames[0])
	if err != nil {
		return "", err
	}
	return filepath.Dir(path), nil
}

// gitHooksPresent reports whether any managed Git hook in dir holds a
// git-attributed block.
func gitHooksPresent(dir string) (bool, error) {
	for _, name := range gitHookNames {
		found, err := fileContains(filepath.Join(dir, name), blockStart)
		if found || err != nil {
			return found, err
		}
	}
	return false, nil
}

// fileContains reports whether the regular file at path contains marker.
// A missing file contains nothing.
func fileContains(path, marker string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		// Install writes only regular files, so this is not one of ours.
		return false, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxHookBytes+1))
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	return bytes.Contains(data, []byte(marker)), nil
}
