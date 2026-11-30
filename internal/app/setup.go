package app

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/hooks"
	"github.com/amichne/attributed/internal/preset"
)

// errSetupCanceled reports that the user left the interactive flow.
var errSetupCanceled = errors.New("setup canceled; nothing changed")

const gitHookValue = "git"

// hookChoice is one hook setup can install.
type hookChoice struct {
	label string
	value string
}

// hookChoices lists every hook setup can install, in display order. Setup
// never inspects the system to guess which agents are in use, so the list
// and its defaults are the same on every machine.
func hookChoices() []hookChoice {
	labels := map[string]string{
		"claude":  "Claude Code",
		"droid":   "Factory Droid",
		"codex":   "Codex",
		"copilot": "GitHub Copilot",
		"devin":   "Devin",
	}
	choices := make([]hookChoice, 0, len(preset.Agents)+1)
	for _, agent := range preset.Agents {
		label := labels[agent]
		if label == "" {
			label = agent
		}
		choices = append(choices, hookChoice{label: label, value: agent})
	}
	return append(choices, hookChoice{label: "Git (commit attribution, note sharing)", value: gitHookValue})
}

// setupPlan is the complete set of decisions setup applies.
type setupPlan struct {
	agents     []string
	git        bool
	user       bool
	localNotes bool
	// workflow writes the GitHub Actions workflow that runs the
	// attribution action after merges on GitHub.
	workflow bool
	// githubRemote marks a repository with a GitHub remote, where the
	// interactive flow offers the workflow.
	githubRemote bool
}

func (plan setupPlan) agentValue() string {
	if len(plan.agents) == 0 {
		return "none"
	}
	if len(plan.agents) == len(preset.Agents) {
		return "all"
	}
	return strings.Join(plan.agents, ",")
}

func (plan setupPlan) options() hooks.Options {
	return hooks.Options{Agent: plan.agentValue(), Git: plan.git, User: plan.user, LocalNotes: plan.localNotes}
}

// command returns the non-interactive invocation that applies the plan.
func (plan setupPlan) command() string {
	parts := []string{"git attributed setup --yes --agent " + plan.agentValue()}
	if !plan.git {
		parts = append(parts, "--git=false")
	}
	if plan.user && len(plan.agents) > 0 {
		parts = append(parts, "--user")
	}
	if plan.localNotes && plan.git {
		parts = append(parts, "--local-notes")
	}
	if plan.workflow {
		parts = append(parts, "--workflow")
	}
	return strings.Join(parts, " ")
}

func (plan setupPlan) validate() error {
	if len(plan.agents) == 0 && !plan.git {
		return errors.New("select an agent or Git hooks")
	}
	if plan.localNotes && !plan.git {
		return errors.New("--local-notes requires Git hooks")
	}
	// The action rebuilds notes from the pull request's pushed notes.
	if plan.workflow && (!plan.git || plan.localNotes) {
		return errors.New("--workflow requires Git hooks that push notes, without --local-notes")
	}
	return nil
}

// runSetup installs hooks. On an interactive terminal without --yes it
// first lets the user adjust the selection; otherwise it applies the flags
// and defaults directly.
func runSetup(env *Env, command *command, args []string) (int, error) {
	plan, yes, err := parseSetupFlags(command, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(env.Stdout, command.usage)
			return ExitSuccess, nil
		}
		return commandUsageError(env, command, err)
	}
	dir, err := env.workingDir()
	if err != nil {
		return operationalError(env, command.name, err)
	}
	repo, repoErr := gitcmd.Discover(dir)
	if plan.workflow && repoErr != nil {
		return operationalError(env, command.name, fmt.Errorf("--workflow needs a Git repository: %w", repoErr))
	}
	plan.githubRemote = repoErr == nil && hasGitHubRemote(repo)
	if env.Interactive && !yes {
		plan, err = promptSetup(env, plan)
		if errors.Is(err, errSetupCanceled) {
			fmt.Fprintf(env.Stderr, "git-attributed %s: %v\n", command.name, err)
			return ExitFailure, fmt.Errorf("git-attributed %s: %w", command.name, err)
		}
		if err != nil {
			return operationalError(env, command.name, err)
		}
	}
	options := plan.options()
	result, err := hooks.Install(dir, options)
	if err != nil {
		return operationalError(env, command.name, err)
	}
	writeInstallResult(env, options, result)
	if plan.workflow {
		path, outcome, err := writeWorkflow(repo.Root)
		if err != nil {
			return operationalError(env, command.name, err)
		}
		switch outcome {
		case workflowCreated:
			fmt.Fprintf(env.Stdout, "wrote %s; commit and push it to run the attribution action after merges on GitHub\n", path)
		case workflowUnchanged:
			fmt.Fprintf(env.Stdout, "%s already runs the attribution action\n", path)
		default:
			fmt.Fprintf(env.Stdout, "kept the existing %s; compare it with %s\n", path, workflowDocsURL)
		}
	}
	return ExitSuccess, nil
}

