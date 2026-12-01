// Package notes encodes and locates versioned attribution notes.
package notes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/model"
)

const (
	// MaxEncodedBytes bounds note parsing before allocating the complete model.
	MaxEncodedBytes = 16 << 20
	// MaxFiles bounds file entries in one attribution note.
	MaxFiles = 500
)

// noteSession reads one session. git-byline version 4 notes can carry token
// counts; Attributed accepts them as unsigned integers and drops them.
type noteSession struct {
	model.NoteSession
	TokensIn   *uint64 `json:"tokens_in"`
	TokensOut  *uint64 `json:"tokens_out"`
	CacheRead  *uint64 `json:"cache_read"`
	CacheWrite *uint64 `json:"cache_write"`
}

func (session noteSession) hasTokenCounts() bool {
	return session.TokensIn != nil || session.TokensOut != nil ||
		session.CacheRead != nil || session.CacheWrite != nil
}

type noteWire struct {
	Version  int                       `json:"version"`
	Files    map[string]model.NoteFile `json:"files"`
	Sessions map[string]*noteSession   `json:"sessions"`
}

func decodeNoteWire(data []byte, version int) (noteWire, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var wire noteWire
	if version == model.NoteVersionV1 {
		var legacy struct {
			Version int                       `json:"version"`
			Files   map[string]model.NoteFile `json:"files"`
		}
		if err := decoder.Decode(&legacy); err != nil {
			return noteWire{}, fmt.Errorf("decode note: %w", err)
		}
		wire.Version = legacy.Version
		wire.Files = legacy.Files
	} else if err := decoder.Decode(&wire); err != nil {
		return noteWire{}, fmt.Errorf("decode note: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return noteWire{}, errors.New("multiple JSON values in note")
		}
		return noteWire{}, fmt.Errorf("decode note tail: %w", err)
	}
	if wire.Version != version {
		return noteWire{}, fmt.Errorf(
			"note version changed during decode from %d to %d",
			version,
			wire.Version,
		)
	}
	return wire, nil
}

func decodeNoteSessions(
	version int,
	sessions map[string]*noteSession,
) (map[string]model.NoteSession, error) {
	for name, session := range sessions {
		if session == nil {
			return nil, fmt.Errorf("decode note session %q: session must be an object", name)
		}
	}
	if version < model.NoteVersionV2 {
		return nil, nil
	}
	decoded := make(map[string]model.NoteSession, len(sessions))
	for name, session := range sessions {
		if err := validateSession(name, session.NoteSession); err != nil {
			return nil, err
		}
		if version < model.NoteVersion && session.hasTokenCounts() {
			return nil, fmt.Errorf(
				"note session %q carries token usage, which requires version %d",
				name,
				model.NoteVersion,
			)
		}
		decoded[name] = session.NoteSession
	}
	return decoded, nil
}

// Encode returns canonical JSON with a trailing newline.
func Encode(note model.Note) ([]byte, error) {
	if note.Version != model.NoteVersion {
		return nil, fmt.Errorf("unsupported note version %d", note.Version)
	}
	if note.Files == nil {
		note.Files = map[string]model.NoteFile{}
	}
	if note.Sessions == nil {
		note.Sessions = map[string]model.NoteSession{}
	}
	if len(note.Files) > MaxFiles {
		return nil, fmt.Errorf("note has more than %d files", MaxFiles)
	}
	if err := validateNote(note); err != nil {
		return nil, err
	}
	data, err := json.Marshal(note)
	if err != nil {
		return nil, fmt.Errorf("encode note: %w", err)
	}
	if len(data)+1 > MaxEncodedBytes {
		return nil, fmt.Errorf("note exceeds %d bytes", MaxEncodedBytes)
	}
	return append(data, '\n'), nil
}

