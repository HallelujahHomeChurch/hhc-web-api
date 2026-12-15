package onlinebulletins

import (
	"math"
	"sort"
	"strings"
	"unicode/utf8"
)

// Two measured A4 exports. Older PDFs use integer points in their media box.
// Keep each page's dimensions and the existing image and masking checks.
func historicalA4(page GeometryPage) bool {
	return integerA4(page) ||
		(math.Abs(page.Width-595.22) <= .02 && math.Abs(page.Height-842) <= .02)
}

// legacySidebarBoxes corrects a measured Poppler XML artifact in the old A4
// vertical masthead. Only both exact, complete fixed columns qualify. Keep
// every original run (including its text and emphasis) in the document.
func legacySidebarBoxes(page GeometryPage) map[GeometryText]Box {
	if page.Number < 4 || !historicalA4(page) {
		return nil
	}
	// Horizontal announcements may start in the same margin. Inspect
	// only malformed vertical runs, leaving all page content untouched.
	var runs []GeometryText
	for _, part := range page.Texts {
		if part.Box.Width <= 0 || splitTitleRun(page, part) {
			if len(runs) >= 6 {
				return nil
			}
			runs = append(runs, part)
		}
	}
	page.Texts = runs
	split := splitSidebarLayout(page)
	if len(runs) > 5 && !split {
		return nil
	}
	// Six verified earlier exports have a different complete tagline, with
	// exactly two runs and a measured 15 by 21.6 point separation.
	const oldTagline = "一看再看、百看不厭"
	short := len(runs) == 2 && ((runs[0].Text == oldTagline && runs[1].Text == "家教會週報") ||
		(runs[1].Text == oldTagline && runs[0].Text == "家教會週報"))
	boxes := map[GeometryText]Box{}
	var left, top float64
	for i, column := range backSidebarColumns {
		if short && column.element == "summarySidebarTagline" {
			column.text = oldTagline
		}
		parts := backSidebarColumnParts(page, column.text)
		if len(parts) == 0 || lineText(geometryLine{parts: parts}) != column.text {
			return nil
		}
		x, y := parts[0].Box.X*page.Width, parts[0].Box.Y*page.Height
		if i == 0 {
			left, top = x, y
		} else if short {
			if math.Abs(x-left-15) > .01 || math.Abs(y-top-21.6) > .01 {
				return nil
			}
		} else if x-left < 13 || x-left > 16 || y-top < 24 || y-top > 28 {
			return nil
		}
		limit := 175.0
		// A lower, unbroken pair of fixed columns uses the same 13.5 pt
		// separation and aligned centres. Only the final cell extends below
		// 175; verify both source columns before extending this local bound.
		if i == 0 && len(runs) == 2 && len(parts) == 1 {
			title := backSidebarColumnParts(page, "家教會週報")
			if len(title) == 1 && title[0].Text == "家教會週報" && parts[0].Text == "一看再看、百看不厭的" &&
				math.Abs(title[0].Box.X*page.Width-x-13.5) <= .01 && math.Abs(title[0].Box.Y*page.Height-y-27) <= .01 {
				limit = 179
			}
		}
		offset := 0
		for _, part := range parts {
			b := part.Box
			w := b.Width * page.Width
			if x < 30 || x > 70 || math.Abs(b.X*page.Width-x) > .02 || math.Abs(b.Y*page.Height-y-float64(offset)*10.8) > 4.2 ||
				part.FontSize != 11 || math.Abs(b.Height*page.Height-10.97) > .02 || (w != 0 && math.Abs(w+.18) > .015 && !split) {
				return nil
			}
			// These two vertical columns use the same 10.98 pt em cell. XML
			// reports the cell centre in X and a top 18.44 pt above the glyph.
			// A zero horizontal residual corresponds to an untracked cell.
			count := utf8.RuneCountInString(part.Text)
			cell := 10.98
			box := Box{X: b.X - cell/2/page.Width, Y: b.Y + 18.44/page.Height, Width: cell / page.Width, Height: (cell + float64(count-1)*(cell+w)) / page.Height}
			if !geometryBox(box) || box.Y*page.Height < 5 || (box.Y+box.Height)*page.Height > limit {
				return nil
			}
			boxes[part] = box
			offset += count
		}
	}
	if len(boxes) != len(runs) {
		return nil
	}
	return boxes
}

