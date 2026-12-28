package gitcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/amichne/attributed/internal/model"
)

// networkVariables are the Git variables that choose how Git reaches a
// remote. The fetch keeps them, so it connects the way the user's own pull
// did, while every other GIT_ variable from the hook stays out.
var networkVariables = map[string]bool{
	"GIT_SSH":           true,
	"GIT_SSH_COMMAND":   true,
	"GIT_SSH_VARIANT":   true,
	"GIT_ASKPASS":       true,
	"GIT_PROXY_COMMAND": true,
	"GIT_SSL_CAINFO":    true,
	"GIT_SSL_CAPATH":    true,
}

// networkTimeout bounds one fetch or push of the attribution notes.
var networkTimeout = commandTimeout

// ErrNoRemoteNotes reports a remote that has no attribution notes where the
// fetch looked, as before anyone pushed notes to it.
var ErrNoRemoteNotes = errors.New("no attribution notes")

// ErrNotesMoved reports a push that the remote refused because another clone
// pushed its notes after the last fetch.
var ErrNotesMoved = errors.New("the remote notes moved")

// movedMessages are the reasons Git gives for a push that lost such a race.
// The first two come from the client, the others from a remote that
// compares the old value while it updates the ref.
var movedMessages = []string{
	"(fetch first)",
	"(non-fast-forward)",
	"cannot lock ref",
	"failed to update ref",
	"incorrect old value",
}

// RemoteNotes names where a remote keeps attribution notes. Its values are
// NotesOnRef and NotesOnBranch.
type RemoteNotes struct{ ref string }

var (
	// NotesOnRef is refs/notes/attributed, the default.
	NotesOnRef = RemoteNotes{ref: attributedNotesRef}
	// NotesOnBranch is a branch with the same history, for pushes through
	// a Git proxy that accepts nothing but branches, such as the one of a
	// Claude Code cloud session.
	NotesOnBranch = RemoteNotes{ref: "refs/heads/git-attributed/notes"}
)

// Ref returns the full name of the ref on the remote.
func (notes RemoteNotes) Ref() string { return notes.ref }

// EveryRemoteNotes lists the places to read notes from. NotesOnRef comes
// first, so its notes win over a different backfilled note on the branch.
func EveryRemoteNotes() []RemoteNotes { return []RemoteNotes{NotesOnRef, NotesOnBranch} }

// Upstream returns the remote and the commit that the current branch tracks.
// found is false on a detached HEAD, on a branch without an upstream, and
// for an upstream that is another local branch.
func (repo *Repo) Upstream() (remote, commit string, found bool, err error) {
	branch, attached, err := repo.CurrentBranchRef()
	if err != nil || !attached {
		return "", "", false, err
	}
	out, err := repo.run("read upstream", nil,
		"for-each-ref", "--format=%(upstream:remotename)%00%(upstream)", "--", branch)
	if err != nil {
		return "", "", false, err
	}
	remote, upstreamRef, _ := strings.Cut(strings.TrimRight(string(out), "\n"), "\x00")
	if remote == "" || remote == "." || upstreamRef == "" {
		return "", "", false, nil
	}
	commit, found, err = repo.RefValue(upstreamRef)
	if err != nil || !found {
		return "", "", false, err
	}
	return remote, commit, true, nil
}

// FetchNotes fetches the notes at source on remote into RemoteNotesRef,
// where MergeRemoteNotes merges it, with the same protections as the
// pre-push hook: fetch.fsckObjects rejects malformed objects, the empty
// --refmap keeps a configured notes refspec from overwriting local notes,
// and --no-filter brings the note blobs into a partial clone. A remote
// without attribution notes returns ErrNoRemoteNotes.
func (repo *Repo) FetchNotes(remote string, source RemoteNotes) error {
	if remote == "" || strings.HasPrefix(remote, "-") || strings.ContainsAny(remote, "\x00\n\r") {
		return fmt.Errorf("invalid remote %q", shownRemote(remote))
	}
	ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
	defer cancel()
	command := repo.command(ctx,
		"-c", "fetch.fsckObjects=true",
		"fetch", "--quiet", "--no-tags", "--no-recurse-submodules",
		"--no-write-fetch-head", "--no-auto-maintenance", "--no-filter", "--refmap=",
		"--", remote, "+"+source.Ref()+":"+RemoteNotesRef)
	command.Env = append(networkEnvironment(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ATTRIBUTED_NESTED=1",
		"LC_ALL=C",
	)
	stderr := limitedBuffer{limit: maxOutputBytes}
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() != nil {
		return fmt.Errorf("fetch attribution notes from %s timed out: %w", shownRemote(remote), ctx.Err())
	}
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		// LC_ALL=C keeps this message in English.
		if strings.Contains(message, "couldn't find remote ref "+source.Ref()) {
			return fmt.Errorf("%w on %s", ErrNoRemoteNotes, shownRemote(remote))
		}
		if message == "" {
			message = err.Error()
		}
		return errors.New("fetch attribution notes from " + shownRemote(remote) + ": " + hideRemote(message, remote))
	}
	return nil
}