// Decode reads a current-version note.
func Decode(data []byte) (model.Note, error) {
	version, err := decodeVersion(data)
	if err != nil {
		return model.Note{}, err
	}
	switch version {
	case model.NoteVersion:
	case model.NoteVersionV1, model.NoteVersionV2, model.NoteVersionV3:
		return model.Note{}, fmt.Errorf(
			"unsupported note version %d; git attributed import --format byline upgrades git-byline notes",
			version,
		)
	default:
		return model.Note{}, fmt.Errorf("unsupported note version %d", version)
	}
	return decodeAnyVersion(data, version)
}

// UpgradeByline reads a git-byline note of version 1 through 4 and returns it
// as a current-version note. Each older version is a subset of the current
// one: version 1 has no sessions and versions 1 and 2 have no human
// identities, so the upgrade adds nothing and drops only token counts.
func UpgradeByline(data []byte) (model.Note, error) {
	version, err := decodeVersion(data)
	if err != nil {
		return model.Note{}, err
	}
	switch version {
	case model.NoteVersionV1, model.NoteVersionV2, model.NoteVersionV3, model.NoteVersion:
	default:
		return model.Note{}, fmt.Errorf("unsupported git-byline note version %d", version)
	}
	note, err := decodeAnyVersion(data, version)
	if err != nil {
		return model.Note{}, err
	}
	note.Version = model.NoteVersion
	if note.Sessions == nil {
		note.Sessions = map[string]model.NoteSession{}
	}
	if err := validateNote(note); err != nil {
		return model.Note{}, err
	}
	return note, nil
}

func decodeVersion(data []byte) (int, error) {
	if len(data) > MaxEncodedBytes {
		return 0, fmt.Errorf("note exceeds %d bytes", MaxEncodedBytes)
	}
	if err := CheckFileCount(data, MaxFiles); err != nil {
		return 0, err
	}
	var header struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return 0, fmt.Errorf("decode note header: %w", err)
	}
	return header.Version, nil
}

// decodeAnyVersion decodes a note of the given version 1 through 4 and keeps
// that version.
func decodeAnyVersion(data []byte, version int) (model.Note, error) {
	wire, err := decodeNoteWire(data, version)
	if err != nil {
		return model.Note{}, err
	}
	sessions, err := decodeNoteSessions(wire.Version, wire.Sessions)
	if err != nil {
		return model.Note{}, err
	}
	note := model.Note{Version: wire.Version, Files: wire.Files}
	note.Sessions = sessions
	if note.Files == nil {
		note.Files = map[string]model.NoteFile{}
	}
	if err := validateNote(note); err != nil {
		return model.Note{}, err
	}
	return note, nil
}

// CheckFileCount rejects notes with more than limit file entries before the
// complete map is decoded.
func CheckFileCount(data []byte, limit int) error {
	if limit < 0 {
		return errors.New("note file limit is negative")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("decode note start: %w", err)
	}
	if token != json.Delim('{') {
		return errors.New("note must be a JSON object")
	}
	count := 0
	for decoder.More() {
		nameToken, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("decode note field: %w", err)
		}
		name, ok := nameToken.(string)
		if !ok {
			return errors.New("note field name is not a string")
		}
		if name != "files" {
			var skipped json.RawMessage
			if err := decoder.Decode(&skipped); err != nil {
				return fmt.Errorf("decode note field %q: %w", name, err)
			}
			continue
		}
		token, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("decode note files: %w", err)
		}
		if token != json.Delim('{') {
			return errors.New("note files must be a JSON object")
		}
		for decoder.More() {
			if _, err := decoder.Token(); err != nil {
				return fmt.Errorf("decode note file name: %w", err)
			}
			count++
			if count > limit {
				return fmt.Errorf("note has more than %d files", limit)
			}
			var skipped json.RawMessage
			if err := decoder.Decode(&skipped); err != nil {
				return fmt.Errorf("decode note file: %w", err)
			}
		}
		if _, err := decoder.Token(); err != nil {
			return fmt.Errorf("decode note files end: %w", err)
		}
	}
	if _, err := decoder.Token(); err != nil {
		return fmt.Errorf("decode note end: %w", err)
	}
	return nil
}

