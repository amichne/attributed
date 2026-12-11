package gitcmd

import (
	"bytes"
	"errors"
	"strconv"
	"strings"

	"github.com/amichne/attributed/internal/model"
)

// CommitSummary is one row of first-parent history. Parent is empty at a root.
type CommitSummary struct {
	ID, Parent, Date, Author, Subject string
}

// RecentCommits reads commit metadata in one pass, without formatting notes
// or signatures into the subjects.
func (repo *Repo) RecentCommits(start string, limit int) ([]CommitSummary, error) {
	if !model.ValidObjectID(start) || limit < 1 {
		return nil, errors.New("invalid history start or limit")
	}
	out, err := repo.run("read commit history", nil, "log", "--first-parent",
		"--max-count="+strconv.Itoa(limit), "--no-notes", "--no-show-signature",
		"--format=%H%x00%P%x00%cs%x00%an%x00%s", "-z", start, "--")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	var commits []CommitSummary
	for len(fields) > 0 {
		if len(fields) < 5 || len(fields[0]) < 8 || !model.ValidObjectID(fields[0]) {
			return nil, errors.New("malformed commit history")
		}
		parent, _, _ := strings.Cut(fields[1], " ")
		commits = append(commits, CommitSummary{fields[0], parent, fields[2], fields[3], fields[4]})
		fields = fields[5:]
	}
	return commits, nil
}

// Addition is a run of new line numbers in a committed text blob.
type Addition struct {
	Path, Blob   string
	Start, Count int
}

// Additions uses zero-context hunks so the new side names exactly the
// lines Git counts as additions. Rename detection avoids crediting moves.
func (repo *Repo) Additions(commit CommitSummary) ([]Addition, error) {
	if !model.ValidObjectID(commit.ID) || commit.Parent != "" && !model.ValidObjectID(commit.Parent) {
		return nil, errors.New("invalid commit or parent")
	}
	args := []string{"diff-tree", "-r", "-M", "--no-commit-id", "--no-ext-diff", "--no-textconv",
		"--ignore-submodules=all", "--no-color", "--full-index", "--dst-prefix=b/",
		"--unified=0", "--inter-hunk-context=0"}
	if commit.Parent == "" {
		// A shallow boundary looks like a root in git log. Treating it as
		// one would credit every inherited line to this commit.
		raw, err := repo.run("check root commit", nil, catFile, "commit", commit.ID)
		if err != nil {
			return nil, err
		}
		_, rest, _ := bytes.Cut(raw, []byte("\n"))
		if bytes.HasPrefix(rest, []byte("parent ")) {
			return nil, errors.New("first parent is outside the local history")
		}
		args = append(args, "--root")
	} else {
		args = append(args, commit.Parent)
	}
	out, err := repo.run("read added lines", nil, append(args, commit.ID, "--")...)
	if err != nil {
		return nil, err
	}
	return parseAdditions(out)
}

func parseAdditions(patch []byte) ([]Addition, error) {
	var adds []Addition
	var path, blob string
	inHunk := false
	for line := range bytes.Lines(patch) {
		switch {
		case bytes.HasPrefix(line, []byte("diff --git ")):
			path, blob, inHunk = "", "", false
		case !inHunk && bytes.HasPrefix(line, []byte("index ")):
			_, ids, _ := strings.Cut(string(line), "..")
			blob, _, _ = strings.Cut(strings.TrimSpace(ids), " ")
		case !inHunk && bytes.HasPrefix(line, []byte("+++ ")):
			name := strings.TrimRight(string(line[4:]), "\t\n")
			if strings.HasPrefix(name, `"`) {
				var err error
				name, err = strconv.Unquote(name)
				if err != nil {
					return nil, err
				}
			}
			path = strings.TrimPrefix(name, "b/")
		case bytes.HasPrefix(line, []byte("@@ ")):
			inHunk = true
			_, right, _ := strings.Cut(string(line), " +")
			span, _, _ := strings.Cut(right, " ")
			first, size, multiple := strings.Cut(span, ",")
			start, err := strconv.Atoi(first)
			if err != nil || path == "" || !model.ValidObjectID(blob) {
				return nil, errors.New("malformed diff hunk")
			}
			count := 1
			if multiple {
				count, err = strconv.Atoi(size)
				if err != nil {
					return nil, err
				}
			}
			if count > 0 {
				adds = append(adds, Addition{path, blob, start, count})
			}
		}
	}
	return adds, nil
}