func parseSetupFlags(command *command, args []string) (setupPlan, bool, error) {
	flags := flag.NewFlagSet(command.name, flag.ContinueOnError)
	flags.SetOutput(new(strings.Builder))
	agent := flags.String("agent", "all", "claude, droid, codex, copilot, devin, a comma-separated list, all, or none")
	gitHook := flags.Bool("git", true, "install Git attribution hooks")
	localNotes := flags.Bool("local-notes", false, "disable automatic attribution note sharing")
	user := flags.Bool("user", false, "use user agent configuration")
	project := flags.Bool("project", false, "use project agent configuration")
	yes := flags.Bool("yes", false, "skip prompts and apply flags and defaults")
	workflow := flags.Bool("workflow", false, "write the GitHub Actions workflow for merges on GitHub")
	if err := flags.Parse(args); err != nil {
		return setupPlan{}, false, err
	}
	if flags.NArg() != 0 {
		return setupPlan{}, false, errors.New("unexpected positional argument")
	}
	if *user && *project {
		return setupPlan{}, false, errors.New("--user and --project are mutually exclusive")
	}
	agents, err := hooks.SelectAgents(*agent)
	if err != nil {
		return setupPlan{}, false, err
	}
	plan := setupPlan{agents: agents, git: *gitHook, user: *user, localNotes: *localNotes, workflow: *workflow}
	if err := plan.validate(); err != nil {
		return setupPlan{}, false, err
	}
	return plan, *yes, nil
}

// promptSetup runs the interactive flow with the key selector when the
// terminal switches to raw input, and line by line otherwise. The
// terminal mode is restored before it returns.
func promptSetup(env *Env, plan setupPlan) (setupPlan, error) {
	in := bufio.NewReader(env.Stdin)
	if env.Terminal != nil {
		if restore, err := env.Terminal.MakeRaw(); err == nil {
			next, flowErr := setupFlow(&keyPrompt{in: in, out: env.Stderr}, plan)
			return next, errors.Join(flowErr, restore())
		}
	}
	return setupFlow(&linePrompt{in: in, out: env.Stderr}, plan)
}

// setupFlow asks for the hooks, the agent scope, and note sharing, starting
// from plan, then asks to confirm the result.
func setupFlow(prompt setupPrompter, plan setupPlan) (setupPlan, error) {
	choices := hookChoices()
	labels := make([]string, len(choices))
	selected := make([]bool, len(choices))
	for i, choice := range choices {
		labels[i] = choice.label
		selected[i] = choice.value == gitHookValue && plan.git || slices.Contains(plan.agents, choice.value)
	}
	var next setupPlan
	for {
		accepted, err := prompt.chooseMany("Hooks to install", labels, selected)
		if err != nil {
			return setupPlan{}, err
		}
		next = setupPlan{}
		for i, choice := range choices {
			switch {
			case !accepted[i]:
			case choice.value == gitHookValue:
				next.git = true
			default:
				next.agents = append(next.agents, choice.value)
			}
		}
		if next.validate() == nil {
			break
		}
		prompt.note("Select at least one hook.")
		selected = accepted
	}
	if len(next.agents) > 0 {
		current := 0
		if plan.user {
			current = 1
		}
		scope, err := prompt.chooseOne("Agent hook scope", []string{
			"This project (settings inside the repository)",
			"Your user (settings in your home directory)",
		}, current)
		if err != nil {
			return setupPlan{}, err
		}
		next.user = scope == 1
	}
	if next.git {
		prompt.note("Attribution notes record repository paths, line ranges, agent and model")
		prompt.note("names, author identities, session IDs, and timestamps.")
		share, err := prompt.confirm("Push attribution notes with your commits?", !plan.localNotes)
		if err != nil {
			return setupPlan{}, err
		}
		next.localNotes = !share
	}
	next.githubRemote = plan.githubRemote
	if next.git && !next.localNotes && (plan.githubRemote || plan.workflow) {
		prompt.note("GitHub runs no hooks when it squashes or rebases a pull request.")
		add, err := prompt.confirm("Add a workflow that writes notes for merges on GitHub?", true)
		if err != nil {
			return setupPlan{}, err
		}
		next.workflow = add
	}
	prompt.note("Same setup without prompts: " + next.command())
	install, err := prompt.confirm("Install these hooks?", true)
	if err != nil {
		return setupPlan{}, err
	}
	if !install {
		return setupPlan{}, errSetupCanceled
	}
	return next, nil
}
