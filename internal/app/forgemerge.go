package app

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/amichne/attributed/internal/forge"
)

const forgeMergeUsage = "Usage: git-attributed forge-merge --source REV --target REV [--mode auto|squash|rebase] [--json]\n\n" +
	"Write attribution notes for the commits a forge created when it merged a\n" +
	"pull request. --source names the pull request's last commit. --target\n" +
	"names the squash or merge commit, or the last commit of a rebase merge.\n" +
	"The notes are reprojected from the pull request's own notes, so fetch\n" +
	"refs/notes/attributed first. auto tells squash and rebase merges apart\n" +
	"by patch ID; a merge commit is always handled as one. Lines the target\n" +
	"branch changed meanwhile keep the attribution of its notes, and lines no\n" +
	"note explains are untracked.\n\n" +
	"Only notes change: local checkpoints and state are left alone. A\n" +
	"different existing note on a target commit is never replaced. Push\n" +
	"refs/notes/attributed afterward to share the notes. The GitHub Action in\n" +
	"amichne/attributed runs this after each merged pull request."

func runForgeMerge(env *Env, command *command, args []string) (int, error) {
	flags := flag.NewFlagSet(command.name, flag.ContinueOnError)
	var output strings.Builder
	flags.SetOutput(&output)
	source := flags.String("source", "", "last commit of the merged pull request")
	target := flags.String("target", "", "squash or merge commit, or last rebased commit")
	mode := flags.String("mode", forge.ModeAuto, "auto, squash, or rebase")
	asJSON := flags.Bool("json", false, "print one JSON object")
	if err := flags.Parse(args); err != nil {
		return flagError(env, command, output.String(), err)
	}
	if flags.NArg() != 0 {
		return commandUsageError(env, command, errors.New("forge-merge takes no positional arguments"))
	}
	if *source == "" || *target == "" {
		return commandUsageError(env, command, errors.New("--source and --target are required"))
	}
	switch *mode {
	case forge.ModeAuto, forge.ModeSquash, forge.ModeRebase:
	default:
		return commandUsageError(env, command, errors.New("--mode must be auto, squash, or rebase"))
	}
	repo, err := discoverForEnv(env)
	if err != nil {
		return operationalError(env, command.name, err)
	}
	result, err := forge.Reconstruct(repo, forge.Options{Source: *source, Target: *target, Mode: *mode})
	if err != nil {
		return operationalError(env, command.name, err)
	}
	if *asJSON {
		if err := writeJSON(env, result); err != nil {
			return operationalError(env, command.name, err)
		}
		return ExitSuccess, nil
	}
	writeWarnings(env, result.Warnings)
	fmt.Fprintf(env.Stdout, "%s merge: wrote %d notes from %d source commits\n",
		result.Mode, result.Written, result.SourceCommits)
	return ExitSuccess, nil
}
