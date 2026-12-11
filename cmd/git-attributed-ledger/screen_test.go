package main

import (
	"strings"
	"testing"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/ledgercmd"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
)

func TestKeyboardAndResize(t *testing.T) {
	s := tcell.NewSimulationScreen("UTF-8")
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	defer s.Fini()
	s.SetSize(90, 15)
	rows := []entry{
		{CommitSummary: gitcmd.CommitSummary{ID: strings.Repeat("1", 40), Subject: "uncovered"}, problem: "no note"},
		{CommitSummary: gitcmd.CommitSummary{ID: strings.Repeat("2", 40), Subject: "new work"}, counts: counts{ai: 7}, human: 3,
			sources: map[source]counts{{"codex", "test-model"}: {ai: 7}}},
	}
	v := viewer{rows: rows, options: ledgercmd.Options{Filter: "all"}, summary: summarize(rows)}
	v.filter()
	check := func(want ...string) {
		t.Helper()
		s.Clear()
		v.render(s)
		s.Show()
		var b strings.Builder
		cells, w, _ := s.GetContents()
		for i, c := range cells {
			if i%w == 0 {
				b.WriteByte('\n')
			}
			b.WriteString(string(c.Runes))
		}
		for _, part := range want {
			if !strings.Contains(b.String(), part) {
				t.Fatalf("missing %q in %s", part, b.String())
			}
		}
	}
	key := func(code tcell.Key) {
		t.Helper()
		_, height := s.Size()
		v.key(tcell.NewEventKey(code, 0, tcell.ModNone), height)
	}
	typ := func(text string) {
		for _, r := range text {
			v.key(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone), 15)
		}
	}
	check("1/2 attributed (50%)", "2 shown", "> 11111111")
	key(tcell.KeyEnter)
	check("Unattributed - no note", "counts are unknown")
	key(tcell.KeyEsc)
	typ("j")
	key(tcell.KeyEnter)
	check("7 AI   3 human", "test-model", "codex")
	key(tcell.KeyEsc)
	check("> 22222222")
	key(tcell.KeyTab)
	check("1 shown   attributed", "> 22222222")
	key(tcell.KeyTab)
	check("1 shown   unattributed", "> 11111111")
	key(tcell.KeyEsc)
	typ("/xyz")
	check("No matches")
	key(tcell.KeyEsc)
	typ("/codexx")
	key(tcell.KeyBackspace2)
	key(tcell.KeyEnter)
	s.SetSize(36, 8)
	check("1 shown", "> 22222222  7/3")
	key(tcell.KeyEnter)
	key(tcell.KeyPgDn)
	check("7 AI   3 human")
	s.SetSize(10, 3)
	check("Resize")
}

func TestFitAndWrap(t *testing.T) {
	const text = "a界αe\u0301 and more"
	if got := fit(text, 4); got != "a界…" {
		t.Errorf("clip: %q", got)
	}
	lines := wrap(text, 4)
	if strings.Join(lines, "") != text {
		t.Fatalf("wrap lost characters: %q", lines)
	}
	for _, line := range lines {
		if uniseg.StringWidth(line) > 4 {
			t.Errorf("too wide: %q", line)
		}
	}
}
