package app

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/provenance"
)

const pushNotesUsage = "Usage: git-attributed push-notes --remote NAME [--url URL] [--notes-branch]\n\n" +
	"Merge the remote's attribution notes into the local ones, then push the\n" +
	"result to refs/notes/attributed without forcing. When another clone\n" +
	"pushes its notes in between, the command merges those too and tries\n" +
	"again, up to 12 times with a short random wait.\n\n" +
	"--notes-branch pushes to the branch git-attributed/notes. The pre-push\n" +
	"hook that setup --notes-branch installs runs the command this way.\n" +
	"--url names the push URL when it differs from the remote's name.\n" +
	"Notes that conflict change nothing, as with merge-notes, and exit 1."

func runPushNotes(env *Env, command *command, args []string) (int, error) {
	flags := flag.NewFlagSet(command.name, flag.ContinueOnError)
	var output strings.Builder
	flags.SetOutput(&output)
	remote := flags.String("remote", "", "remote to push to")
	url := flags.String("url", "", "push URL; defaults to the remote")
	onBranch := flags.Bool("notes-branch", false, "push to the git-attributed/notes branch")
	if err := flags.Parse(args); err != nil {
		return flagError(env, command, output.String(), err)
	}
	if flags.NArg() != 0 {
		return commandUsageError(env, command, fmt.Errorf("push-notes takes no arguments, got %q", flags.Arg(0)))
	}
	if *remote == "" {
		return commandUsageError(env, command, errors.New("push-notes needs --remote"))
	}
	repo, err := discoverForEnv(env)
	if err != nil {
		return operationalError(env, command.name, err)
	}
	target := gitcmd.NotesOnRef
	if *onBranch {
		target = gitcmd.NotesOnBranch
	}
	result, err := provenance.PushNotes(repo, provenance.PushNotesOptions{
		Remote: cmp.Or(*url, *remote),
		Target: target,
	})
	writeWarnings(env, result.Merge.Warnings)
	if errors.Is(err, gitcmd.ErrNotesConflict) {
		fmt.Fprintf(env.Stderr, notesConflictHelp, command.name, err, pushURLSource(*remote), result.Source.Ref())
		return ExitFailure, fmt.Errorf("git-attributed %s: %w", command.name, err)
	}
	if err != nil {
		return operationalError(env, command.name, err)
	}
	if result.Merge.FastForwarded || result.Merge.Merged {
		fmt.Fprintf(env.Stdout, "git-attributed: merged remote attribution notes, %d added\n", result.Merge.Added)
	}
	return ExitSuccess, nil
}
