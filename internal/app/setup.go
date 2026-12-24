package app

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/hooks"
)

const hookCommandUsage = "Usage: git-attributed setup [--agent AGENTS] [--git=false] [--local-notes | --notes-branch] [--project]\n\n" +
	"Install every agent hook and the Git hooks for your user, with no prompts.\n" +
	"Agent hooks go to each agent's user configuration. Git hooks go to the\n" +
	"git-attributed Git template, which init.templateDir points every new git\n" +
	"init and git clone at, and to the current repository when there is one.\n" +
	"Existing hooks keep running: managed blocks merge into them.\n\n" +
	"AGENTS is claude, droid, codex, copilot, or devin, a comma-separated list\n" +
	"of them, all, or none. The default is all.\n" +
	"--project writes agent hooks to the repository's settings, to commit and\n" +
	"share, and Git hooks to this repository only.\n" +
	"--local-notes keeps notes local: no pre-push hook and no notes fetch.\n" +
	"--notes-branch pushes notes to the branch git-attributed/notes, for a\n" +
	"remote that accepts only branches, as in a Claude Code cloud session.\n" +
	"Other clones merge that branch when they fetch notes.\n" +
	"install-hooks is the same command."

const uninstallUsage = "Usage: git-attributed uninstall [--agent AGENTS] [--git=false] [--project]\n" +
	"       git-attributed uninstall --everywhere\n\n" +
	"Remove only configuration managed by git-attributed, from the places\n" +
	"setup writes with the same flags.\n" +
	"--everywhere removes every hook git attributed hooks lists, in every\n" +
	"repository, for every agent, and the Git template, and takes no other flag."

// hookScope is where setup writes hooks.
type hookScope int

const (
	// userScope writes agent hooks to the user's home configuration and Git
	// hooks to the managed Git template and the current repository.
	userScope hookScope = iota
	// projectScope writes agent and Git hooks to the current repository.
	projectScope
)

// hookPlan is the complete set of decisions setup and uninstall apply.
type hookPlan struct {
	agents []string
	git    bool
	notes  hooks.NoteSharing
	scope  hookScope
}

func (plan hookPlan) agentValue() string {
	if len(plan.agents) == 0 {
		return "none"
	}
	return strings.Join(plan.agents, ",")
}

// operations lists the hook changes the plan makes. inRepository tells
// whether setup runs inside a Git work tree.
func (plan hookPlan) operations(inRepository bool) []hooks.Options {
	switch plan.scope {
	case projectScope:
		return []hooks.Options{{Agent: plan.agentValue(), Git: plan.git, Notes: plan.notes}}
	case userScope:
		operations := []hooks.Options{{
			Agent:    plan.agentValue(),
			Git:      plan.git,
			User:     true,
			Template: plan.git,
			Notes:    plan.notes,
		}}
		if plan.git && inRepository {
			operations = append(operations, hooks.Options{Agent: "none", Git: true, Notes: plan.notes})
		}
		return operations
	}
	panic(fmt.Sprintf("unknown hook scope %d", plan.scope))
}

func runSetup(env *Env, command *command, args []string) (int, error) {
	return runHookPlan(env, command, args, hooks.Install, writeInstallResult)
}

func runUninstall(env *Env, command *command, args []string) (int, error) {
	everywhere, err := parseEverywhere(args)
	if err != nil {
		return commandUsageError(env, command, err)
	}
	if everywhere {
		return runUninstallEverywhere(env, command)
	}
	return runHookPlan(env, command, args, hooks.Uninstall, writeUninstallResult)
}

// parseEverywhere reports whether args ask uninstall to remove every hook
// in the ledger. --everywhere replaces every other selection, so it must
// stand alone.
func parseEverywhere(args []string) (bool, error) {
	everywhere := false
	for _, arg := range args {
		switch arg {
		case "--everywhere", "-everywhere", "--everywhere=true", "-everywhere=true":
			everywhere = true
		}
	}
	if everywhere && len(args) != 1 {
		return false, errors.New("--everywhere takes no other flags or arguments")
	}
	return everywhere, nil
}

