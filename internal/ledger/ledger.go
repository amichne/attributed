// Package ledger keeps the machine-wide record of every hook git-attributed
// installs: agent hooks, repository Git hooks, and the Git template. It is
// the one place that answers where git-attributed has hooks, so status and
// removal never have to search the disk.
//
// The ledger lives under XDG_STATE_HOME, not XDG_CONFIG_HOME. It holds
// absolute paths that are true only on this machine, and configuration
// directories are often synchronized between machines.
package ledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/amichne/attributed/internal/lock"
)

const (
	productName = "git-attributed"
	fileName    = "hooks.json"
	lockSuffix  = ".lock"
	version     = 1
	// maxBytes bounds what Read loads; a ledger is a few hundred bytes per
	// entry, so this allows tens of thousands of entries.
	maxBytes    = 16 << 20
	lockTimeout = 10 * time.Second
)

// Kind is what an entry records.
type Kind string

const (
	// AgentHooks is one agent's hook configuration file.
	AgentHooks Kind = "agent-hooks"
	// GitHooks is one repository's Git hooks directory.
	GitHooks Kind = "git-hooks"
	// GitTemplate is the managed Git template directory that init.templateDir
	// points every new repository at.
	GitTemplate Kind = "git-template"
)

var kinds = []Kind{AgentHooks, GitHooks, GitTemplate}

// UnmarshalJSON accepts only the kinds this version knows.
func (kind *Kind) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	parsed := Kind(value)
	if !slices.Contains(kinds, parsed) {
		return fmt.Errorf("unknown entry kind %q", value)
	}
	*kind = parsed
	return nil
}

// Scope is where an agent reads its hooks from.
type Scope string

const (
	// UserScope is the agent's configuration in the user's home.
	UserScope Scope = "user"
	// ProjectScope is the agent's configuration inside a repository.
	ProjectScope Scope = "project"
)

var scopes = []Scope{UserScope, ProjectScope}

// UnmarshalJSON accepts only the scopes this version knows.
func (scope *Scope) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	parsed := Scope(value)
	if !slices.Contains(scopes, parsed) {
		return fmt.Errorf("unknown agent scope %q", value)
	}
	*scope = parsed
	return nil
}

// Entry records one place git-attributed has hooks.
type Entry struct {
	Kind Kind `json:"kind"`
	// Agent and Scope name the agent of an AgentHooks entry.
	Agent string `json:"agent,omitempty"`
	Scope Scope  `json:"scope,omitempty"`
	// Path is the agent configuration file, the Git hooks directory, or the
	// template directory.
	Path string `json:"path"`
	// Repository is the work tree a project AgentHooks or a GitHooks entry
	// was recorded from.
	Repository string    `json:"repository,omitempty"`
	Recorded   time.Time `json:"recorded"`
}

// Key identifies the place an entry records. Two entries with one key
// describe the same hooks.
type Key struct {
	Kind Kind
	Path string
}

// Key returns the entry's identity.
func (entry Entry) Key() Key {
	return Key{Kind: entry.Kind, Path: entry.Path}
}

func (entry Entry) validate() error {
	if !filepath.IsAbs(entry.Path) {
		return fmt.Errorf("%s entry path %q is not absolute", entry.Kind, entry.Path)
	}
	switch entry.Kind {
	case AgentHooks:
		if entry.Agent == "" || entry.Scope == "" {
			return fmt.Errorf("agent hooks entry %s names no agent or scope", entry.Path)
		}
		if entry.Scope == ProjectScope && !filepath.IsAbs(entry.Repository) {
			return fmt.Errorf("project agent hooks entry %s names no repository", entry.Path)
		}
	case GitHooks:
		if !filepath.IsAbs(entry.Repository) {
			return fmt.Errorf("git hooks entry %s names no repository", entry.Path)
		}
	case GitTemplate:
	}
	return nil
}

type document struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

