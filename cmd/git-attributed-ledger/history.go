package main

import (
	"cmp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/amichne/attributed/internal/gitcmd"
	"github.com/amichne/attributed/internal/ledgercmd"
	"github.com/amichne/attributed/internal/model"
	"github.com/amichne/attributed/internal/notes"
)

type source struct {
	harness, model string
}

type counts struct {
	ai, overrides int
}

type entry struct {
	gitcmd.CommitSummary
	problem string
	counts
	human, untracked int
	sources          map[source]counts
}

func (e entry) attributed() bool { return e.ai+e.human > 0 }

func history(repo *gitcmd.Repo, o ledgercmd.Options) ([]entry, error) {
	defer repo.AvoidLazyFetch()()
	var start string
	var err error
	if o.Commit != "" {
		start, err = repo.ResolveCommit(o.Commit)
		o.Limit = 1
	} else {
		start, err = repo.Head()
	}
	if err != nil || start == "" {
		return nil, err
	}
	commits, err := repo.RecentCommits(start, o.Limit)
	if err != nil {
		return nil, err
	}
	index, err := repo.ListNotes()
	if err != nil {
		return nil, err
	}
	defer repo.StartBatch()()
	rows := make([]entry, len(commits))
	for i, commit := range commits {
		commit.Subject, commit.Author = printable(commit.Subject), printable(commit.Author)
		rows[i] = inspect(repo, commit, index[commit.ID])
	}
	return rows, nil
}

// Missing evidence stays visible, and one unreadable note never hides its neighbors.
func inspect(repo *gitcmd.Repo, commit gitcmd.CommitSummary, oid string) entry {
	e := entry{CommitSummary: commit}
	if oid == "" {
		e.problem = "no note"
		return e
	}
	data, err := repo.ReadNoteBlob(oid)
	if err != nil {
		e.problem = "unreadable note"
		return e
	}
	note, err := notes.Decode(data)
	if err != nil {
		e.problem = "invalid note"
		return e
	}
	adds, err := repo.Additions(commit)
	if err != nil {
		e.problem = "diff unavailable"
		return e
	}
	e.tally(note, adds)
	return e
}

// A note covers entire files, including inherited lines. Intersect the
// added spans with the note ranges, counting each added line exactly once.
func (e *entry) tally(note model.Note, adds []gitcmd.Addition) {
	e.sources = make(map[source]counts)
	for _, add := range adds {
		file, ok := note.Files[add.Path]
		if !ok {
			e.untracked += add.Count
			continue
		}
		last := add.Start + add.Count - 1
		ranges := file.Ranges
		if file.Blob != add.Blob || len(ranges) == 0 || ranges[len(ranges)-1].End < last {
			*e = entry{CommitSummary: e.CommitSummary, problem: "stale note"}
			return
		}
		first := sort.Search(len(ranges), func(i int) bool { return ranges[i].End >= add.Start })
		for _, r := range ranges[first:] {
			if r.Start > last {
				break
			}
			n := min(last, r.End) - max(add.Start, r.Start) + 1
			switch r.Author {
			case model.AuthorHuman:
				e.human += n
			case model.AuthorUntracked:
				e.untracked += n
			case model.AuthorAI, model.AuthorHumanOverride:
				key := source{r.Agent, r.Model}
				if key.model == "" {
					key.model = "unknown"
				}
				c := e.sources[key]
				if r.Author == model.AuthorAI {
					c.ai += n
					e.ai += n
				} else {
					c.overrides += n
					e.overrides += n
					e.human += n
				}
				e.sources[key] = c
			}
		}
	}
}

type group struct {
	name string
	counts
}

// groups rolls up pairs separately for the two detail tables.
func (e entry) groups(byModel bool) []group {
	totals := map[string]counts{}
	for key, c := range e.sources {
		name := key.harness
		if byModel {
			name = key.model
		}
		t := totals[name]
		t.ai += c.ai
		t.overrides += c.overrides
		totals[name] = t
	}
	var groups []group
	for name, c := range totals {
		groups = append(groups, group{name, c})
	}
	slices.SortFunc(groups, func(a, b group) int {
		return cmp.Or(cmp.Compare(b.ai, a.ai), cmp.Compare(b.overrides, a.overrides), cmp.Compare(a.name, b.name))
	})
	return groups
}

func contains(s, query string) bool {
	return query == "" || strings.Contains(strings.ToLower(s), strings.ToLower(query))
}

func (e entry) matches(o ledgercmd.Options) bool {
	if o.Filter == "attributed" && !e.attributed() || o.Filter == "unattributed" && e.attributed() ||
		!contains(e.Author, o.Author) {
		return false
	}
	match := contains(e.ID, o.Search) || contains(e.Author, o.Search) || contains(e.Subject, o.Search)
	if o.Harness == "" && o.Model == "" && match {
		return true
	}
	for key := range e.sources {
		if contains(key.harness, o.Harness) && contains(key.model, o.Model) &&
			(match || contains(key.harness, o.Search) || contains(key.model, o.Search)) {
			return true
		}
	}
	return false
}

// Git subjects and author names can carry terminal controls.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
