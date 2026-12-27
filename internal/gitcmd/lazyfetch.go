package gitcmd

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/amichne/attributed/internal/model"
)

// ErrObjectNotLocal reports a Git read that failed in a partial clone while
// AvoidLazyFetch was in effect, because an object it needed was never
// downloaded.
var ErrObjectNotLocal = errors.New("object is not in this partial clone")

// AvoidLazyFetch makes the Git commands of this Repo read only objects that
// are already here, until the returned function restores the previous
// setting. In a partial clone, Git otherwise downloads every missing tree or
// blob it reads, one round trip at a time, and a history walk in a treeless
// clone downloads nearly every tree the repository has. A command that fails
// in a partial clone meanwhile returns an error that wraps
// ErrObjectNotLocal.
//
// Call it before StartBatch, because the batch process keeps the
// environment it started with. Git before 2.44 ignores GIT_NO_LAZY_FETCH
// and fetches as before.
func (repo *Repo) AvoidLazyFetch() func() {
	previous := repo.localOnly
	repo.localOnly = true
	if repo.partialClone == nil {
		partial := repo.isPartialClone()
		repo.partialClone = &partial
	}
	return func() { repo.localOnly = previous }
}

// isPartialClone reports whether a remote can supply missing objects. A
// clone made with --filter marks its remote with remote.<name>.promisor;
// older Git records extensions.partialClone instead.
func (repo *Repo) isPartialClone() bool {
	out, err := repo.run("read partial clone settings", nil,
		"config", "--get-regexp", `^(extensions\.partialclone|remote\..*\.promisor)$`)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		value = strings.ToLower(strings.TrimSpace(value))
		if key == "extensions.partialclone" && value != "" {
			return true
		}
		if strings.HasSuffix(key, ".promisor") && (value == "true" || value == "yes" || value == "on" || value == "1") {
			return true
		}
	}
	return false
}

// commandEnvironment is the environment of every local Git command.
func (repo *Repo) commandEnvironment() []string {
	env := append(gitEnvironment(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ATTRIBUTED_NESTED=1",
		"LC_ALL=C",
	)
	if repo.localOnly {
		env = append(env, "GIT_NO_LAZY_FETCH=1")
	}
	return env
}

// notLocal reports whether a failed command more likely lacked an object
// than hit a real error. With lazy fetching off, Git reports a missing tree
// or blob as a fatal error, exit status 128, and its wording differs by
// command and release, so the exit status in a partial clone decides.
func (repo *Repo) notLocal(exitCode int) bool {
	return repo.localOnly && repo.partialClone != nil && *repo.partialClone && exitCode == 128
}

// NotesStart returns the commit time of the oldest root commit of
// refs/notes/attributed: when this repository's first attribution note was
// written, in this clone or in the clone whose notes it merged. found is
// false while there are no notes. Notes history is always complete, so this
// reads nothing a partial clone lacks.
func (repo *Repo) NotesStart() (start time.Time, found bool, err error) {
	if _, exists, err := repo.RefValue(attributedNotesRef); err != nil || !exists {
		return time.Time{}, false, err
	}
	out, err := repo.run("read notes history roots", nil,
		"rev-list", "--max-parents=0", "--format=%ct", "--no-commit-header", attributedNotesRef)
	if err != nil {
		return time.Time{}, false, err
	}
	for _, field := range strings.Fields(string(out)) {
		seconds, err := strconv.ParseInt(field, 10, 64)
		if err != nil {
			return time.Time{}, false, fmt.Errorf("git returned an invalid notes commit time %q", field)
		}
		if when := time.Unix(seconds, 0); !found || when.Before(start) {
			start, found = when, true
		}
	}
	return start, found, nil
}

// CommitText is one commit with its committer time and message.
type CommitText struct {
	Commit  string
	Time    time.Time
	Message string
}

// FirstParentTexts returns up to limit commits on the first-parent history
// of start, newest first, with their committer times and messages. It reads
// commits only, never trees, so it costs no download in a partial clone.
func (repo *Repo) FirstParentTexts(start string, limit int) ([]CommitText, error) {
	if !model.ValidObjectID(start) {
		return nil, errors.New("invalid start commit object ID")
	}
	if limit <= 0 {
		return nil, nil
	}
	out, err := repo.run("read first-parent commits", nil,
		"log", "--first-parent", "--max-count="+strconv.Itoa(limit),
		"--no-notes", "--no-show-signature", "--no-patch", "-z",
		"--format=%H%x00%ct%x00%B", start, "--")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(fields)%3 != 0 {
		return nil, errors.New("git returned malformed first-parent commits")
	}
	var commits []CommitText
	for ; len(fields) > 0; fields = fields[3:] {
		seconds, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || !model.ValidObjectID(fields[0]) {
			return nil, errors.New("git returned an invalid first-parent commit")
		}
		commits = append(commits, CommitText{Commit: fields[0], Time: time.Unix(seconds, 0), Message: fields[2]})
	}
	return commits, nil
}
