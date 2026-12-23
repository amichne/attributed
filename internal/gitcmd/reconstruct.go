package gitcmd

import (
	"errors"
	"strconv"
	"strings"

	"github.com/amichne/attributed/internal/model"
)

const (
	pathChangesOp = "list commits that changed a path"
	mergeBlobsOp  = "merge blobs"
)

// mergeFileMinor is the first Git 2.x release whose merge-file takes object
// IDs.
const mergeFileMinor = 43

// mergeFileAlgorithmMinor is the first Git 2.x release whose merge-file takes
// --diff-algorithm. Git 2.43 always uses its default algorithm.
const mergeFileAlgorithmMinor = 44

// PathVersion is a commit that changed a file against its first parent and
// the file's path in that commit.
type PathVersion struct {
	Commit string
	Path   string
	// Added is true when the commit created the file, so no older
	// version exists.
	Added bool
}

// pathHistoryWindow bounds the first-parent commits PathHistory reads. Its
// limit counts commits that changed the file, so a file nobody touched for
// a long time would otherwise make Git read the tree of every commit back
// to the file's creation, and download each of them in a treeless clone.
const pathHistoryWindow = 1000

// PathHistory returns up to limit commits on the first-parent history of
// start that changed path against their first parent, newest first. It
// follows renames, so each entry carries the path the file had in that
// commit, and ends at the commit that created the file, by adding or by
// copying it, or at the last of the pathHistoryWindow commits it reads.
func (repo *Repo) PathHistory(start, path string, limit int) ([]PathVersion, error) {
	return repo.pathHistory(start, path, limit, pathHistoryWindow)
}

func (repo *Repo) pathHistory(start, path string, limit, window int) ([]PathVersion, error) {
	if !model.ValidObjectID(start) {
		return nil, errors.New("invalid start commit object ID")
	}
	path, err := NormalizePath(path)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, nil
	}
	args := []string{
		"-c", "log.showSignature=false", "-c", "core.quotePath=false",
		"log", "--first-parent", "--follow", "-M", "-z", "--no-color", "--no-ext-diff",
		"--format=%H", "--name-status", "--max-count=" + strconv.Itoa(limit),
		start,
	}
	// The window's first excluded commit comes from commits alone, which
	// every partial clone has, so finding it reads no tree.
	out, err := repo.run(pathChangesOp, nil,
		"rev-list", "--first-parent", "--skip="+strconv.Itoa(window), "--max-count=1", start)
	if err != nil {
		return nil, err
	}
	if boundary := strings.TrimSpace(string(out)); boundary != "" {
		if !model.ValidObjectID(boundary) {
			return nil, errors.New("git returned an invalid path history boundary")
		}
		args = append(args, "^"+boundary)
	}
	out, err = repo.run(pathChangesOp, nil, append(args, "--", ":(literal)"+path)...)
	if err != nil {
		return nil, err
	}
	return parsePathHistory(string(out))
}

// parsePathHistory reads log -z --format=%H --name-status output: a commit
// ID, then a status that starts with a newline, then one path, or two for
// a rename or copy, all NUL-terminated.
func parsePathHistory(out string) ([]PathVersion, error) {
	fields := strings.Split(out, "\x00")
	var versions []PathVersion
	for index := 0; index < len(fields); index++ {
		field := fields[index]
		switch {
		case field == "" || field == "\n":
			continue
		case strings.HasPrefix(field, "\n"):
			status := field[1:]
			if len(versions) == 0 || versions[len(versions)-1].Path != "" || status == "" {
				return nil, errors.New("git returned an invalid path history")
			}
			count := 1
			if status[0] == 'R' || status[0] == 'C' {
				count = 2
			}
			if index+count >= len(fields) {
				return nil, errors.New("git returned a truncated path history")
			}
			index += count
			last := &versions[len(versions)-1]
			last.Path = fields[index]
			// --follow also follows copies. A copy starts a new file, whose
			// source's history is not its own.
			if status[0] == 'A' || status[0] == 'C' {
				last.Added = true
				return versions, nil
			}
		case model.ValidObjectID(field):
			if len(versions) > 0 && versions[len(versions)-1].Path == "" {
				return nil, errors.New("git returned a path history entry without a path")
			}
			versions = append(versions, PathVersion{Commit: field})
		default:
			return nil, errors.New("git returned an invalid path history")
		}
	}
	if len(versions) > 0 && versions[len(versions)-1].Path == "" {
		return nil, errors.New("git returned a path history entry without a path")
	}
	return versions, nil
}

// CanMergeBlobs reports whether this Git's merge-file takes object IDs.
func (repo *Repo) CanMergeBlobs() bool {
	major, minor, err := repo.Version()
	return err == nil && atLeastGit2(major, minor, mergeFileMinor)
}

func atLeastGit2(major, minor, wantMinor int) bool {
	return major > 2 || major == 2 && minor >= wantMinor
}

// mergeFileArgs is the merge-file command this Git version accepts. The
// algorithm only decides how often a merge is clean: a caller accepts the
// content by its hash, so a different choice never attributes a wrong line.
func mergeFileArgs(major, minor int, current, base, other string) []string {
	args := []string{"merge-file", "--object-id", "-p"}
	if atLeastGit2(major, minor, mergeFileAlgorithmMinor) {
		args = append(args, "--diff-algorithm=histogram")
	}
	return append(args, current, base, other)
}

// MergeBlobs runs a three-way merge of blob objects the way Git merges file
// content, applying the change from base to other on top of current. It
// writes no object. clean is false when the merge conflicts; the content is
// then nil.
func (repo *Repo) MergeBlobs(current, base, other string) (content []byte, clean bool, err error) {
	for _, oid := range []string{current, base, other} {
		if !model.ValidObjectID(oid) {
			return nil, false, errors.New("invalid blob object ID")
		}
	}
	major, minor, err := repo.Version()
	if err != nil {
		return nil, false, err
	}
	out, err := repo.run(mergeBlobsOp, nil, mergeFileArgs(major, minor, current, base, other)...)
	if err == nil {
		return out, true, nil
	}
	// merge-file exits with the number of conflicts, and with a negative
	// status, which the shell sees as 255, when it fails.
	var commandErr *CommandError
	if errors.As(err, &commandErr) && commandErr.ExitCode > 0 && commandErr.ExitCode < 128 {
		return nil, false, nil
	}
	return nil, false, err
}