// Path returns the ledger file: $XDG_STATE_HOME/git-attributed/hooks.json,
// or ~/.local/state/git-attributed/hooks.json without XDG_STATE_HOME.
func Path() (string, error) {
	if state := os.Getenv("XDG_STATE_HOME"); state != "" {
		if !filepath.IsAbs(state) {
			return "", fmt.Errorf("XDG_STATE_HOME is not an absolute path: %s", state)
		}
		return filepath.Join(state, productName, fileName), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory for the hook ledger: %w", err)
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("home directory is not an absolute path: %s", home)
	}
	return filepath.Join(home, ".local", "state", productName, fileName), nil
}

// Read returns every entry, sorted by kind and path. A ledger that does
// not exist yet has no entries.
func Read() ([]Entry, error) {
	path, err := Path()
	if err != nil {
		return nil, err
	}
	return read(path)
}

func read(path string) ([]Entry, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat hook ledger %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("hook ledger %s is not a regular file", path)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("hook ledger %s exceeds %d bytes", path, maxBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read hook ledger %s: %w", path, err)
	}
	var parsed document
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse hook ledger %s: %w", path, err)
	}
	if parsed.Version != version {
		return nil, fmt.Errorf("hook ledger %s has version %d; this git-attributed reads version %d", path, parsed.Version, version)
	}
	for _, entry := range parsed.Entries {
		if err := entry.validate(); err != nil {
			return nil, fmt.Errorf("hook ledger %s: %w", path, err)
		}
	}
	sortEntries(parsed.Entries)
	return parsed.Entries, nil
}

// Record adds entries, replacing any with the same key. An entry with a
// zero Recorded time gets the current time.
func Record(entries ...Entry) error {
	now := time.Now().UTC().Truncate(time.Second)
	for index := range entries {
		if entries[index].Recorded.IsZero() {
			entries[index].Recorded = now
		}
		if err := entries[index].validate(); err != nil {
			return err
		}
	}
	return update(func(current []Entry) []Entry {
		for _, entry := range entries {
			index := slices.IndexFunc(current, func(existing Entry) bool { return existing.Key() == entry.Key() })
			if index < 0 {
				current = append(current, entry)
				continue
			}
			// Recording the same hooks again keeps when they were first
			// recorded, so a repeated setup leaves the file alone.
			entry.Recorded = current[index].Recorded
			current[index] = entry
		}
		return current
	})
}

// Forget removes the entries with the given keys.
func Forget(keys ...Key) error {
	return update(func(current []Entry) []Entry {
		return slices.DeleteFunc(current, func(existing Entry) bool { return slices.Contains(keys, existing.Key()) })
	})
}

// update reads, changes, and rewrites the ledger under its lock. It writes
// nothing when the change leaves the entries as they were.
func update(change func([]Entry) []Entry) (err error) {
	path, err := Path()
	if err != nil {
		return err
	}
	held, err := lock.Acquire(path+lockSuffix, lockTimeout)
	if err != nil {
		return fmt.Errorf("lock hook ledger: %w", err)
	}
	defer func() { err = errors.Join(err, held.Release()) }()
	current, err := read(path)
	if err != nil {
		return err
	}
	next := change(slices.Clone(current))
	sortEntries(next)
	if slices.Equal(current, next) {
		return nil
	}
	if next == nil {
		next = []Entry{}
	}
	data, err := json.MarshalIndent(document{Version: version, Entries: next}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode hook ledger: %w", err)
	}
	return writeAtomic(path, append(data, '\n'))
}

func sortEntries(entries []Entry) {
	slices.SortFunc(entries, func(left, right Entry) int {
		if order := strings.Compare(string(left.Kind), string(right.Kind)); order != 0 {
			return order
		}
		return strings.Compare(left.Path, right.Path)
	})
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create hook ledger directory %s: %w", dir, err)
	}
	temp, err := os.CreateTemp(dir, "."+fileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary hook ledger: %w", err)
	}
	name := temp.Name()
	defer os.Remove(name)
	_, writeErr := temp.Write(data)
	syncErr := temp.Sync()
	closeErr := temp.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("write temporary hook ledger: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("replace hook ledger %s: %w", path, err)
	}
	return nil
}
