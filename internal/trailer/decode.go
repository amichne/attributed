package trailer

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
)

const (
	// maxMessageBytes and maxBlocks bound the text searched for blocks.
	maxMessageBytes = 1 << 20
	maxBlocks       = 256
	// maxPayloadBytes bounds the base64 of one block.
	maxPayloadBytes = 64 << 10
	// maxBlockRecordBytes and maxRecordBytes bound the records of one block
	// and of one message after decompression.
	maxBlockRecordBytes = 1 << 20
	maxRecordBytes      = 2 << 20
	// rangeBytes is about what a range takes in a note apart from its values.
	rangeBytes = 96
)

var errMalformed = errors.New("malformed attribution block")

var firstLine = regexp.MustCompile(`^( *)` + key + ` ` + version + ` ([1-9][0-9]{0,5}) (\S+)$`)

// Blocks returns the valid blocks in message, in the order a forge or git
// wrote them, so the last one that names a file holds its newest state. It
// skips a block of another version, or with anything wrong in it. The lines
// of a block may all have the same indent, which git merge --squash adds.
func Blocks(message string) []Block {
	if len(message) > maxMessageBytes || !strings.Contains(message, key+" "+version+" ") {
		return nil
	}
	budget := budget{records: maxRecordBytes, note: notes.MaxEncodedBytes}
	var blocks []Block
	lines := strings.Split(message, "\n")
	seen := 0
	for index := range lines {
		match := firstLine.FindStringSubmatch(strings.TrimRight(lines[index], " \r"))
		if match == nil {
			continue
		}
		if seen++; seen > maxBlocks {
			break
		}
		length, _ := strconv.Atoi(match[2])
		payload, ok := unfold(match[3], lines[index+1:], match[1]+" ", length)
		if !ok {
			continue
		}
		if block, err := decodeBlock(payload, &budget); err == nil {
			blocks = append(blocks, block)
		}
	}
	return blocks
}

// unfold joins first and the continuation lines after it, up to length
// characters.
func unfold(first string, rest []string, indent string, length int) (string, bool) {
	if length > maxPayloadBytes {
		return "", false
	}
	var payload strings.Builder
	payload.WriteString(first)
	for _, line := range rest {
		if payload.Len() >= length {
			break
		}
		chunk, ok := strings.CutPrefix(strings.TrimRight(line, " \r"), indent)
		if !ok || chunk == "" {
			break
		}
		payload.WriteString(chunk)
	}
	return payload.String(), payload.Len() == length
}

// budget bounds what the blocks of one message may decode to. A short record
// can name long values many times, so note counts the bytes that the ranges
// take once written out.
type budget struct {
	records int
	note    int
}

func (budget *budget) spendNote(size int) error {
	if budget.note -= size; budget.note < 0 {
		return errMalformed
	}
	return nil
}

func decodeBlock(payload string, budget *budget) (Block, error) {
	compressed, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil {
		return Block{}, err
	}
	source := bytes.NewReader(compressed)
	reader, err := gzip.NewReader(source)
	if err != nil {
		return Block{}, err
	}
	reader.Multistream(false)
	limit := min(maxBlockRecordBytes, budget.records)
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	budget.records -= min(len(data), budget.records)
	if err != nil {
		return Block{}, err
	}
	if len(data) > limit || source.Len() != 0 || !utf8.Valid(data) {
		return Block{}, errMalformed
	}
	return decodeRecords(string(data), budget)
}

// decoder holds the tables that later records of a block refer to.
type decoder struct {
	budget *budget
	who    []model.Attribution
	times  []string
	block  Block
	paths  map[string]bool
}

func decodeRecords(data string, budget *budget) (Block, error) {
	if data != "" && !strings.HasSuffix(data, "\n") {
		return Block{}, errMalformed
	}
	decoder := decoder{
		budget: budget,
		block: Block{Note: model.Note{
			Version:  model.NoteVersion,
			Files:    map[string]model.NoteFile{},
			Sessions: map[string]model.NoteSession{},
		}},
		paths: map[string]bool{},
	}
	for record := range strings.Lines(data) {
		if err := decoder.record(strings.Split(strings.TrimSuffix(record, "\n"), " ")); err != nil {
			return Block{}, err
		}
	}
	if err := notes.Validate(decoder.block.Note); err != nil {
		return Block{}, err
	}
	return decoder.block, nil
}

func (decoder *decoder) record(fields []string) error {
	kind, fields := fields[0], fields[1:]
	switch kind {
	case "w":
		return decoder.whoRecord(fields)
	case "t":
		values, err := tokens(fields, 1)
		if err != nil || values[0] == "" {
			return errMalformed
		}
		decoder.times = append(decoder.times, values[0])
		return nil
	case "s":
		return decoder.sessionRecord(fields)
	case "f":
		return decoder.fileRecord(fields)
	case "x":
		_, path, _, err := decoder.fileState(fields)
		if err != nil || len(fields) != 3 {
			return errMalformed
		}
		decoder.block.Omitted = append(decoder.block.Omitted, path)
		return nil
	}
	return errMalformed
}

func (decoder *decoder) whoRecord(fields []string) error {
	if len(fields) == 0 {
		return errMalformed
	}
	var value model.Attribution
	switch kind, fields := fields[0], fields[1:]; kind {
	case "h":
		values, err := tokens(fields, 1)
		if err != nil {
			return err
		}
		value = model.Attribution{Author: model.AuthorHuman, Identity: values[0]}
	case "a":
		values, err := tokens(fields, 3)
		if err != nil {
			return err
		}
		value = model.Attribution{Author: model.AuthorAI, Agent: values[0], Model: values[1], Session: values[2]}
	case "o":
		values, err := tokens(fields, 4)
		if err != nil {
			return err
		}
		value = model.Attribution{
			Author: model.AuthorHumanOverride, Identity: values[0],
			Agent: values[1], Model: values[2], Session: values[3],
		}
	default:
		return errMalformed
	}
	decoder.who = append(decoder.who, value)
	return nil
}

