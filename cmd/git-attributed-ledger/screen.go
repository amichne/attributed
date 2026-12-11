package main

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/ledgercmd"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
)

type viewer struct {
	options             ledgercmd.Options
	rows, visible       []entry
	summary             summary
	cursor, top, offset int
	detail, searching   bool
	priorSearch         string
	accent              tcell.Style
}

func browse(repo *gitcmd.Repo, o ledgercmd.Options) error {
	screen, err := tcell.NewScreen()
	if err != nil {
		return fmt.Errorf("open terminal (try --plain): %w", err)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(stop)
	if err := screen.Init(); err != nil {
		return fmt.Errorf("initialize terminal (try --plain): %w", err)
	}
	defer screen.Fini()
	screen.RegisterRuneFallback('…', "~")
	events := make(chan tcell.Event)
	done := make(chan struct{})
	defer close(done)
	go screen.ChannelEvents(events, done)

	v := viewer{options: o, detail: o.Commit != "", accent: tcell.StyleDefault.Bold(true)}
	if _, disabled := os.LookupEnv("NO_COLOR"); !disabled {
		v.accent = v.accent.Foreground(tcell.ColorAqua)
	}
	type result struct {
		rows []entry
		err  error
	}
	loaded := make(chan result, 1)
	go func() {
		rows, err := history(repo, o)
		loaded <- result{rows, err}
	}()
	for {
		screen.Clear()
		if loaded != nil {
			draw(screen, 0, "Reading local history...   q quit", v.accent)
		} else {
			v.render(screen)
		}
		screen.Show()
		select {
		case <-stop:
			return nil
		case r := <-loaded:
			if r.err != nil {
				return r.err
			}
			loaded = nil
			v.rows, v.summary = r.rows, summarize(r.rows)
			v.filter()
		case ev := <-events:
			switch k := ev.(type) {
			case nil:
				return nil
			case *tcell.EventError:
				return k
			case *tcell.EventResize:
				screen.Sync()
			case *tcell.EventKey:
				_, h := screen.Size()
				if k.Key() == tcell.KeyCtrlC || !v.searching && k.Rune() == 'q' ||
					loaded == nil && v.key(k, h) {
					return nil
				}
			}
		}
	}
}

func (v *viewer) filter() {
	v.visible = v.visible[:0]
	for _, e := range v.rows {
		if e.matches(v.options) {
			v.visible = append(v.visible, e)
		}
	}
	v.cursor, v.top, v.offset = 0, 0, 0
}

func (v *viewer) key(k *tcell.EventKey, h int) bool {
	if v.searching {
		switch k.Key() {
		case tcell.KeyEsc:
			v.options.Search = v.priorSearch
			v.searching = false
		case tcell.KeyEnter:
			v.searching = false
		case tcell.KeyBackspace, tcell.KeyBackspace2:
			s := v.options.Search
			_, size := utf8.DecodeLastRuneInString(s)
			v.options.Search = s[:len(s)-size]
		case tcell.KeyRune:
			v.options.Search += string(k.Rune())
		}
		v.filter()
		return false
	}
	step := 0
	switch {
	case k.Key() == tcell.KeyUp || k.Rune() == 'k':
		step = -1
	case k.Key() == tcell.KeyDown || k.Rune() == 'j':
		step = 1
	case k.Key() == tcell.KeyPgDn:
		step = max(1, h-6)
	case k.Key() == tcell.KeyPgUp:
		step = -max(1, h-6)
	case k.Key() == tcell.KeyEsc || k.Key() == tcell.KeyLeft:
		if v.detail {
			v.detail, v.offset = false, 0
			return v.options.Commit != ""
		}
		v.options = ledgercmd.Options{Filter: "all", Limit: v.options.Limit}
		v.filter()
	case !v.detail && (k.Key() == tcell.KeyEnter || k.Key() == tcell.KeyRight):
		v.detail = len(v.visible) != 0
	case !v.detail && k.Key() == tcell.KeyTab:
		switch v.options.Filter {
		case "all":
			v.options.Filter = "attributed"
		case "attributed":
			v.options.Filter = "unattributed"
		default:
			v.options.Filter = "all"
		}
		v.filter()
	case !v.detail && k.Rune() == '/':
		v.searching, v.priorSearch = true, v.options.Search
	}
	if v.detail {
		v.offset = max(0, v.offset+step)
	} else {
		v.cursor = max(0, min(len(v.visible)-1, v.cursor+step))
	}
	return false
}

func draw(s tcell.Screen, y int, text string, style tcell.Style) {
	w, _ := s.Size()
	g := uniseg.NewGraphemes(fit(text, w))
	x := 0
	for g.Next() {
		s.SetCell(x, y, style, g.Runes()...)
		x += g.Width()
	}
}

func (v *viewer) render(s tcell.Screen) {
	w, h := s.Size()
	base := tcell.StyleDefault
	if h < 6 || w < 24 {
		draw(s, 0, "Resize or q to quit", base)
		return
	}
	if v.detail {
		draw(s, 0, "  Commit   /   added lines", v.accent)
		var lines []string
		for _, line := range v.visible[v.cursor].details() {
			lines = append(lines, wrap(line, w-2)...)
		}
		v.offset = max(0, min(len(lines)-(h-2), v.offset))
		for i, line := range lines[v.offset:] {
			if i >= h-2 {
				break
			}
			style := base
			if strings.HasPrefix(line, "     AI   EDITED") || strings.HasSuffix(line, " untracked") {
				style = v.accent
			}
			draw(s, i+1, "  "+line, style)
		}
		help := "  Esc back   q quit   j/k scroll"
		if w < len(help) {
			help = "Esc back  q quit  j/k"
		}
		draw(s, h-1, help, base.Dim(true))
		return
	}

	title := v.summary.coverage(w)
	if w >= 36 {
		title = "  Ledger   " + title
	}
	draw(s, 0, title, v.accent)
	y := 1
	if w >= 60 && h >= 9 && v.summary.total > 0 {
		draw(s, y, "  "+v.summary.lines(), base)
		y++
	}
	draw(s, y, fmt.Sprintf("  %d shown   %s", len(v.visible), filters(v.options)), base.Dim(true))
	draw(s, y+1, "  "+header(w-2), base.Bold(true))
	y += 2
	height := h - 1 - y
	v.top = max(0, min(v.top, len(v.visible)-height))
	v.top = max(v.cursor-height+1, min(v.cursor, v.top))
	if len(v.visible) == 0 {
		msg := "No matches. Esc clears filters."
		if len(v.rows) == 0 {
			msg = "No commits yet."
		}
		draw(s, y, "  "+msg, base)
	}
	for i := v.top; i < min(len(v.visible), v.top+height); i++ {
		prefix, style := "  ", base
		if i == v.cursor {
			prefix, style = "> ", base.Reverse(true)
		}
		draw(s, y+i-v.top, prefix+v.visible[i].row(w-2), style)
	}
	help := "  j/k move   Enter open   / search   Tab filter   Esc clear   q quit"
	if w < len(help) {
		help = "  j/k move  Enter open  / search  Tab filter  q quit"
	}
	if w < len(help) {
		help = "j/k  Enter  /  Tab  q"
	}
	if v.searching {
		help = "  / " + printable(v.options.Search) + "_"
	}
	draw(s, h-1, help, v.accent)
}
