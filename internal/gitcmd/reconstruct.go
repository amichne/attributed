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

// PathChanges returns up to limit commits on the first-parent history of
// start that changed path against their first parent, newest first.
func (repo *Repo) PathChanges(start, path string, limit int) ([]string, error) {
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
	out, err := repo.run(pathChangesOp, nil,
		"rev-list", "--first-parent", "--max-count="+strconv.Itoa(limit), start, "--", ":(literal)"+path)
	if err != nil {
		return nil, err
	}
	var commits []string
	for _, line := range strings.Fields(string(out)) {
		if !model.ValidObjectID(line) {
			return nil, errors.New("git returned invalid history object ID")
		}
		commits = append(commits, line)
	}
	return commits, nil
}

// CanMergeBlobs reports whether this Git's merge-file takes object IDs.
func (repo *Repo) CanMergeBlobs() bool {
	major, minor, err := repo.Version()
	return err == nil && (major > 2 || major == 2 && minor >= mergeFileMinor)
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
	out, err := repo.run(mergeBlobsOp, nil,
		"merge-file", "--object-id", "-p", "--diff-algorithm=histogram", current, base, other)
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