// Some legacy rows end in literal spaces wider than the remaining paper.
// Permit one candidate per page only during recognition, never in the
// standalone XML parser. Visible and hidden XML are compared unchanged.
func legacyPaddedRow(page GeometryPage, t GeometryText) bool {
	b := t.Box
	spill := (b.X + b.Width - 1) * page.Width
	return historicalA4(page) &&
		spill > 0 && spill <= 6 && b.X >= 0 && b.X < 1 && finitePositive(b.Width) &&
		validBox(Box{Y: b.Y, Height: b.Height, Width: 1}) && t.FontSize >= 12 && t.FontSize <= 14 &&
		utf8.RuneCountInString(t.Text) <= 128 && strings.HasSuffix(t.Text, "    ") &&
		strings.TrimSpace(t.Text) != ""
}

// Keep the entire original text including padding and emphasis; only
// adjust the right edge after every non-space glyph has matched in order.
func resolveLegacyPaddedRows(page *GeometryPage) error {
	seen := false
	for i, t := range page.Texts {
		if validBox(t.Box) || !legacyPaddedRow(*page, t) {
			continue
		}
		if seen {
			return ErrInvalidGeometry
		}
		seen = true
		boxes := recognitionCharacterBoxes(t, page.Glyphs)
		if len(boxes) == 0 {
			return ErrInvalidGeometry
		}
		right := 0.0
		for _, b := range boxes {
			if b.Width > 0 {
				if b.X < t.Box.X-.0001 || b.X < right-.001 || !validBox(b) {
					return ErrInvalidGeometry
				}
				right = b.X + b.Width
			}
		}
		b := t.Box
		b.Width = right - b.X
		if !validBox(b) {
			return ErrInvalidGeometry
		}
		page.Texts[i].Box = b
	}
	return nil
}

// Historical service rosters can start outside the current table band.
// Require a unique, complete heading at an observed export position and
// two distinct column labels below it. No names are used as evidence.
func historicalRosterTop(page GeometryPage) (float64, bool) {
	if !historicalA4(page) && !(math.Abs(page.Width-templateV1Width) <= .02 && math.Abs(page.Height-templateV1Height) <= .02) {
		return 0, false
	}
	top := 0.0
	for _, part := range page.Texts {
		label := strings.Join(strings.Fields(part.Text), "")
		if !strings.Contains(label, "服事表") {
			continue
		}
		if top != 0 || label != "主日敬拜服事表" || !validBox(part.Box) {
			return 0, false
		}
		b := part.Box
		x := b.X * page.Width
		if x < 151.65 || x > 154.9 || math.Abs(b.Width*page.Width-87.385) > .05 || math.Abs(b.Height*page.Height-12.475) > .02 {
			return 0, false
		}
		top = b.Y * page.Height
	}
	match := false
	for _, observed := range []float64{427.33, 428.29, 477.32, 501.46, 505.24, 505.35, 505.40, 506.08, 509.08, 518.50, 544.06} {
		if math.Abs(top-observed) <= .02 {
			match = true
			break
		}
	}
	if !match {
		return 0, false
	}
	date, service := false, false
	for _, part := range page.Texts {
		y := part.Box.Y * page.Height
		if y <= top+2 || y > top+65 || !validBox(part.Box) {
			continue
		}
		switch strings.Join(strings.Fields(part.Text), "") {
		case "日期":
			date = true
		case "服事":
			service = true
		}
	}
	return top, date && service
}

func splitTitleRun(p GeometryPage, t GeometryText) bool {
	return (t.Text == "家教會週" || t.Text == "報") && math.Abs(t.Box.Width*p.Width-.240462) < .00001
}