func validateNote(note model.Note) error {
	if note.Version < model.NoteVersionV2 && len(note.Sessions) > 0 {
		return fmt.Errorf("note sessions require version %d or newer", model.NoteVersionV2)
	}
	for name, session := range note.Sessions {
		if err := validateSession(name, session); err != nil {
			return err
		}
	}
	paths := make([]string, 0, len(note.Files))
	for path := range note.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		file := note.Files[path]
		normalized, err := gitcmd.NormalizePath(path)
		if err != nil {
			return fmt.Errorf("note file path %q is invalid: %w", path, err)
		}
		if normalized != path {
			return fmt.Errorf("note file path %q is not normalized", path)
		}
		if !model.ValidObjectID(file.Blob) {
			return fmt.Errorf("note file %q has invalid blob", path)
		}
		lineCount := 0
		if len(file.Ranges) > 0 {
			lineCount = file.Ranges[len(file.Ranges)-1].End
		}
		if err := model.ValidateRanges(file.Ranges, lineCount); err != nil {
			return fmt.Errorf("note file %q: %w", path, err)
		}
		if note.Version < model.NoteVersionV3 {
			for index, value := range file.Ranges {
				if value.Identity != "" {
					return fmt.Errorf(
						"note file %q range %d carries a human identity, which requires version %d",
						path,
						index,
						model.NoteVersionV3,
					)
				}
			}
		}
	}
	return nil
}

func validateSession(name string, session model.NoteSession) error {
	if name == "" {
		return errors.New("note session name must not be empty")
	}
	if len(name) > 1024 || !utf8.ValidString(name) {
		return fmt.Errorf("note session %q has invalid name", name)
	}
	for _, char := range name {
		if unicode.IsControl(char) {
			return fmt.Errorf("note session %q has invalid name", name)
		}
	}
	if session.Agent == "" {
		return fmt.Errorf("note session %q agent must not be empty", name)
	}
	if strings.Contains(session.Agent, model.NoteSessionSeparator) {
		return fmt.Errorf("note session %q agent contains reserved separator", name)
	}
	prefix := model.NoteSessionKey(session.Agent, "")
	if !strings.HasPrefix(name, prefix) || len(name) == len(prefix) {
		return fmt.Errorf("note session %q must use agent::session key", name)
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{"agent", session.Agent},
		{"model", session.Model},
		{"first_ts", session.FirstTS},
		{"last_ts", session.LastTS},
	} {
		fieldName, value := field.name, field.value
		if len(value) > 1024 {
			return fmt.Errorf("note session %q %s exceeds 1024 bytes", name, fieldName)
		}
		if !utf8.ValidString(value) {
			return fmt.Errorf("note session %q %s is not valid UTF-8", name, fieldName)
		}
		for _, char := range value {
			if unicode.IsControl(char) {
				return fmt.Errorf("note session %q %s contains a control character", name, fieldName)
			}
		}
	}
	for _, field := range []struct {
		name  string
		value int
	}{
		{"added", session.Added},
		{"deleted", session.Deleted},
		{"accepted", session.Accepted},
		{"overridden", session.Overridden},
	} {
		if field.value < 0 {
			return fmt.Errorf("note session %q %s is negative", name, field.name)
		}
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{"first_ts", session.FirstTS},
		{"last_ts", session.LastTS},
	} {
		if field.value == "" {
			continue
		}
		if _, err := time.Parse(time.RFC3339Nano, field.value); err != nil {
			return fmt.Errorf("note session %q %s is not RFC3339: %w", name, field.name, err)
		}
	}
	return nil
}

// FindFile walks first-parent history to find attribution for the exact blob.
// It returns the whole note that carries the file, so callers can reuse its
// session metrics.
func FindFile(repo *gitcmd.Repo, start, path, blob string) (model.Note, bool, []string, error) {
	return NewFinder(repo).Find(start, path, blob)
}

