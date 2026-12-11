// Command git-attributed-ledger is the optional terminal viewer.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/ledgercmd"
	"golang.org/x/term"
)

func main() {
	o, err := ledgercmd.Parse(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fmt.Println(ledgercmd.Usage)
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "git-attributed ledger:", err)
		os.Exit(2)
	}
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "git-attributed ledger:", printable(err.Error()))
		os.Exit(1)
	}
}

func run(o ledgercmd.Options) error {
	repo, err := gitcmd.Discover(".")
	if err != nil {
		return err
	}
	if o.Plain || os.Getenv("TERM") == "dumb" || !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		rows, err := history(repo, o)
		if err != nil {
			return err
		}
		return plain(os.Stdout, rows, o)
	}
	return browse(repo, o)
}
