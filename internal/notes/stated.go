package notes

import (
	"maps"

	"github.com/amichne/attributed/internal/model"
)

// Stated holds the files that one commit's own message attributes. It is not
// evidence like a note, which only a clone with push access can share: anyone
// whose commit is merged can write it. A Finder therefore reads it only in
// FindStated, for the one commit the caller asks about.
type Stated struct {
	files map[contentKey]model.Note
	paths map[string]bool
}

// Add takes the files of note. Notes added later win, because a squash
// message lists the commits it replaces oldest first.
func (stated *Stated) Add(note model.Note) {
	if stated.files == nil {
		stated.files = map[contentKey]model.Note{}
	}
	for path, file := range note.Files {
		stated.files[contentKey{path: path, blob: file.Blob}] = note
		stated.AddPath(path)
	}
}

// AddPath records that the message names path without attributing it.
func (stated *Stated) AddPath(path string) {
	if stated.paths == nil {
		stated.paths = map[string]bool{}
	}
	stated.paths[path] = true
}

// Names reports whether the message names path, at any content.
func (stated *Stated) Names(path string) bool { return stated.paths[path] }

// FindStated resolves path at blob in commit from what the commit's message
// states: by exact content, also under a name the file had earlier, and then
// by reconstruction. The note it returns records the file at path. A message
// states whole files, so the ranges can also cover lines that commit did not
// change.
func (finder *Finder) FindStated(commit, path, blob string, stated *Stated) (model.Note, bool, []string, error) {
	if len(stated.files) == 0 || !model.ValidObjectID(blob) {
		return model.Note{}, false, nil, nil
	}
	if note, ok := stated.files[contentKey{path: path, blob: blob}]; ok {
		return note, true, nil, nil
	}
	former, err := finder.formerPaths(commit, path)
	if err != nil {
		return model.Note{}, false, nil, err
	}
	names := append([]string{path}, former...)
	find := func(blob string) (model.Note, bool, []string, error) {
		for _, name := range names {
			note, ok := stated.files[contentKey{path: name, blob: blob}]
			if !ok {
				continue
			}
			if name != path {
				note.Files = maps.Clone(note.Files)
				note.Files[path] = note.Files[name]
			}
			return note, true, nil, nil
		}
		return model.Note{}, false, nil, nil
	}
	if note, found, _, _ := find(blob); found {
		return note, true, nil, nil
	}
	for _, name := range names {
		if stated.Names(name) {
			return finder.reconstruct(commit, path, blob, find)
		}
	}
	return model.Note{}, false, nil, nil
}
