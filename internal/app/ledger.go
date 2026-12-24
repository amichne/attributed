package app

import (
	"errors"
	"flag"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/amichne/attributed/internal/hooks"
	"github.com/amichne/attributed/internal/ledger"
)

const hooksUsage = "Usage: git-attributed hooks [--json]\n\n" +
	"Show every hook git-attributed has installed on this machine, from the\n" +
	"hook ledger, and whether each is still in place: agent hooks for your\n" +
	"user and in repositories, Git hooks in every repository, and the Git\n" +
	"template. setup and uninstall keep the ledger current, and a repository\n" +
	"that git init or git clone created from the template joins it the first\n" +
	"time one of its Git hooks runs.\n\n" +
	"installed  in the ledger and in place\n" +
	"missing    in the ledger, but gone from the disk\n" +
	"untracked  in place where git-attributed installs, but not in the ledger\n\n" +
	"git attributed uninstall --everywhere removes everything listed."

func runHooks(env *Env, command *command, args []string) (int, error) {
	jsonOutput, rest, err := parseJSONFlag(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(env.Stdout, command.usage)
		return ExitSuccess, nil
	}
	if err != nil {
		return commandUsageError(env, command, err)
	}
	if len(rest) != 0 {
		return commandUsageError(env, command, errors.New("hooks takes no positional arguments"))
	}
	dir, err := env.workingDir()
	if err != nil {
		return operationalError(env, command.name, err)
	}
	inventory, err := hooks.ListHooks(dir)
	if err != nil {
		return operationalError(env, command.name, err)
	}
	if jsonOutput {
		if err := ledgerOutput.write(env, inventoryJSON(inventory)); err != nil {
			return operationalError(env, command.name, err)
		}
		return ExitSuccess, nil
	}
	writeInventory(env, inventory)
	return ExitSuccess, nil
}

func writeInventory(env *Env, inventory hooks.Inventory) {
	fmt.Fprintf(env.Stdout, "Hook ledger: %s\n", inventory.Ledger)
	if len(inventory.Hooks) == 0 {
		fmt.Fprintln(env.Stdout, "no hooks installed")
		return
	}
	fmt.Fprintln(env.Stdout)
	table := tabwriter.NewWriter(env.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "STATE\tHOOKS\tLOCATION")
	seen := map[hooks.State]bool{}
	for _, hook := range inventory.Hooks {
		seen[hook.State] = true
		fmt.Fprintf(table, "%s\t%s\t%s\n", hook.State, describeHook(hook), hookLocation(hook))
	}
	_ = table.Flush()
	for _, hook := range inventory.Hooks {
		if hook.State == hooks.Unreadable {
			fmt.Fprintf(env.Stderr, "warning: could not check %s: %s\n", hookLocation(hook), hook.Problem)
		}
	}
	if seen[hooks.Untracked] {
		fmt.Fprintln(env.Stdout, "\nUntracked hooks predate the ledger: git attributed setup records them.")
	}
	if seen[hooks.Missing] {
		fmt.Fprintln(env.Stdout, "\nMissing hooks are gone from the disk: git attributed uninstall --everywhere forgets them.")
	}
}

// describeHook names what one inventory entry holds.
func describeHook(hook hooks.Hook) string {
	switch hook.Kind {
	case ledger.AgentHooks:
		return hook.Agent + " hooks, " + string(hook.Scope)
	case ledger.GitHooks:
		return "Git hooks"
	case ledger.GitTemplate:
		if hook.TemplateConfigured {
			return "Git template"
		}
		return "Git template, not in init.templateDir"
	}
	panic(fmt.Sprintf("unknown ledger entry kind %q", hook.Kind))
}

// hookLocation is where one inventory entry is: the agent configuration
// file, the repository whose Git hooks it is, or the template directory.
func hookLocation(hook hooks.Hook) string {
	switch hook.Kind {
	case ledger.AgentHooks, ledger.GitTemplate:
		return hook.Path
	case ledger.GitHooks:
		return hook.Repository
	}
	panic(fmt.Sprintf("unknown ledger entry kind %q", hook.Kind))
}

type hookJSON struct {
	State              hooks.State  `json:"state"`
	Kind               ledger.Kind  `json:"kind"`
	Agent              string       `json:"agent,omitempty"`
	Scope              ledger.Scope `json:"scope,omitempty"`
	Path               string       `json:"path"`
	Repository         string       `json:"repository,omitempty"`
	Recorded           *time.Time   `json:"recorded,omitempty"`
	TemplateConfigured *bool        `json:"template_configured,omitempty"`
	Problem            string       `json:"problem,omitempty"`
}

type inventoryOutput struct {
	Ledger string     `json:"ledger"`
	Hooks  []hookJSON `json:"hooks"`
}

func inventoryJSON(inventory hooks.Inventory) inventoryOutput {
	output := inventoryOutput{Ledger: inventory.Ledger, Hooks: []hookJSON{}}
	for _, hook := range inventory.Hooks {
		item := hookJSON{
			State: hook.State, Kind: hook.Kind, Agent: hook.Agent, Scope: hook.Scope,
			Path: hook.Path, Repository: hook.Repository, Problem: hook.Problem,
		}
		if !hook.Recorded.IsZero() {
			recorded := hook.Recorded
			item.Recorded = &recorded
		}
		if hook.Kind == ledger.GitTemplate {
			configured := hook.TemplateConfigured
			item.TemplateConfigured = &configured
		}
		output.Hooks = append(output.Hooks, item)
	}
	return output
}

// runUninstallEverywhere removes every hook the inventory lists. Hooks it
// cannot remove stay in the ledger and make the command fail.
func runUninstallEverywhere(env *Env, command *command) (int, error) {
	dir, err := env.workingDir()
	if err != nil {
		return operationalError(env, command.name, err)
	}
	_, removals, err := hooks.RemoveEverywhere(dir)
	if len(removals) == 0 && err == nil {
		fmt.Fprintln(env.Stdout, "no managed hooks found")
		return ExitSuccess, nil
	}
	failed := 0
	for _, removal := range removals {
		description := describeHook(removal.Hook)
		switch removal.Outcome {
		case hooks.Removed:
			fmt.Fprintf(env.Stdout, "removed %s: %s\n", description, hookLocation(removal.Hook))
			if removal.ConfigChanged {
				fmt.Fprintln(env.Stdout, "removed global git config init.templateDir")
			}
		case hooks.Forgotten:
			fmt.Fprintf(env.Stdout, "forgot %s, already gone: %s\n", description, hookLocation(removal.Hook))
		case hooks.Failed:
			failed++
			fmt.Fprintf(env.Stderr, "git-attributed %s: could not remove %s at %s: %v\n", command.name, description, hookLocation(removal.Hook), removal.Err)
		}
	}
	if err != nil {
		return operationalError(env, command.name, err)
	}
	if failed > 0 {
		return ExitFailure, fmt.Errorf("git-attributed %s: %d hook locations could not be removed and stay in the ledger", command.name, failed)
	}
	return ExitSuccess, nil
}