// Two archives have rotated titles whose positive residual is the
// positive tracking, not a horizontal run width. Require all six pieces.
func splitSidebarLayout(p GeometryPage) bool {
	if len(p.Texts) != 6 {
		return false
	}
	parts := append([]GeometryText(nil), p.Texts...)
	sort.Slice(parts, func(i, j int) bool {
		if parts[i].Box.X != parts[j].Box.X {
			return parts[i].Box.X < parts[j].Box.X
		}
		return parts[i].Box.Y < parts[j].Box.Y
	})
	for i, t := range parts {
		dx := (t.Box.X - parts[0].Box.X) * p.Width
		dy := (t.Box.Y - parts[0].Box.Y) * p.Height
		if t.Text != [6]string{"一看再看", "、", "百", "看不厭的", "家教會週", "報"}[i] ||
			t.FontFamily != parts[0].FontFamily ||
			math.Abs(dx-[6]float64{0, 0, 0, 0, 15.06, 15.06}[i]) > .01 ||
			math.Abs(dy-[6]float64{0, 41.40, 49.86, 60.90, 24.42, 69.24}[i]) > .01 ||
			(i < 4 && t.Box.Width != 0) || (i >= 4 && !splitTitleRun(p, t)) {
			return false
		}
	}
	return true
}

// A distinct A4 producer emits a separate zero-width run for every
// vertical character; match all 15 measured cells, without changing text.
func singleGlyphSidebar(p GeometryPage) map[GeometryText]Box {
	if p.Number != 12 || p.Width != 595.32 || p.Height != 841.92 {
		return nil
	}
	boxes := map[GeometryText]Box{}
	var seen [15]bool
	for _, t := range p.Texts {
		if t.Box.Width > 0 {
			continue
		}
		if t.Box.Width != 0 || t.FontSize != 11 || t.FontFamily != "JRDWLQ+DFGirl-W5-HK-BF" || math.Abs(t.Box.Height*p.Height-11.04) > .001 {
			return nil
		}
		b := t.Box
		x, y, expected := 40.26, 20.43696, "一看再看、百看不厭的"
		if math.Abs(b.X*p.Width-55.26) < .001 {
			x, y, expected = 55.26, 47.43696, "家教會週報"
		}
		i := math.Round((b.Y*p.Height - y) / 10.8)
		chars := []rune(expected)
		if math.Abs(b.X*p.Width-x) > .001 || i < 0 || i >= float64(len(chars)) || math.Abs(b.Y*p.Height-y-i*10.8) > .001 || t.Text != string(chars[int(i)]) {
			return nil
		}
		slot := int(i)
		if x > 50 {
			slot += 10
		}
		if seen[slot] {
			return nil
		}
		seen[slot] = true
		box := Box{X: b.X - 5.52/p.Width, Y: b.Y + 17.686/p.Height, Width: 11.04 / p.Width, Height: b.Height}
		if !geometryBox(box) {
			return nil
		}
		boxes[t] = box
	}
	if len(boxes) != 15 {
		return nil
	}
	return boxes
}

// Keep the 200-image budget. Two exports draw the same 16x16 ornament
// repeatedly. Reserve at most 32 extra placements for byte-identical tiles.
// Every placement is retained at its own coordinates after verification.
const maxRepeatTiles = 32

type pdfImageBudget struct {
	total, repeats int
	seen           map[string]bool
}

func (b *pdfImageBudget) accept(image GeometryImage) bool {
	b.total++
	if image.legacyTile && image.Width == 16 && image.Height == 16 && hashPattern.MatchString(image.SHA256) {
		if b.seen == nil {
			b.seen = make(map[string]bool)
		}
		if b.seen[image.SHA256] && b.repeats < maxRepeatTiles {
			b.repeats++
		}
		b.seen[image.SHA256] = true
	}
	return b.total-b.repeats <= 200
}
