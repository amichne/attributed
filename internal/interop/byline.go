package interop

import (
	"errors"
	"fmt"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/notes"
)

// BylineNotesRef is the canonical note namespace of upstream git-byline.
// git-byline wrote note versions 1 through 4; Attributed reads and writes
// only version 4, under refs/notes/attributed.
const BylineNotesRef = "refs/notes/byline"

const attributedNotesRef = "refs/notes/attributed"

// ImportByline upgrades git-byline notes to the current note version and
// writes them to refs/notes/attributed. Each note must match its commit's
// blobs and line counts. An existing different attributed note is never
// replaced, except a note that an earlier import copied unchanged from
// refs/notes/byline, which is replaced with its upgrade.
func ImportByline(repo *gitcmd.Repo, revisionRange string, dryRun bool) (ImportResult, error) {
	if repo == nil {
		return ImportResult{}, errors.New("interop repository is nil")
	}
	commits, err := importCommits(repo, revisionRange)
	if err != nil {
		return ImportResult{}, err
	}
	result := ImportResult{}
	for _, commit := range commits {
		source, found, err := repo.ReadNoteRef(BylineNotesRef, commit)
		if err != nil {
			return result, fmt.Errorf("read git-byline note on %s: %w", commit, err)
		}
		if !found {
			continue
		}
		upgraded, err := upgradeBylineNote(repo, commit, source)
		if err != nil {
			result.Skipped++
			result.Warnings = append(result.Warnings, fmt.Sprintf("skipped git-byline note on %s: %v", commit, err))
			continue
		}
		existing, exists, err := repo.ReadNoteRef(attributedNotesRef, commit)
		if err != nil {
			return result, fmt.Errorf("read attributed note on %s: %w", commit, err)
		}
		switch {
		case exists && sameNoteBytes(existing, upgraded):
			continue
		case exists && sameNoteBytes(existing, source):
			if !dryRun {
				replaced, err := repo.ReplaceNoteRefIfEqual(attributedNotesRef, commit, existing, upgraded)
				if err != nil {
					return result, fmt.Errorf("upgrade attributed note on %s: %w", commit, err)
				}
				if !replaced {
					result.Skipped++
					result.Warnings = append(result.Warnings,
						fmt.Sprintf("skipped %s: attributed note changed during import", commit))
					continue
				}
			}
		case exists:
			result.Skipped++
			result.Warnings = append(result.Warnings,
				fmt.Sprintf("skipped %s: existing attributed note is different", commit))
			continue
		case !dryRun:
			if err := repo.WriteNoteRef(attributedNotesRef, commit, upgraded); err != nil {
				if isDifferentNoteConflict(err) {
					result.Skipped++
					result.Warnings = append(result.Warnings,
						fmt.Sprintf("skipped %s: existing attributed note is different", commit))
					continue
				}
				return result, fmt.Errorf("write attributed note on %s: %w", commit, err)
			}
		}
		result.Imported++
	}
	return result, nil
}

// upgradeBylineNote returns the current-version encoding of one git-byline
// note after checking it against its commit.
func upgradeBylineNote(repo *gitcmd.Repo, commit string, source []byte) ([]byte, error) {
	note, err := notes.UpgradeByline(source)
	if err != nil {
		return nil, err
	}
	if err := validateNoteFiles(repo, commit, note); err != nil {
		return nil, err
	}
	return notes.Encode(note)
}
