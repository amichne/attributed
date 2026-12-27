package trailer

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
)

const demoRecords = `w h ada
w a claude claude-opus-5-5 demo
t 2026-11-30T14:33:51.164033Z
s claude demo claude-opus-5-5 1 1 3 0 3 0
f d32f681bf066aa243b67cc8172887b2b18aac117 5 math.py 1-2=1 3-5=2.1
`

// demoBlock is a published version 1 block. Blocks stay in history, so every
// release must read it.
const demoBlock = `Attributed: v1 200 H4sIAAAAAAAC/2WMTQqDMBCF9znFXGBCZsb8IHiLrrqbJAYXFQUV6
 e2r0K7K4/E23/tOmECrmhMUykuPOn4Hl/XY0KOHOs6L2YEdByRCcQ/qepHek6XQOZGn2X7f
 m/0T0BUBd9c0qMItJMrNhaDKneQQS0kUOaWYOVNSLUQRPMy6T3Z9AyEPlwL9wJbMB7z/hwa
 zAAAA`

func demoNote() model.Note {
	const ts = "2026-11-30T14:33:51.164033Z"
	return model.Note{
		Version: model.NoteVersion,
		Files: map[string]model.NoteFile{"math.py": {
			Blob: "d32f681bf066aa243b67cc8172887b2b18aac117",
			Ranges: []model.Range{
				{Start: 1, End: 2, Attribution: model.Attribution{Author: model.AuthorHuman, Identity: "ada"}},
				{Start: 3, End: 5, Attribution: model.Attribution{
					Author: model.AuthorAI, Agent: "claude", Model: "claude-opus-5-5", Session: "demo", TS: ts,
				}},
			},
		}},
		Sessions: map[string]model.NoteSession{"claude::demo": {
			Agent: "claude", Model: "claude-opus-5-5", FirstTS: ts, LastTS: ts, Added: 3, Accepted: 3,
		}},
	}
}

func blockOf(t *testing.T, records string) string {
	t.Helper()
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte(records)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return fold(base64.StdEncoding.EncodeToString(compressed.Bytes()))
}

func encoded(t *testing.T, note model.Note) string {
	t.Helper()
	block, omitted, err := Encode(note, 1<<20)
	if err != nil || len(omitted) != 0 {
		t.Fatalf("Encode() omitted %v, %v", omitted, err)
	}
	return block
}

func TestPublishedBlockStaysReadable(t *testing.T) {
	t.Parallel()
	want := []Block{{Note: demoNote()}}
	if got := Blocks("feat: add mul\n\n" + demoBlock + "\n"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Blocks() = %+v, want %+v", got, want)
	}
	if got := string(encodeRecords(demoNote(), []string{"math.py"}, nil)); got != demoRecords {
		t.Fatalf("records = %q, want %q", got, demoRecords)
	}
}

func TestBlockKeepsTheWholeNote(t *testing.T) {
	t.Parallel()
	blob := strings.Repeat("ab", 32)
	agent := model.Attribution{Author: model.AuthorAI, Agent: "a b", Model: "m%é", Session: "-"}
	edited := model.Attribution{Author: model.AuthorHumanOverride, Identity: "ada", Agent: "a b"}
	data, err := os.ReadFile("../notes/testdata/note-v4.json")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := notes.Decode(bytes.ReplaceAll(data, []byte("abcd1234"), []byte(blob)))
	if err != nil {
		t.Fatal(err)
	}
	for name, note := range map[string]model.Note{
		"stored note": stored,
		"values that need escapes, gaps, and empty files": {
			Version: model.NoteVersion,
			Files: map[string]model.NoteFile{
				"dir/a file=1.txt": {Blob: blob, Ranges: []model.Range{
					{Start: 1, End: 3, Attribution: model.Attribution{Author: model.AuthorUntracked}},
					{Start: 4, End: 4, Attribution: agent},
					{Start: 5, End: 9, Attribution: model.Attribution{Author: model.AuthorHuman}},
					{Start: 10, End: 12, Attribution: edited},
					{Start: 13, End: 20, Attribution: model.Attribution{Author: model.AuthorUntracked}},
				}},
				"-":         {Blob: blob},
				"untracked": {Blob: blob, Ranges: []model.Range{{Start: 1, End: 7, Attribution: model.Attribution{Author: model.AuthorUntracked}}}},
			},
			Sessions: map[string]model.NoteSession{"a b::-": {Agent: "a b", Deleted: 2}},
		},
	} {
		block := encoded(t, note)
		for _, line := range strings.Split(block, "\n") {
			if len(line) > lineColumns {
				t.Errorf("%s: line of %d columns: %q", name, len(line), line)
			}
		}
		if got := Blocks(block); !reflect.DeepEqual(got, []Block{{Note: note}}) {
			t.Errorf("%s: Blocks() = %+v, want %+v", name, got, note)
		}
	}
}

