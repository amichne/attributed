package notes

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/amichne/attributed/internal/model"
)

const (
	contentIndexName    = "content-index.json"
	contentIndexVersion = 1
)

// indexedFile is one file a note records.
type indexedFile struct {
	Path string `json:"path"`
	Blob string `json:"blob"`
}

// contentIndex is the on-disk cache of the files each note records, keyed by
// the note's blob ID. A note blob never changes, so an entry is never stale;
// entries for notes no longer listed are dropped when the index is saved.
// The index only names candidates: a lookup reads the note itself before
// using it, so a damaged index cannot change an answer.
type contentIndex struct {
	Version int                      `json:"version"`
	Notes   map[string][]indexedFile `json:"notes"`
}

func (finder *Finder) contentIndexPath() string {
	return filepath.Join(finder.repo.CommonDir, "attributed", contentIndexName)
}

// noteFiles returns the files every listed note records. It reads only
// notes the index on disk lacks and saves the index when that changed it.
// Notes that cannot be read are left out with one warning for all of them,
// so a broken note off the history being walked does not stop a lookup.
func (finder *Finder) noteFiles() (map[string][]indexedFile, []string) {
	cached := finder.loadContentIndex()
	files := make(map[string][]indexedFile, len(finder.noted))
	changed := false
	unreadable := 0
	for commit, noteBlob := range finder.noted {
		if _, done := files[noteBlob]; done {
			continue
		}
		if entry, ok := cached[noteBlob]; ok {
			files[noteBlob] = entry
			continue
		}
		decoded, err := finder.note(commit, noteBlob)
		if err != nil {
			unreadable++
			continue
		}
		// A note that does not decode records no files, and stays that
		// way, because its blob cannot change.
		entry := []indexedFile{}
		if decoded.err == nil {
			for path, file := range decoded.note.Files {
				entry = append(entry, indexedFile{Path: path, Blob: file.Blob})
			}
		}
		files[noteBlob] = entry
		changed = true
	}
	if changed || len(cached) != len(files) {
		// The index is only a cache: a failed save costs the next run time.
		_ = finder.saveContentIndex(files)
	}
	if unreadable > 0 {
		return files, []string{fmt.Sprintf("skipped %d unreadable attribution notes in the lookup by content", unreadable)}
	}
	return files, nil
}

// loadContentIndex returns the saved index entries, or none when the file
// is missing, damaged, or from another version.
func (finder *Finder) loadContentIndex() map[string][]indexedFile {
	data, err := os.ReadFile(finder.contentIndexPath())
	if err != nil {
		return nil
	}
	var index contentIndex
	if json.Unmarshal(data, &index) != nil || index.Version != contentIndexVersion {
		return nil
	}
	valid := make(map[string][]indexedFile, len(index.Notes))
	for noteBlob, entry := range index.Notes {
		if !model.ValidObjectID(noteBlob) {
			continue
		}
		ok := true
		for _, file := range entry {
			if file.Path == "" || !model.ValidObjectID(file.Blob) {
				ok = false
				break
			}
		}
		if ok {
			valid[noteBlob] = entry
		}
	}
	return valid
}

func (finder *Finder) saveContentIndex(files map[string][]indexedFile) error {
	data, err := json.Marshal(contentIndex{Version: contentIndexVersion, Notes: files})
	if err != nil {
		return err
	}
	path := finder.contentIndexPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), contentIndexName+".*")
	if err != nil {
		return err
	}
	_, writeErr := temp.Write(data)
	closeErr := temp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(temp.Name())
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		_ = os.Remove(temp.Name())
		return err
	}
	return nil
}