// PushNotes pushes the local notes to target on remote without forcing, the way
// the pre-push hook does, and without running hooks. Remote notes that moved
// since the last fetch reject the push with ErrNotesMoved; fetching and merging
// them first lets it pass. It returns the notes commit it pushed, which stays
// the same when another command moves the local notes during the push.
func (repo *Repo) PushNotes(remote string, target RemoteNotes) (string, error) {
	pushed, found, err := repo.RefValue(attributedNotesRef)
	if err != nil {
		return "", err
	}
	if !found {
		return "", errors.New("no local attribution notes to push")
	}
	output, err := repo.pushNotesRef(remote, pushed+":"+target.Ref())
	if err == nil {
		return pushed, nil
	}
	for _, moved := range movedMessages {
		if strings.Contains(output, moved) {
			return "", fmt.Errorf("push attribution notes to %s: %w", shownRemote(remote), ErrNotesMoved)
		}
	}
	return "", err
}

// DeleteNotesBranch deletes NotesOnBranch on remote while it still points to
// tip. A branch that moved or is gone returns an error and stays as it is.
func (repo *Repo) DeleteNotesBranch(remote, tip string) error {
	if !model.ValidObjectID(tip) {
		return errors.New("invalid notes branch object ID")
	}
	branch := NotesOnBranch.Ref()
	_, err := repo.pushNotesRef(remote, ":"+branch, "--force-with-lease="+branch+":"+tip)
	return err
}

// pushNotesRef pushes one refspec without running hooks. When Git fails, it
// also returns what Git wrote, for the caller to classify.
func (repo *Repo) pushNotesRef(remote, refspec string, options ...string) (string, error) {
	if remote == "" || strings.HasPrefix(remote, "-") || strings.ContainsAny(remote, "\x00\n\r") {
		return "", fmt.Errorf("invalid remote %q", shownRemote(remote))
	}
	ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
	defer cancel()
	args := append([]string{"push", "--quiet", "--no-verify"}, options...)
	command := repo.command(ctx, append(args, "--", remote, refspec)...)
	command.Env = append(networkEnvironment(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ATTRIBUTED_NESTED=1",
		"LC_ALL=C",
	)
	stderr := limitedBuffer{limit: maxOutputBytes}
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() != nil {
		return "", fmt.Errorf("push attribution notes to %s timed out: %w", shownRemote(remote), ctx.Err())
	}
	if err == nil {
		return "", nil
	}
	output := strings.TrimSpace(stderr.String())
	message, _, _ := strings.Cut(output, "\n")
	if message == "" {
		message = err.Error()
	}
	return output, errors.New("push attribution notes to " + shownRemote(remote) + ": " + hideRemote(message, remote))
}

// shownRemote returns a remote for a message. The pre-push hook passes the push
// URL, which can hold a user name, a password, or a token.
func shownRemote(remote string) string {
	scheme, rest, isURL := strings.Cut(remote, "://")
	if !isURL {
		return remote
	}
	authority, path, _ := strings.Cut(rest, "/")
	return scheme + "://" + authority[strings.LastIndex(authority, "@")+1:] + "/" + path
}

// hideRemote replaces a remote that Git repeats in its message.
func hideRemote(message, remote string) string {
	return strings.ReplaceAll(message, remote, shownRemote(remote))
}

func networkEnvironment() []string {
	result := gitEnvironment()
	for _, value := range os.Environ() {
		name, _, _ := strings.Cut(value, "=")
		if networkVariables[strings.ToUpper(name)] {
			result = append(result, value)
		}
	}
	return result
}