func TestBlocksFindsBlocksWhereForgesPutThem(t *testing.T) {
	t.Parallel()
	first, second := demoNote(), demoNote()
	second.Sessions = map[string]model.NoteSession{}
	a, b := encoded(t, first), encoded(t, second)
	want := []Block{{Note: first}, {Note: second}}
	for name, message := range map[string]string{
		"forge squash":     "x (#1)\n\n* one\n\n" + a + "\n\n* two\n\nbody\n\n" + b + "\nCo-authored-by: A <a@example.invalid>\n",
		"adjacent":         a + "\n" + b,
		"git merge squash": "    " + strings.ReplaceAll(a, "\n", "\n    ") + "\n\n    " + strings.ReplaceAll(b, "\n", "\n    "),
		"CRLF":             strings.ReplaceAll(a+"\n\n"+b+"\n", "\n", "\r\n"),
		"folded text next": a + "\n not part of the payload\n" + b + "\n",
		"unknown version":  strings.Replace(a, "v1", "v2", 1) + "\n" + a + "\n" + b,
		"broken one first": strings.Replace(a, "H4s", "H4t", 1) + "\n" + a + "\n" + b,
	} {
		if got := Blocks(message); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Blocks() = %+v, want both blocks", name, got)
		}
	}
}

func TestBlocksIgnoresDamagedBlocks(t *testing.T) {
	t.Parallel()
	const blob = "d32f681bf066aa243b67cc8172887b2b18aac117"
	good := encoded(t, demoNote())
	lines := strings.Split(good, "\n")
	messages := map[string]string{
		"cut line":      strings.Join(lines[:len(lines)-1], "\n"),
		"lost indent":   strings.Replace(good, "\n ", "\n", 1),
		"length wrong":  strings.Replace(good, "v1 ", "v1 1", 1),
		"not base64":    "Attributed: v1 4 !!!!",
		"not gzip":      "Attributed: v1 4 AAAA",
		"changed byte":  good[:80] + "x" + good[81:],
		"second stream": fold(base64.StdEncoding.EncodeToString(append(gzipped(t, demoRecords), gzipped(t, demoRecords)...))),
	}
	for name, records := range map[string]string{
		"no final newline":    strings.TrimSuffix(demoRecords, "\n"),
		"unknown record":      demoRecords + "z 1\n",
		"empty record":        demoRecords + "\n",
		"unknown who":         "w x ada\n",
		"missing field":       "w a claude\n",
		"who out of range":    "w h ada\nf " + blob + " 1 a 1=2\n",
		"who zero":            "w h ada\nf " + blob + " 1 a 1=0\n",
		"time out of range":   "w a c m s\nf " + blob + " 1 a 1=1.1\n",
		"overlapping ranges":  "w h ada\nf " + blob + " 3 a 1-2=1 2-3=1\n",
		"reversed range":      "w h ada\nf " + blob + " 3 a 2-1=1\n",
		"range past the end":  "w h ada\nf " + blob + " 3 a 1-4=1\n",
		"range at line zero":  "w h ada\nf " + blob + " 3 a 0-1=1\n",
		"too many lines":      "f " + blob + " 1000001 a\n",
		"signed number":       "f " + blob + " +1 a\n",
		"padded number":       "f " + blob + " 01 a\n",
		"short blob":          "f d32f681 1 a\n",
		"uppercase blob":      "f " + strings.ToUpper(blob) + " 1 a\n",
		"path outside":        "f " + blob + " 1 ../a\n",
		"git directory":       "f " + blob + " 1 .git/config\n",
		"path twice":          "f " + blob + " 1 a\nx " + blob + " 1 a\n",
		"cut escape":          "f " + blob + " 1 a%2\n",
		"bad escape":          "f " + blob + " 1 a%ZZ\n",
		"escaped NUL":         "f " + blob + " 1 a%00\n",
		"invalid UTF-8":       "w h ada\nf " + blob + " 1 a%FF\n",
		"identity not a name": "w h Ada%20L\nf " + blob + " 1 a 1=1\n",
		"time not a time":     "w a c m s\nt noon\nf " + blob + " 1 a 1=1.1\n",
		"session twice":       "s c s m - - 0 0 0 0\ns c s m - - 0 0 0 0\n",
		"extra omitted field": "x " + blob + " 1 a 1=1\n",
		"too many records":    demoRecords + strings.Repeat("w h ada\n", maxBlockRecordBytes/8),
	} {
		messages[name] = blockOf(t, records)
	}
	for name, message := range messages {
		if got := Blocks(message); len(got) != 0 {
			t.Errorf("%s: Blocks() = %+v, want none", name, got)
		}
	}
}

