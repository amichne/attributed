// Package ledgercmd shares the ledger command line between the launcher and
// the optional viewer. Help and invalid flags must never trigger a download.
package ledgercmd

import (
	"errors"
	"flag"
	"io"
	"strings"
)

const Usage = `Usage: git-attributed ledger [--limit N] [--filter all|attributed|unattributed]
                             [--author TEXT] [--harness TEXT] [--model TEXT]
                             [--search TEXT] [--plain]
       git-attributed ledger --commit REV [--plain]

Browse the last 50 first-parent commits and their added lines. Filters
match case-insensitive substrings within that window. Search matches the
commit ID, subject, author, harness or model. --commit opens one commit.

Move with arrows or j/k, Enter to inspect, Tab to cycle coverage, / to
search, Esc to go back or clear filters, q to quit. --plain prints text,
as does redirecting input or output.

First use downloads the matching viewer from GitHub and checks its SHA-256.
Set GIT_ATTRIBUTED_LEDGER to an absolute executable path to use a local build.`

type Options struct {
	Limit                                          int
	Filter, Author, Harness, Model, Search, Commit string
	Plain                                          bool
}

func Parse(args []string) (Options, error) {
	var o Options
	fs := flag.NewFlagSet("ledger", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.IntVar(&o.Limit, "limit", 50, "")
	fs.StringVar(&o.Filter, "filter", "all", "")
	fs.StringVar(&o.Author, "author", "", "")
	fs.StringVar(&o.Harness, "harness", "", "")
	fs.StringVar(&o.Model, "model", "", "")
	fs.StringVar(&o.Search, "search", "", "")
	fs.StringVar(&o.Commit, "commit", "", "")
	fs.BoolVar(&o.Plain, "plain", false, "")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() != 0 {
		return o, errors.New("use --commit REV to open a commit")
	}
	if o.Limit <= 0 {
		return o, errors.New("--limit must be positive")
	}
	switch o.Filter {
	case "all", "attributed", "unattributed":
	default:
		return o, errors.New("--filter must be all, attributed or unattributed")
	}
	if strings.HasPrefix(o.Commit, "-") {
		return o, errors.New("invalid --commit revision")
	}
	var err error
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "commit" && o.Commit == "" {
			err = errors.New("--commit needs a revision")
		}
		if o.Commit != "" && f.Name != "commit" && f.Name != "plain" {
			err = errors.New("--commit cannot be combined with list options")
		}
	})
	return o, err
}
