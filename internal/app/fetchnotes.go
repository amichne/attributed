package app

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/provenance"
)

const fetchNotesUsage = "Usage: git-attributed fetch-notes [--remote NAME] [--if-missing] [--notes-branch]\n\n" +
	"Fetch refs/notes/attributed from a remote and merge it into local notes\n" +
	"the way the pre-push hook does: remote notes only add notes for commits\n" +
	"that have none. The remote defaults to the current branch's upstream.\n" +
	"Notes that setup --notes-branch put on the git-attributed/notes branch\n" +
	"are merged too.\n\n" +
	"--if-missing fetches only when the upstream commit is in HEAD's history\n" +
	"and has no note yet, at most three times per upstream commit and a\n" +
	"minute apart, and never fails. The Git hooks run it this way after a\n" +
	"pull, a rebase, or a commit, so the commits a pull brought carry their\n" +
	"notes before the next commit builds on them.\n\n" +
	"When the upstream commit still has no note, as for a squash, rebase, or\n" +
	"merge commit GitHub made, which runs no hooks, --if-missing writes the\n" +
	"notes that the pull request's notes resolve exactly and pushes them to\n" +
	"the remote. A commit with a file that does not resolve gets no note.\n" +
	"--notes-branch pushes them to the git-attributed/notes branch.\n\n" +
	"--if-missing also fetches when your own fetch brought a new commit of\n" +
	"that branch. Without --notes-branch it then pushes the merged notes to\n" +
	"refs/notes/attributed and deletes the branch, unless another clone\n" +
	"pushed to it in between."

func runFetchNotes(env *Env, command *command, args []string) (int, error) {
	flags := flag.NewFlagSet(command.name, flag.ContinueOnError)
	var output strings.Builder
	flags.SetOutput(&output)
	remote := flags.String("remote", "", "remote to fetch from; defaults to the upstream remote")
	ifMissing := flags.Bool("if-missing", false, "fetch only when the upstream commit has no note")
	onBranch := flags.Bool("notes-branch", false, "push notes to the git-attributed/notes branch")
	if err := flags.Parse(args); err != nil {
		return flagError(env, command, output.String(), err)
	}
	if flags.NArg() != 0 {
		return commandUsageError(env, command, fmt.Errorf("fetch-notes takes no arguments, got %q", flags.Arg(0)))
	}
	repo, err := discoverForEnv(env)
	if err != nil {
		if *ifMissing {
			return ExitSuccess, nil
		}
		return operationalError(env, command.name, err)
	}
	result, err := provenance.FetchNotes(repo, provenance.FetchNotesOptions{
		Remote:    *remote,
		IfMissing: *ifMissing,
		OnBranch:  *onBranch,
		Now:       time.Now(),
	})
	writeWarnings(env, result.Merge.Warnings)
	if errors.Is(err, gitcmd.ErrNoRemoteNotes) {
		// Before anyone pushes notes there is nothing to fetch, which a
		// hook need not mention.
		if !*ifMissing {
			fmt.Fprintf(env.Stdout, "git-attributed: %s has no attribution notes yet\n", result.Remote)
		}
		return ExitSuccess, nil
	}
	if err != nil {
		if *ifMissing {
			// A hook must not fail the pull or commit that ran it. The
			// pre-push hook stops on a conflict and prints the merge steps.
			fmt.Fprintf(env.Stderr, "git-attributed: skipped attribution notes fetch: %v\n", err)
			return ExitSuccess, nil
		}
		if errors.Is(err, gitcmd.ErrNotesConflict) {
			fmt.Fprintf(env.Stderr, notesConflictHelp, command.name, err, pushURLSource(result.Remote), result.Source.Ref())
			return ExitFailure, fmt.Errorf("git-attributed %s: %w", command.name, err)
		}
		if errors.Is(err, provenance.ErrNoUpstream) {
			return commandUsageError(env, command, err)
		}
		return operationalError(env, command.name, err)
	}
	if result.Skipped != "" {
		return ExitSuccess, nil
	}
	if result.Merge.FastForwarded || result.Merge.Merged {
		fmt.Fprintf(env.Stdout, "git-attributed: fetched attribution notes from %s, %d added\n",
			result.Remote, result.Merge.Added)
	} else if !*ifMissing {
		fmt.Fprintf(env.Stdout, "git-attributed: attribution notes from %s are already merged\n", result.Remote)
	}
	writeWarnings(env, result.Backfill.Warnings)
	if backfilled := len(result.Backfill.Commits); backfilled > 0 {
		pushed := "kept them locally"
		if result.Pushed {
			pushed = "pushed them to " + result.Remote
		}
		fmt.Fprintf(env.Stdout, "git-attributed: wrote attribution notes for %d merged commits from their pull request notes and %s\n",
			backfilled, pushed)
	}
	return ExitSuccess, nil
}