func gzipped(t *testing.T, records string) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.SplitN(blockOf(t, records), " ", 4)[3], "\n ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A few long values that many ranges name would decode to a note thousands of
// times the size of the message.
func TestBlocksBoundsWhatAMessageDecodesTo(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 1024)
	var records strings.Builder
	fmt.Fprintf(&records, "w a %s %s %s\nf %s 20000 a", long, long, long, strings.Repeat("a", 40))
	for line := 1; line <= 20000; line++ {
		fmt.Fprintf(&records, " %d=1", line)
	}
	records.WriteString("\n")
	block := blockOf(t, records.String())
	if got := Blocks(block); len(got) != 0 {
		t.Fatal("a block that decodes to a 60 MB note was read")
	}
	if got := Blocks(strings.Repeat(encoded(t, demoNote())+"\n", maxBlocks+5)); len(got) != maxBlocks {
		t.Fatalf("Blocks() read %d blocks, want %d", len(got), maxBlocks)
	}
	if got := Blocks(encoded(t, demoNote()) + strings.Repeat("\n", maxMessageBytes)); len(got) != 0 {
		t.Fatal("a message past the size limit was read")
	}
}

func TestEncodeLeavesOutTheFilesWithTheMostRanges(t *testing.T) {
	t.Parallel()
	note := demoNote()
	for name, ranges := range map[string]int{"huge.txt": 6000, "large.txt": 3000, "small.txt": 2} {
		file := model.NoteFile{Blob: strings.Repeat("c", 40)}
		for line := 1; line <= ranges; line++ {
			value := model.Attribution{Author: model.AuthorHuman, Identity: "ada"}
			if line*line%7 < 3 {
				value = model.Attribution{Author: model.AuthorUntracked}
			}
			if last := len(file.Ranges) - 1; last >= 0 && file.Ranges[last].Attribution == value {
				file.Ranges[last].End = line
				continue
			}
			file.Ranges = append(file.Ranges, model.Range{Start: line, End: line, Attribution: value})
		}
		note.Files[name] = file
	}
	const limit = 1024
	block, omitted, err := Encode(note, limit)
	if err != nil || len(block) > limit || !reflect.DeepEqual(omitted, []string{"huge.txt", "large.txt"}) {
		t.Fatalf("Encode() = %d bytes, omitted %v, %v", len(block), omitted, err)
	}
	delete(note.Files, "huge.txt")
	delete(note.Files, "large.txt")
	if got := Blocks(block); !reflect.DeepEqual(got, []Block{{Note: note, Omitted: omitted}}) {
		t.Fatalf("Blocks() = %+v, want the files that fit and the omitted paths", got)
	}
	if _, _, err := Encode(note, 100); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Encode() with 100 bytes = %v, want ErrTooLarge", err)
	}
	note.Version = 3
	if _, _, err := Encode(note, limit); err == nil {
		t.Fatal("Encode() accepted an old note version")
	}
}

func FuzzBlocks(f *testing.F) {
	f.Add("x\n\n" + demoBlock + "\n")
	f.Add("Attributed: v1 4 AAAA\n")
	f.Fuzz(func(t *testing.T, message string) {
		for _, block := range Blocks(message) {
			if _, err := notes.Encode(block.Note); err != nil {
				t.Fatalf("Blocks() returned an invalid note: %v", err)
			}
		}
	})
}

// FuzzRecords reaches the record grammar, which compression hides from
// FuzzBlocks. What decodes must survive another round.
func FuzzRecords(f *testing.F) {
	f.Add(demoRecords)
	f.Add("w h 0\n")
	f.Add("w o ada c m s\nt 2026-11-30T14:33:51Z\nf " + strings.Repeat("a", 40) + " 9 a%20b 2=1.1 4-5=1\nx " + strings.Repeat("b", 64) + " 0 -\n")
	f.Fuzz(func(t *testing.T, records string) {
		block, err := decodeRecords(records, &budget{note: notes.MaxEncodedBytes})
		if err != nil {
			return
		}
		again := Blocks(encoded(t, block.Note))
		if len(again) != 1 || !reflect.DeepEqual(again[0].Note, block.Note) {
			t.Fatalf("round trip = %+v, want %+v", again, block.Note)
		}
	})
}