func runHookPlan(
	env *Env,
	command *command,
	args []string,
	change func(string, hooks.Options) (hooks.Result, error),
	report func(*Env, hookPlan, hooks.Result),
) (int, error) {
	plan, err := parseHookPlan(command, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(env.Stdout, command.usage)
		return ExitSuccess, nil
	}
	if err != nil {
		return commandUsageError(env, command, err)
	}
	dir, err := env.workingDir()
	if err != nil {
		return operationalError(env, command.name, err)
	}
	inRepository, err := insideRepository(dir)
	if err != nil {
		return operationalError(env, command.name, err)
	}
	var combined hooks.Result
	for _, options := range plan.operations(inRepository) {
		result, err := change(dir, options)
		if err != nil {
			return operationalError(env, command.name, err)
		}
		combined.Changed = append(combined.Changed, result.Changed...)
		combined.ConfigChanged = combined.ConfigChanged || result.ConfigChanged
	}
	report(env, plan, combined)
	return ExitSuccess, nil
}

// insideRepository reports whether dir is inside a Git work tree.
func insideRepository(dir string) (bool, error) {
	_, err := gitcmd.Discover(dir)
	if err == nil {
		return true, nil
	}
	if gitcmd.IsNotRepository(err) {
		return false, nil
	}
	return false, err
}

func parseHookPlan(command *command, args []string) (hookPlan, error) {
	flags := flag.NewFlagSet(command.name, flag.ContinueOnError)
	flags.SetOutput(new(strings.Builder))
	agent := flags.String("agent", "all", "claude, droid, codex, copilot, devin, a comma-separated list, all, or none")
	gitHook := flags.Bool("git", true, "manage Git attribution hooks")
	localNotes := flags.Bool("local-notes", false, "disable automatic attribution note sharing")
	notesBranch := flags.Bool("notes-branch", false, "share notes through the git-attributed/notes branch")
	user := flags.Bool("user", false, "use user configuration, the default")
	project := flags.Bool("project", false, "use repository configuration")
	// --yes is what setup took to skip its prompts. Setup no longer asks,
	// so it changes nothing, and older scripts that pass it keep working.
	flags.Bool("yes", false, "accepted for compatibility; setup never prompts")
	if err := flags.Parse(args); err != nil {
		return hookPlan{}, err
	}
	if flags.NArg() != 0 {
		return hookPlan{}, errors.New("unexpected positional argument")
	}
	if *user && *project {
		return hookPlan{}, errors.New("--user and --project are mutually exclusive")
	}
	agents, err := hooks.SelectAgents(*agent)
	if err != nil {
		return hookPlan{}, err
	}
	if len(agents) == 0 && !*gitHook {
		return hookPlan{}, errors.New("select an agent or Git hooks")
	}
	if *localNotes && *notesBranch {
		return hookPlan{}, errors.New("--local-notes and --notes-branch are mutually exclusive")
	}
	notes := hooks.ShareNotesRef
	if *localNotes {
		notes = hooks.KeepNotesLocal
	} else if *notesBranch {
		notes = hooks.ShareNotesBranch
	}
	if notes != hooks.ShareNotesRef && !*gitHook {
		return hookPlan{}, errors.New("--local-notes and --notes-branch require Git hooks")
	}
	scope := userScope
	if *project {
		scope = projectScope
	}
	return hookPlan{agents: agents, git: *gitHook, notes: notes, scope: scope}, nil
}

// writeInstallResult reports the files an install changed and what each
// agent still needs before its new hooks run.
func writeInstallResult(env *Env, plan hookPlan, result hooks.Result) {
	for _, path := range result.Changed {
		fmt.Fprintf(env.Stdout, "updated %s\n", path)
	}
	unchanged := len(result.Changed) == 0 && !result.ConfigChanged
	if unchanged {
		fmt.Fprintln(env.Stdout, "hooks already installed")
	}
	if result.ConfigChanged {
		fmt.Fprintln(env.Stdout, "updated global git config init.templateDir")
	}
	if plan.git {
		switch plan.notes {
		case hooks.ShareNotesRef:
			fmt.Fprintln(env.Stdout, "attribution notes will be pushed automatically")
		case hooks.ShareNotesBranch:
			fmt.Fprintln(env.Stdout, "attribution notes will be pushed automatically to the branch git-attributed/notes")
		case hooks.KeepNotesLocal:
		}
	}
	if !unchanged && slices.Contains(plan.agents, "codex") {
		fmt.Fprintln(env.Stdout, "Codex runs new hooks only after you trust them: open /hooks in Codex")
	}
}

func writeUninstallResult(env *Env, _ hookPlan, result hooks.Result) {
	for _, path := range result.Changed {
		fmt.Fprintf(env.Stdout, "updated %s\n", path)
	}
	if result.ConfigChanged {
		fmt.Fprintln(env.Stdout, "removed global git config init.templateDir")
	}
	if len(result.Changed) == 0 && !result.ConfigChanged {
		fmt.Fprintln(env.Stdout, "no managed hooks found")
	}
}
