package onlinebulletins

import "math"

// A hymn page can begin with a full-width continuation. Treating its right
// fragments as the second song column makes the native input disagree with
// the printed line. Use the same order for provider input and assembly.
func recognitionSourceLines(page GeometryPage, hymnPage bool) []geometryLine {
	if hymnPage {
		if lines, ok := fullWidthHymnContinuation(page); ok {
			return lines
		}
	}
	return baselineSourceLines(page, append([]GeometryText(nil), page.Texts...), hymnPage)
}

func fullWidthHymnContinuation(page GeometryPage) ([]geometryLine, bool) {
	body, songs, err := splitHymnPage(page)
	if err != nil || body == nil {
		return nil, false
	}
	// splitHymnPage carries header runs in both slices. Leave these in their
	// original position among the two-column runs, exactly once.
	tail := body.Texts[:0]
	for _, t := range body.Texts {
		if t.Box.Y >= .07 {
			tail = append(tail, t)
		}
	}
	if len(tail)+len(songs.Texts) != len(page.Texts) {
		return nil, false
	}
	rows := baselineSourceLines(page, tail, false)
	if len(rows) < 2 {
		return nil, false
	}
	split := false
	for i, row := range rows {
		bounds := textBounds(row.parts)
		if bounds.X > .16 || (i < len(rows)-1 && bounds.X+bounds.Width < .84) {
			return nil, false
		}
		for j, part := range row.parts {
			if j == 0 {
				continue
			}
			prev := row.parts[j-1].Box
			// Require continuous type, never join adjacent but separate columns.
			if math.Abs(part.Box.X-prev.X-prev.Width)*page.Width > 1 ||
				math.Abs(part.Box.Y-prev.Y)*page.Height > 1 {
				return nil, false
			}
			if prev.X < .5 && part.Box.X >= .5 {
				split = true
			}
		}
	}
	if !split {
		return nil, false
	}
	return append(rows, baselineSourceLines(page, songs.Texts, true)...), true
}
