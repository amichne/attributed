package notes

import (
	"fmt"

	"github.com/amichne/attributed/internal/engine"
	"github.com/amichne/attributed/internal/model"
)

const (
	// maxReconstructVersions bounds the earlier versions of a file read
	// from history.
	maxReconstructVersions = 16
	// maxReconstructMerges bounds the Git merges one reconstruction runs.
	maxReconstructMerges = 32
)

// fileVersion is the content of a file after one commit that changed it,
// at the path the file had there.
type fileVersion struct {
	commit string
	path   string
	blob   string
}

// findByReconstruction resolves a file whose content no note recorded
// because main and a pull request both changed it before a forge merged
// them. The forge applied the pull request's change from the version it
// started at, base, onto a later main version, onto. Undoing main's changes
// from base to onto recovers the pull request's own content; when that
// content hashes to a blob a note recorded, the reconstruction is exact.
// Lines then take the attribution of whichever side they came from: the
// pull request's note for its lines and onto's attribution for the rest.
// Lines neither side explains are untracked.
//
// For a squash or merge commit, onto is the first parent's version. For the
// last commit of a rebase merge, onto is older: the version before the
// rebased commits. So it tries each earlier version as onto and each older
// one as base, newest first, within maxReconstructMerges.
//
// It runs no nested reconstruction, so onto resolves by history and content
// only.
func (finder *Finder) findByReconstruction(start, path, blob string) (model.Note, bool, []string, error) {
	if finder.reconstructing || !model.ValidObjectID(blob) {
		return model.Note{}, false, nil, nil
	}
	warnings := finder.indexContent()
	if finder.notedPaths[path] == 0 {
		return model.Note{}, false, warnings, nil
	}
	key := contentKey{path: path, blob: blob}
	if cached, ok := finder.reconstructed[key]; ok {
		return cached, true, warnings, nil
	}
	note, found, sourceWarnings, err := finder.reconstruct(start, path, blob, func(blob string) (model.Note, bool, []string, error) {
		return finder.findContent(start, path, blob)
	})
	if err == nil && found {
		finder.reconstructed[key] = note
	}
	return note, found, append(warnings, sourceWarnings...), err
}

// reconstruct runs the search that findByReconstruction describes. find
// returns the note that records path at the pull request's own content.
func (finder *Finder) reconstruct(
	start, path, blob string,
	find func(blob string) (model.Note, bool, []string, error),
) (model.Note, bool, []string, error) {
	var warnings []string
	if finder.canMerge == nil {
		canMerge := finder.repo.CanMergeBlobs()
		finder.canMerge = &canMerge
	}
	if !*finder.canMerge {
		return model.Note{}, false, warnings, nil
	}
	finder.reconstructing = true
	defer func() { finder.reconstructing = false }()

	versions, err := finder.earlierVersions(start, path, blob)
	if err != nil || len(versions) < 2 {
		return model.Note{}, false, warnings, err
	}
	merges := 0
	tried := map[[2]string]bool{}
	for index, onto := range versions {
		for _, base := range versions[index+1:] {
			if onto.blob == base.blob || tried[[2]string{onto.blob, base.blob}] {
				continue
			}
			tried[[2]string{onto.blob, base.blob}] = true
			if merges == maxReconstructMerges {
				return model.Note{}, false, warnings, nil
			}
			merges++
			content, clean, err := finder.repo.MergeBlobs(blob, onto.blob, base.blob)
			if err != nil {
				return model.Note{}, false, append(warnings, fmt.Sprintf("skipped reconstructing %s: %v", path, err)), nil
			}
			if !clean {
				continue
			}
			sourceBlob, err := finder.repo.HashContent(content)
			if err != nil {
				return model.Note{}, false, warnings, err
			}
			if sourceBlob == blob {
				continue
			}
			source, found, sourceWarnings, err := find(sourceBlob)
			warnings = append(warnings, sourceWarnings...)
			if err != nil {
				return model.Note{}, false, warnings, err
			}
			if !found {
				continue
			}
			note, err := finder.combine(onto, path, blob, source, content)
			if err != nil {
				return model.Note{}, false, append(warnings, fmt.Sprintf("skipped reconstructing %s: %v", path, err)), nil
			}
			return note, true, warnings, nil
		}
	}
	return model.Note{}, false, warnings, nil
}

// earlierVersions returns the versions of path before the commit that
// produced blob on the first-parent history of start, newest first. It
// follows renames, so a pull request or main that renamed the file still
// finds the versions under the old name. It stops where the file was
// created, because a pull request cannot have started from an earlier life
// of it.
func (finder *Finder) earlierVersions(start, path, blob string) ([]fileVersion, error) {
	history, err := finder.repo.PathHistory(start, path, maxReconstructVersions+1)
	if err != nil || len(history) < 3 || history[0].Added {
		return nil, err
	}
	if produced, exists, err := finder.repo.BlobID(history[0].Commit, history[0].Path); err != nil ||
		!exists || produced != blob {
		return nil, err
	}
	var versions []fileVersion
	for _, entry := range history[1:] {
		version, exists, err := finder.repo.BlobID(entry.Commit, entry.Path)
		if err != nil {
			return nil, err
		}
		if !exists {
			break
		}
		versions = append(versions, fileVersion{commit: entry.Commit, path: entry.Path, blob: version})
		if entry.Added {
			break
		}
	}
	return versions, nil
}

// combine projects the attribution of the main version the pull request
// was merged onto, and then the pull request's, onto blob, so the pull
// request's note wins for lines both hold.
func (finder *Finder) combine(
	onto fileVersion,
	path, blob string,
	source model.Note,
	sourceContent []byte,
) (model.Note, error) {
	target, err := finder.repo.ReadBlob(blob)
	if err != nil {
		return model.Note{}, err
	}
	sessions := map[string]model.NoteSession{}
	var layers []engine.Snapshot
	parent, found, _, err := finder.Find(onto.commit, onto.path, onto.blob)
	if err != nil {
		return model.Note{}, err
	}
	if found {
		parentContent, err := finder.repo.ReadBlob(onto.blob)
		if err != nil {
			return model.Note{}, err
		}
		layer, err := engine.NewSnapshot(parentContent, parent.Files[onto.path].Ranges)
		if err != nil {
			return model.Note{}, err
		}
		layers = append(layers, layer)
		for key, session := range parent.Sessions {
			sessions[key] = session
		}
	}
	layer, err := engine.NewSnapshot(sourceContent, source.Files[path].Ranges)
	if err != nil {
		return model.Note{}, err
	}
	for key, session := range source.Sessions {
		sessions[key] = session
	}
	projected, err := engine.ProjectLayered(append(layers, layer), target,
		model.Attribution{Author: model.AuthorUntracked})
	if err != nil {
		return model.Note{}, err
	}
	ranges, err := projected.Ranges()
	if err != nil {
		return model.Note{}, err
	}
	return model.Note{
		Version:  model.NoteVersion,
		Files:    map[string]model.NoteFile{path: {Blob: blob, Ranges: ranges}},
		Sessions: sessions,
	}, nil
}
