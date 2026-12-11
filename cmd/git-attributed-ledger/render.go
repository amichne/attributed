package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/amichne/attributed/internal/ledgercmd"
	"github.com/rivo/uniseg"
)

type summary struct {
	total, attributed, ai, human, untracked int
}

func summarize(rows []entry) summary {
	s := summary{total: len(rows)}
	for _, e := range rows {
		if e.attributed() {
			s.attributed++
		}
		s.ai += e.ai
		s.human += e.human
		s.untracked += e.untracked
	}
	return s
}

func (s summary) coverage(width int) string {
	if s.total == 0 {
		return "No commits yet"
	}
	text := fmt.Sprintf("%d/%d attributed (%.0f%%)", s.attributed, s.total, 100*float64(s.attributed)/float64(s.total))
	if width >= 53 {
		text += fmt.Sprintf("   %d unattributed", s.total-s.attributed)
	}
	return text
}

func (s summary) lines() string {
	if s.ai+s.human+s.untracked == 0 {
		return "No added lines with attribution data"
	}
	return fmt.Sprintf("Added lines in notes   %d AI   %d human   %d untracked", s.ai, s.human, s.untracked)
}

func filters(o ledgercmd.Options) string {
	parts := []string{o.Filter}
	for _, f := range []struct{ label, value string }{
		{"author", o.Author}, {"harness", o.Harness}, {"model", o.Model}, {"/", o.Search},
	} {
		if f.value != "" {
			parts = append(parts, f.label+" "+printable(f.value))
		}
	}
	return strings.Join(parts, "   ")
}

func header(w int) string {
	text := "COMMIT    "
	if w >= 65 {
		text += "DATE        "
	}
	if w >= 48 {
		text += "    AI   HUMAN  UNTRACKED  "
	} else {
		text += "AI/HUMAN   "
	}
	if w >= 100 {
		text += "AUTHOR                "
	}
	return text + "SUBJECT"
}

func (e entry) row(w int) string {
	text := e.ID[:8] + "  "
	if w >= 65 {
		text += e.Date + "  "
	}
	if w >= 48 {
		if e.problem != "" {
			text += fmt.Sprintf("%-27s", e.problem)
		} else {
			text += fmt.Sprintf("%6d %7d  %9d  ", e.ai, e.human, e.untracked)
		}
	} else {
		split := e.problem
		if split == "" {
			split = fmt.Sprintf("%d/%d", e.ai, e.human)
		}
		text += fmt.Sprintf("%-11s", fit(split, 10))
	}
	if w >= 100 {
		author := fit(e.Author, 20)
		text += author + strings.Repeat(" ", 22-uniseg.StringWidth(author))
	}
	return text + e.Subject
}

func (e entry) details() []string {
	lines := []string{e.ID, e.Date + "   " + e.Author, e.Subject, ""}
	if e.problem != "" {
		return append(lines, "Unattributed - "+e.problem, "AI and human counts are unknown.")
	}
	lines = append(lines, fmt.Sprintf("%d AI   %d human   %d untracked", e.ai, e.human, e.untracked))
	if e.ai+e.human+e.untracked == 0 {
		return append(lines, "No added text lines.")
	}
	if e.overrides > 0 {
		lines = append(lines, fmt.Sprintf("Human includes %d edits of AI lines.", e.overrides))
	}
	if len(e.sources) != 0 {
		for _, label := range []string{"MODEL", "HARNESS"} {
			lines = append(lines, "", "     AI   EDITED   "+label)
			for _, g := range e.groups(label == "MODEL") {
				lines = append(lines, fmt.Sprintf("%7d %8d   %s", g.ai, g.overrides, g.name))
			}
		}
	}
	return lines
}

// fit clips terminal cells at grapheme boundaries, leaving identifiers intact
// ahead of secondary columns even when the subject is very long.
func fit(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if uniseg.StringWidth(text) <= width {
		return text
	}
	g := uniseg.NewGraphemes(text)
	end := 0
	for g.Next() {
		width -= g.Width()
		if width < 1 {
			break
		}
		_, end = g.Positions()
	}
	return text[:end] + "…"
}

func plain(out io.Writer, rows []entry, o ledgercmd.Options) error {
	var lines []string
	if o.Commit != "" {
		lines = rows[0].details()
	} else {
		s := summarize(rows)
		lines = append(lines, s.coverage(100))
		if len(rows) > 0 {
			var body []string
			for _, e := range rows {
				if e.matches(o) {
					body = append(body, e.row(100))
				}
			}
			lines = append(lines, s.lines(), fmt.Sprintf("%d shown   %s", len(body), filters(o)), "")
			if len(body) == 0 {
				lines = append(lines, "No matching commits")
			} else {
				lines = append(lines, header(100))
				lines = append(lines, body...)
			}
		}
	}
	_, err := fmt.Fprintln(out, strings.Join(lines, "\n"))
	return err
}

// Keep the full commit ID, subject, and source names accessible in detail.
func wrap(text string, width int) []string {
	var lines []string
	start, used := 0, 0
	breakAt, breakWidth := 0, 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		if used+g.Width() > width {
			pos, _ := g.Positions()
			if breakAt > start {
				pos = breakAt
				used -= breakWidth
			} else {
				used = 0
			}
			lines = append(lines, text[start:pos])
			start = pos
		}
		used += g.Width()
		if g.Str() == " " && used > width/2 {
			_, breakAt = g.Positions()
			breakWidth = used
		}
	}
	return append(lines, text[start:])
}