// maxDecodedNoteBytes bounds the raw size of the notes one Finder keeps
// decoded. A single note may be 16 MiB, so a count limit alone does not
// bound memory.
const maxDecodedNoteBytes = 64 << 20

// Finder looks up file attribution for many paths in one run. It lists the
// noted commits once and keeps decoded notes up to a byte budget, so a walk
// over a long history without notes starts no Git process per commit. Notes
// past the budget are read and decoded again on each lookup.
//
// When history has no note for the exact blob, for example under a squash
// commit a forge created without hooks, a Finder looks the file up by
// content: any note for the same path and blob describes these exact bytes,
// wherever its commit is and even when that commit is gone.
type Finder struct {
	repo        *gitcmd.Repo
	noted       map[string]string
	histories   map[string][]string
	decoded     map[string]decodedNote
	written     map[string]model.Note
	cacheBudget int

	// byContent and notedPaths index every listed note by the files it
	// records, once, on the first lookup by content.
	byContent  map[contentKey][]string
	notedPaths map[string]int
	// reconstructed keeps reconstructed attribution for this run, and
	// reconstructing stops a reconstruction from starting another.
	reconstructed  map[contentKey]model.Note
	reconstructing bool
	// canMerge records once whether Git can merge blobs by object ID.
	canMerge *bool
}

// contentKey names one file state independently of the commit that holds
// it.
type contentKey struct {
	path string
	blob string
}

// Remember makes a note that the caller wrote after this Finder listed the
// noted commits visible to later lookups.
func (finder *Finder) Remember(commit string, note model.Note) {
	if finder.written == nil {
		finder.written = map[string]model.Note{}
	}
	finder.written[commit] = note
}

type decodedNote struct {
	note model.Note
	err  error
}

// NewFinder returns a Finder for repo. Notes written after the first lookup
// are not seen, so one Finder must not outlive the run that created it.
func NewFinder(repo *gitcmd.Repo) *Finder {
	return &Finder{
		repo:          repo,
		histories:     map[string][]string{},
		decoded:       map[string]decodedNote{},
		cacheBudget:   maxDecodedNoteBytes,
		reconstructed: map[contentKey]model.Note{},
	}
}

// Find works like FindFile and shares the history, note list, and decoded
// notes with earlier lookups of the same Finder.
func (finder *Finder) Find(start, path, blob string) (model.Note, bool, []string, error) {
	if start == "" {
		return model.Note{}, false, nil, nil
	}
	history, err := finder.load(start)
	if err != nil {
		return model.Note{}, false, nil, err
	}
	var warnings []string
	for _, commit := range history {
		var decoded decodedNote
		if note, ok := finder.written[commit]; ok {
			decoded.note = note
		} else {
			noteBlob, ok := finder.noted[commit]
			if !ok {
				continue
			}
			decoded, err = finder.note(commit, noteBlob)
			if err != nil {
				return model.Note{}, false, warnings, err
			}
		}
		if decoded.err != nil {
			warnings = append(warnings, fmt.Sprintf("ignored attribution note on %s: %v", commit, decoded.err))
			continue
		}
		file, ok := decoded.note.Files[path]
		if !ok {
			continue
		}
		if file.Blob == blob {
			return decoded.note, true, warnings, nil
		}
		note, found, contentWarnings, err := finder.resolveByContent(start, path, blob)
		warnings = append(warnings, contentWarnings...)
		if err != nil || found {
			return note, found, warnings, err
		}
		return model.Note{}, false, append(warnings, fmt.Sprintf("attribution blob mismatch for %s", path)), nil
	}
	note, found, contentWarnings, err := finder.resolveByContent(start, path, blob)
	return note, found, append(warnings, contentWarnings...), err
}

// resolveByContent looks a file up by its exact content first, then by
// reconstructing a forge merge that main also changed.
func (finder *Finder) resolveByContent(start, path, blob string) (model.Note, bool, []string, error) {
	note, found, warnings, err := finder.findByContent(path, blob)
	if err != nil || found {
		return note, found, warnings, err
	}
	note, found, reconstructWarnings, err := finder.findByReconstruction(start, path, blob)
	return note, found, append(warnings, reconstructWarnings...), err
}