func (decoder *decoder) sessionRecord(fields []string) error {
	if len(fields) != 9 {
		return errMalformed
	}
	values, err := tokens(fields[:3], 3)
	if err != nil {
		return err
	}
	session := model.NoteSession{Agent: values[0], Model: values[2]}
	for index, target := range []*string{&session.FirstTS, &session.LastTS} {
		if field := fields[3+index]; field != "-" {
			if *target, err = decoder.time(field); err != nil {
				return err
			}
		}
	}
	for index, target := range []*int{&session.Added, &session.Deleted, &session.Accepted, &session.Overridden} {
		if *target, err = number(fields[5+index]); err != nil {
			return err
		}
	}
	name := model.NoteSessionKey(session.Agent, values[1])
	if _, repeated := decoder.block.Note.Sessions[name]; repeated {
		return errMalformed
	}
	decoder.block.Note.Sessions[name] = session
	return decoder.budget.spendNote(rangeBytes + len(name) + len(session.Agent) + len(session.Model) +
		len(session.FirstTS) + len(session.LastTS))
}

// fileState reads the fields that a file and an omitted record share.
func (decoder *decoder) fileState(fields []string) (blob, path string, lines int, err error) {
	if len(fields) < 3 {
		return "", "", 0, errMalformed
	}
	blob = fields[0]
	if (len(blob) != 40 && len(blob) != 64) || strings.Trim(blob, "0123456789abcdef") != "" {
		return "", "", 0, errMalformed
	}
	if lines, err = number(fields[1]); err != nil || lines > model.MaxTextLines {
		return "", "", 0, errMalformed
	}
	values, err := tokens(fields[2:3], 1)
	if err != nil {
		return "", "", 0, err
	}
	path = values[0]
	if path == "" || decoder.paths[path] || len(decoder.paths) == notes.MaxFiles {
		return "", "", 0, errMalformed
	}
	decoder.paths[path] = true
	return blob, path, lines, decoder.budget.spendNote(rangeBytes + len(path))
}

func (decoder *decoder) fileRecord(fields []string) error {
	blob, path, lines, err := decoder.fileState(fields)
	if err != nil {
		return err
	}
	var ranges []model.Range
	next := 1
	untrackedTo := func(end int) {
		if next <= end {
			ranges = append(ranges, model.Range{
				Start: next, End: end,
				Attribution: model.Attribution{Author: model.AuthorUntracked},
			})
		}
	}
	for _, field := range fields[3:] {
		value, err := decoder.lineRange(field)
		if err != nil {
			return err
		}
		if value.Start < next || value.End < value.Start || value.End > lines {
			return errMalformed
		}
		untrackedTo(value.Start - 1)
		ranges = append(ranges, value)
		next = value.End + 1
		if err := decoder.budget.spendNote(2*rangeBytes + len(value.Identity) + len(value.Agent) +
			len(value.Model) + len(value.Session) + len(value.TS)); err != nil {
			return err
		}
	}
	untrackedTo(lines)
	decoder.block.Note.Files[path] = model.NoteFile{Blob: blob, Ranges: ranges}
	return nil
}

// lineRange reads START[-END]=WHO[.TIME].
func (decoder *decoder) lineRange(field string) (model.Range, error) {
	span, source, ok := strings.Cut(field, "=")
	if !ok {
		return model.Range{}, errMalformed
	}
	first, last, several := strings.Cut(span, "-")
	start, err := number(first)
	if err != nil {
		return model.Range{}, err
	}
	end := start
	if several {
		if end, err = number(last); err != nil {
			return model.Range{}, err
		}
	}
	who, when, timed := strings.Cut(source, ".")
	index, err := number(who)
	if err != nil || index < 1 || index > len(decoder.who) {
		return model.Range{}, errMalformed
	}
	value := model.Range{Start: start, End: end, Attribution: decoder.who[index-1]}
	if timed {
		if value.TS, err = decoder.time(when); err != nil {
			return model.Range{}, err
		}
	}
	return value, nil
}

func (decoder *decoder) time(field string) (string, error) {
	index, err := number(field)
	if err != nil || index < 1 || index > len(decoder.times) {
		return "", errMalformed
	}
	return decoder.times[index-1], nil
}

// number reads a decimal number the way the writer prints it.
func number(field string) (int, error) {
	value, err := strconv.Atoi(field)
	if err != nil || value < 0 || strconv.Itoa(value) != field {
		return 0, errMalformed
	}
	return value, nil
}

func tokens(fields []string, count int) ([]string, error) {
	if len(fields) != count {
		return nil, errMalformed
	}
	values := make([]string, count)
	for index, field := range fields {
		value, err := untoken(field)
		if err != nil {
			return nil, err
		}
		values[index] = value
	}
	return values, nil
}

func untoken(field string) (string, error) {
	if field == "-" {
		return "", nil
	}
	if field == "" {
		return "", errMalformed
	}
	var value strings.Builder
	for index := 0; index < len(field); index++ {
		character := field[index]
		if unreserved(character) {
			value.WriteByte(character)
			continue
		}
		if character != '%' || index+2 >= len(field) {
			return "", errMalformed
		}
		decoded, err := strconv.ParseUint(field[index+1:index+3], 16, 8)
		if err != nil {
			return "", fmt.Errorf("%w: %w", errMalformed, err)
		}
		value.WriteByte(byte(decoded))
		index += 2
	}
	if !utf8.ValidString(value.String()) {
		return "", errMalformed
	}
	return value.String(), nil
}
