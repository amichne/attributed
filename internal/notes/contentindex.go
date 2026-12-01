package notes

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/amichne/attributed/internal/model"
)

const (
	contentIndexName    = "content-index.json"
	contentIndexVersion = 1
	// walkReadsBeforeIndex is how many notes history walks read before
	// they load the content index to pass the rest.
	walkReadsBeforeIndex = 16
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
	cached := finder.walkIndex
	if cached == nil {
		cached = finder.loadContentIndex()
	}
	files := make(map[string][]indexedFile, len(finder.noted))
	changed := false
	unreadable := map[string]bool{}
	queued := map[string]bool{}
	var missing []string
	for _, noteBlob := range finder.noted {
		if entry, ok := cached[noteBlob]; ok {
			files[noteBlob] = entry
		} else if !queued[noteBlob] {
			queued[noteBlob] = true
			missing = append(missing, noteBlob)
		}
	}
	sort.Strings(missing)
	finder.indexReads += len(missing)
	// One cat-file process reads every note the index lacks; a first run
	// over a large repository reads them all.
	streamErr := finder.repo.StreamNoteBlobs(missing, func(noteBlob string, data []byte, err error) error {
		if err != nil {
			unreadable[noteBlob] = true
			return nil
		}
		note, err := Decode(data)
		files[noteBlob] = indexEntry(note, err)
		changed = true
		return nil
	})
	if streamErr != nil {
		// Read what the stream did not reach one note at a time.
		for commit, noteBlob := range finder.noted {
			if _, done := files[noteBlob]; done || unreadable[noteBlob] {
				continue
			}
			decoded, err := finder.note(commit, noteBlob)
			if err != nil {
				unreadable[noteBlob] = true
				continue
			}
			files[noteBlob] = indexEntry(decoded.note, decoded.err)
			changed = true
		}
	}
	if changed || len(cached) != len(files) {
		// The index is only a cache: a failed save costs the next run time.
		_ = finder.saveContentIndex(files)
	}
	finder.walkIndex = files
	if len(unreadable) > 0 {
		return files, []string{fmt.Sprintf("skipped %d unreadable attribution notes in the lookup by content", len(unreadable))}
	}
	return files, nil
}

// indexEntry lists the files a decoded note records. A note that does not
// decode records no files, and stays that way, because its blob cannot
// change.
func indexEntry(note model.Note, decodeErr error) []indexedFile {
	entry := []indexedFile{}
	if decodeErr == nil {
		for path, file := range note.Files {
			entry = append(entry, indexedFile{Path: path, Blob: file.Blob})
		}
	}
	return entry
}

// indexedWithout reports whether the content index lists the note blob
// with files but without path, so a history walk can pass that note without
// reading it. Notes the index does not list are read. A wrong entry can only hide a
// note, which then leaves the file to the lookup by content; it cannot
// attribute a line.
func (finder *Finder) indexedWithout(noteBlob, path string) bool {
	if finder.walkIndex == nil {
		// Most walks end at one of the first notes, sooner than a large
		// index loads.
		if finder.walkReads < walkReadsBeforeIndex {
			finder.walkReads++
			return false
		}
		finder.walkIndex = finder.loadContentIndex()
	}
	// An empty entry may be a note that does not decode, which the walk
	// reads to warn about it.
	entry, ok := finder.walkIndex[noteBlob]
	if !ok || len(entry) == 0 {
		return false
	}
	for _, file := range entry {
		if file.Path == path {
			return false
		}
	}
	return true
}

// loadContentIndex returns the saved index entries, or an empty map when
// the file is missing, damaged, or from another version.
func (finder *Finder) loadContentIndex() map[string][]indexedFile {
	data, err := os.ReadFile(finder.contentIndexPath())
	if err != nil {
		return map[string][]indexedFile{}
	}
	var index contentIndex
	if json.Unmarshal(data, &index) != nil || index.Version != contentIndexVersion {
		return map[string][]indexedFile{}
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
