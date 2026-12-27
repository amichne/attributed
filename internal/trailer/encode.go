package trailer

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
)

// Encode returns note as a block of at most limit bytes, without a final
// newline. When the ranges of every file do not fit, it leaves out those of
// the file with the most ranges, one file at a time, and returns the paths of
// these files. A note that does not fit without ranges returns ErrTooLarge.
func Encode(note model.Note, limit int) (block string, omitted []string, err error) {
	if err := notes.Validate(note); err != nil {
		return "", nil, err
	}
	paths := slices.Sorted(maps.Keys(note.Files))
	bySize := slices.Clone(paths)
	slices.SortStableFunc(bySize, func(a, b string) int {
		return cmp.Compare(len(note.Files[b].Ranges), len(note.Files[a].Ranges))
	})
	// A search, because each try compresses the whole note.
	fits := ""
	left := sort.Search(len(bySize)+1, func(left int) bool {
		tried, tryErr := encodeBlock(note, paths, bySize[:left])
		if tryErr != nil {
			err = tryErr
			return true
		}
		if len(tried) > limit {
			return false
		}
		fits = tried
		return true
	})
	if err != nil {
		return "", nil, err
	}
	if left > len(bySize) {
		return "", nil, ErrTooLarge
	}
	return fits, slices.Sorted(slices.Values(bySize[:left])), nil
}

func encodeBlock(note model.Note, paths, omitted []string) (string, error) {
	var compressed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&compressed, gzip.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := writer.Write(encodeRecords(note, paths, omitted)); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	return fold(base64.StdEncoding.EncodeToString(compressed.Bytes())), nil
}

// fold breaks payload into the lines of a block. The length in the first line
// tells a reader where the payload ends, whatever text a forge puts after it.
func fold(payload string) string {
	line := fmt.Sprintf("%s %s %d ", key, version, len(payload))
	var block strings.Builder
	for {
		size := min(lineColumns-len(line), len(payload))
		block.WriteString(line)
		block.WriteString(payload[:size])
		payload = payload[size:]
		if payload == "" {
			return block.String()
		}
		block.WriteByte('\n')
		line = " "
	}
}

// numbering gives each distinct record a number from 1, in order of first
// use.
type numbering struct {
	numbers map[string]int
	records []string
}

func (table *numbering) number(record string) int {
	if number, ok := table.numbers[record]; ok {
		return number
	}
	if table.numbers == nil {
		table.numbers = map[string]int{}
	}
	table.records = append(table.records, record)
	table.numbers[record] = len(table.records)
	return len(table.records)
}

func encodeRecords(note model.Note, paths, omitted []string) []byte {
	var who, times numbering
	var files, sessions []string
	leftOut := map[string]bool{}
	for _, path := range omitted {
		leftOut[path] = true
	}
	for _, path := range paths {
		file := note.Files[path]
		lines := 0
		if len(file.Ranges) > 0 {
			lines = file.Ranges[len(file.Ranges)-1].End
		}
		stated := fmt.Sprintf("%s %d %s", file.Blob, lines, token(path))
		if leftOut[path] {
			files = append(files, "x "+stated)
			continue
		}
		record := "f " + stated
		for _, value := range file.Ranges {
			if value.Author == model.AuthorUntracked {
				continue
			}
			record += " " + strconv.Itoa(value.Start)
			if value.End != value.Start {
				record += "-" + strconv.Itoa(value.End)
			}
			record += "=" + strconv.Itoa(who.number(whoRecord(value.Attribution)))
			if value.TS != "" {
				record += "." + strconv.Itoa(times.number(token(value.TS)))
			}
		}
		files = append(files, record)
	}
	timeOf := func(value string) string {
		if value == "" {
			return "-"
		}
		return strconv.Itoa(times.number(token(value)))
	}
	for _, name := range slices.Sorted(maps.Keys(note.Sessions)) {
		session := note.Sessions[name]
		id := strings.TrimPrefix(name, model.NoteSessionKey(session.Agent, ""))
		sessions = append(sessions, fmt.Sprintf("s %s %s %s %s %s %d %d %d %d",
			token(session.Agent), token(id), token(session.Model),
			timeOf(session.FirstTS), timeOf(session.LastTS),
			session.Added, session.Deleted, session.Accepted, session.Overridden))
	}
	var records bytes.Buffer
	for _, value := range who.records {
		records.WriteString("w " + value + "\n")
	}
	for _, value := range times.records {
		records.WriteString("t " + value + "\n")
	}
	for _, value := range slices.Concat(sessions, files) {
		records.WriteString(value + "\n")
	}
	return records.Bytes()
}

// whoRecord encodes everything but the time of an attribution. The caller
// leaves out untracked lines, which have no record.
func whoRecord(value model.Attribution) string {
	switch value.Author {
	case model.AuthorAI:
		return "a " + token(value.Agent) + " " + token(value.Model) + " " + token(value.Session)
	case model.AuthorHumanOverride:
		return "o " + token(value.Identity) + " " + token(value.Agent) + " " + token(value.Model) + " " + token(value.Session)
	default:
		return "h " + token(value.Identity)
	}
}

// token encodes one value. The empty value is "-", and the value "-" is
// escaped.
func token(value string) string {
	switch value {
	case "":
		return "-"
	case "-":
		return "%2D"
	}
	var encoded strings.Builder
	for index := 0; index < len(value); index++ {
		if character := value[index]; unreserved(character) {
			encoded.WriteByte(character)
		} else {
			fmt.Fprintf(&encoded, "%%%02X", character)
		}
	}
	return encoded.String()
}
