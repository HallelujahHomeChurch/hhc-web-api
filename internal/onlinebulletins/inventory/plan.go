// Package inventory produces private, read-only previews. A preview is never
// publication authority. Names and PDF text must not reach the output.
package inventory

import (
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type Source struct {
	Number         int
	Name, SHA256   string
	Series, Locale string
	Kind           string // complete, part, damaged, uncertain
	// Optional verified revision date, never filesystem mtime.
	RevisionDate string
}

// Edition is the state of one general issue in CMS, across both languages.
// Leave SHA256 empty when only a listing (not a source snapshot) was available.
type Edition struct {
	Number                              int
	Aliases                             []int
	Status                              string
	PDF, Traditional, Simplified, Draft bool
	SHA256                              string
}

type Row struct {
	Number          int
	Action          string
	SHA256          string
	Updated         bool
	CompareRequired bool
}

var (
	digest       = regexp.MustCompile("^[a-f0-9]{64}$")
	updatePrefix = regexp.MustCompile(`^(?:最新(?:更新|更正)?|更新|更正)(?:版)?[-_]*(?:繁體)?[-_]*(?:([0-9]{1,2})[-_]+)?(?:第)?([0-9]{3,})(?:[^0-9]|$)`)
	plainPrefix  = regexp.MustCompile(`^(?:[0-9]{4}[.][0-9]{2}[.][0-9]{2}[-_])?(?:繁體版?[-_]*)?(?:第)?([0-9]{3,4})(?:[^0-9]|$)`)
	updateSuffix = regexp.MustCompile(`[(](?:更新|更正)(?:版)?([0-9]{0,2})[)]$`)
	errSnapshot  = errors.New("invalid inventory snapshot")
)

func rank(s Source) (int, bool) {
	name := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		if r >= 0xff01 && r <= 0xff5e {
			return r - 0xfee0
		}
		return unicode.ToLower(r)
	}, s.Name)
	if !strings.HasSuffix(name, ".pdf") || strings.ContainsAny(name, "/\\") {
		return 0, false
	}
	name = strings.TrimSuffix(name, ".pdf")
	if base := plainPrefix.FindStringSubmatch(name); base != nil && base[1] != strconv.Itoa(s.Number) {
		return 0, false
	}
	prefix := updatePrefix.FindStringSubmatch(name)
	suffix := updateSuffix.FindStringSubmatch(name)
	if prefix == nil && (strings.HasPrefix(name, "更新") || strings.HasPrefix(name, "更正") || strings.HasPrefix(name, "最新")) {
		return 0, false
	}
	if prefix == nil && suffix == nil {
		return 0, true
	}
	if prefix != nil && prefix[2] != strconv.Itoa(s.Number) {
		return 0, false
	}
	rank := 0
	for _, marker := range [][]string{prefix, suffix} {
		if marker == nil || marker[1] == "" {
			continue
		}
		n, err := strconv.Atoi(marker[1])
		if err != nil || n < 1 || (rank != 0 && rank != n) {
			return 0, false
		}
		rank = n
	}
	return max(1, rank), true
}

// Distinct variants with an equal rank require explicit dates on every
// candidate. An unreadable possible update prevents silently using an old PDF.
func selectFile(number int, files []Source) Row {
	r := Row{Number: number, Action: "no-source"}
	best, unresolved := -1, -1
	latestUpdate := ""
	candidates := map[string]string{}
	for _, s := range files {
		if s.Kind == "part" {
			continue
		}
		level, ok := rank(s)
		if ok && s.Kind == "uncertain" {
			unresolved = max(unresolved, level)
			continue
		}
		if !ok || s.Kind != "complete" || !digest.MatchString(s.SHA256) {
			return Row{Number: number, Action: "check-source"}
		}
		if level > 0 {
			latestUpdate = max(latestUpdate, s.RevisionDate)
		}
		if level < best {
			continue
		}
		if level > best {
			clear(candidates)
			best = level
		}
		candidates[s.SHA256] = max(candidates[s.SHA256], s.RevisionDate)
	}
	if unresolved >= 0 && unresolved >= best {
		return Row{Number: number, Action: "check-source"}
	}
	if len(candidates) == 0 {
		return r
	}
	latest := ""
	for _, date := range candidates {
		latest = max(latest, date)
	}
	if latest != "" && latestUpdate > latest {
		return Row{Number: number, Action: "conflict"}
	}
	for hash, date := range candidates {
		if len(candidates) > 1 && date == "" {
			return Row{Number: number, Action: "conflict"}
		}
		if date == latest {
			if r.SHA256 != "" {
				return Row{Number: number, Action: "conflict"}
			}
			r.SHA256 = hash
		}
	}
	r.Updated = best > 0
	r.Action = "missing"
	return r
}

func match(r Row, c Edition) Row {
	r.CompareRequired = c.PDF && (c.SHA256 == "" || r.SHA256 != c.SHA256)
	switch {
	case c.Status == "unpublished" || c.Status == "archived":
		r.Action = "withdrawn"
	case c.Draft || c.Status == "draft":
		r.Action = "draft"
	case c.Status != "published" || !c.PDF || c.Simplified && !c.Traditional:
		r.Action = "check-cms"
	case r.Action == "conflict" || r.Action == "check-source": // Preserve uncertainty.
	case c.SHA256 != "" && r.SHA256 != "" && r.SHA256 != c.SHA256:
		r.Action = "compare"
	case c.Traditional && c.Simplified:
		r.Action = "migrate"
	case c.Traditional:
		r.Action = "derive"
	default:
		r.Action = "add-reading"
	}
	return r
}

// Plan collapses aliases before selection. Unknown numbers are not inferred
// from gaps, and no row can be sent to a release or notification queue.
func Plan(files []Source, snapshot []Edition) ([]Row, error) {
	aliases := make(map[int]int)
	editions := make(map[int]Edition)
	groups := make(map[int][]Source)
	for _, e := range snapshot {
		if e.SHA256 != "" && !digest.MatchString(e.SHA256) {
			return nil, errSnapshot
		}
		for _, n := range append([]int{e.Number}, e.Aliases...) {
			if n <= 0 || aliases[n] != 0 {
				return nil, errSnapshot
			}
			aliases[n] = e.Number
		}
		editions[e.Number] = e
		groups[e.Number] = nil
	}
	for _, f := range files {
		if f.Series != "general" || f.Locale != "zh-Hant" {
			continue
		}
		n := f.Number
		if n <= 0 || f.Name == "" {
			return nil, errSnapshot
		}
		if f.RevisionDate != "" {
			if _, err := time.Parse(time.DateOnly, f.RevisionDate); err != nil {
				return nil, errSnapshot
			}
		}
		if aliases[n] > 0 {
			n = aliases[n]
		}
		groups[n] = append(groups[n], f)
	}
	owners := map[string]int{}
	record := func(hash string, n int) {
		if hash == "" {
			return
		}
		if old, exists := owners[hash]; exists && old != n {
			owners[hash] = -1
		} else {
			owners[hash] = n
		}
	}
	for n, g := range groups {
		for _, s := range g {
			if s.Kind == "complete" {
				record(s.SHA256, n)
			}
		}
		record(editions[n].SHA256, n)
	}
	rows := make([]Row, 0, len(groups))
	for n, group := range groups {
		r := selectFile(n, group)
		if owners[r.SHA256] == -1 {
			r = Row{Number: n, Action: "conflict"}
		}
		if c, ok := editions[n]; ok {
			r = match(r, c)
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Number > rows[j].Number })
	return rows, nil
}