// findByContent returns the note of any commit that recorded path at blob.
// Notes that disagree about those bytes resolve nothing, so one stray or
// forged note cannot pick the attribution. Candidates are read in commit
// order, so the same notes always give the same answer.
func (finder *Finder) findByContent(path, blob string) (model.Note, bool, []string, error) {
	if !model.ValidObjectID(blob) {
		return model.Note{}, false, nil, nil
	}
	warnings := finder.indexContent()
	key := contentKey{path: path, blob: blob}
	commits := append([]string(nil), finder.byContent[key]...)
	for commit, note := range finder.written {
		if file, ok := note.Files[path]; ok && file.Blob == blob {
			commits = append(commits, commit)
		}
	}
	sort.Strings(commits)
	commits = slices.Compact(commits)
	var chosen model.Note
	found := false
	for _, commit := range commits {
		note, ok := finder.written[commit]
		if !ok {
			noteBlob, listed := finder.noted[commit]
			if !listed {
				continue
			}
			decoded, err := finder.note(commit, noteBlob)
			if err != nil {
				return model.Note{}, false, warnings, err
			}
			note = decoded.note
			if decoded.err != nil {
				continue
			}
		}
		// The index is a cache on disk; only the note itself is evidence.
		if file, ok := note.Files[path]; !ok || file.Blob != blob {
			continue
		}
		if !found {
			chosen, found = note, true
			continue
		}
		if !slices.Equal(chosen.Files[path].Ranges, note.Files[path].Ranges) {
			return model.Note{}, false, append(warnings, fmt.Sprintf(
				"attribution notes on %d commits disagree about %s at blob %s; none used", len(commits), path, blob)), nil
		}
	}
	return chosen, found, warnings, nil
}

// indexContent maps every listed note's files to the commits that carry
// them, on the first lookup by content, and returns its warnings only from
// that first call. The files of each note come from the content index on
// disk when it has them, so only notes added since the last run are read.
func (finder *Finder) indexContent() []string {
	if finder.byContent != nil {
		return nil
	}
	finder.byContent = map[contentKey][]string{}
	finder.notedPaths = map[string]int{}
	if finder.noted == nil {
		noted, err := finder.repo.ListNotes()
		if err != nil {
			return []string{fmt.Sprintf("skipped attribution lookup by content: %v", err)}
		}
		finder.noted = noted
	}
	files, warnings := finder.noteFiles()
	for commit, noteBlob := range finder.noted {
		for _, file := range files[noteBlob] {
			key := contentKey{path: file.Path, blob: file.Blob}
			finder.byContent[key] = append(finder.byContent[key], commit)
			finder.notedPaths[file.Path]++
		}
	}
	return warnings
}

// load returns the first-parent history of start and lists the noted
// commits on first use.
func (finder *Finder) load(start string) ([]string, error) {
	history, ok := finder.histories[start]
	if !ok {
		var err error
		history, err = finder.repo.FirstParentHistory(start)
		if err != nil {
			return nil, err
		}
		finder.histories[start] = history
	}
	if finder.noted == nil {
		noted, err := finder.repo.ListNotes()
		if err != nil {
			return nil, err
		}
		finder.noted = noted
	}
	return history, nil
}

// note returns the decoded note of commit and keeps it while the cache
// budget lasts. A note that does not decode is returned with its error.
func (finder *Finder) note(commit, noteBlob string) (decodedNote, error) {
	if decoded, ok := finder.decoded[commit]; ok {
		return decoded, nil
	}
	data, err := finder.repo.ReadNoteBlob(noteBlob)
	if err != nil {
		return decodedNote{}, err
	}
	var decoded decodedNote
	decoded.note, decoded.err = Decode(data)
	if len(data) <= finder.cacheBudget {
		finder.cacheBudget -= len(data)
		finder.decoded[commit] = decoded
	}
	return decoded, nil
}
