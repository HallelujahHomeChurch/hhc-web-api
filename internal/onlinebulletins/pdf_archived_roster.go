package onlinebulletins

import (
	"math"
	"strings"
)

// archivedRosterTop recognizes only late, single-page A4 rosters. Older
// split backs can have the same heading near the top of the last page; they
// need a separate exclusion proof for the preceding page and must stay blocked.
func archivedRosterTop(pages []GeometryPage) (float64, bool) {
	if len(pages) < 4 {
		return 0, false
	}
	page := pages[len(pages)-1]
	if !historicalA4(page) {
		return 0, false
	}
	var heading, date, service Box
	for _, part := range page.Texts {
		label := strings.Join(strings.Fields(part.Text), "")
		var dst *Box
		switch label {
		case "主日敬拜服事表":
			dst = &heading
		case "日期":
			dst = &date
		case "服事":
			dst = &service
		default:
			if strings.Contains(label, "服事表") {
				return 0, false
			}
			continue
		}
		if dst.Width != 0 || !validBox(part.Box) {
			return 0, false
		}
		*dst = Box{X: part.Box.X * page.Width, Y: part.Box.Y * page.Height, Width: part.Box.Width * page.Width, Height: part.Box.Height * page.Height}
	}
	if heading.Y < 500 || heading.Y > 619 || service.Y <= heading.Y+heading.Height || date.Y <= service.Y+service.Height {
		return 0, false
	}
	for _, p := range pages[:len(pages)-1] {
		for _, part := range p.Texts {
			if strings.Contains(strings.Join(strings.Fields(part.Text), ""), "服事表") {
				return 0, false
			}
		}
	}
	// The same two-column cell is printed below the heading. Its dimensions,
	// coordinates and baseline spacing must match one complete export style.
	near := func(x, want float64) bool { return math.Abs(x-want) <= .015 }
	if !near(date.Y-service.Y, 12) {
		return 0, false
	}
	matches := func(dx, sx, sw, lo, hi float64) bool {
		offset := service.Y - heading.Y
		return near(date.X, dx) && near(service.X, sx) && near(service.Width, sw) && offset >= lo-.015 && offset <= hi+.015
	}
	if integerA4(page) {
		if !near(heading.X, 154.80) || !near(heading.Width, 87.367) || !near(heading.Height, 11.831) ||
			!near(date.Width, 16.103) || !near(date.Height, 10.481) || !near(service.Height, 10.481) {
			return 0, false
		}
		return heading.Y, matches(23.4, 23.4, 54.006, 15.04, 26.08) ||
			matches(26.64, 50.64, 18.006, 14.435, 14.435) ||
			matches(25.92, 25.92, 58.085, 13.72, 15.28)
	}
	if !near(heading.X, 154.86) || !near(heading.Width, 87.412) || !near(heading.Height, 12.468) ||
		!near(date.Width, 15.96) || !near(date.Height, 7.972) || !near(service.Height, 7.972) {
		return 0, false
	}
	return heading.Y, matches(26.64, 50.64, 18.095, 15.84, 15.90) ||
		matches(25.92, 25.92, 58.074, 15.36, 16.74) ||
		(near(heading.Y, 505.476) && matches(21.48, 21.48, 54.112, 20.16, 20.16)) ||
		(near(heading.Y, 521.676) && matches(23.34, 23.34, 54.112, 17.34, 17.34))
}
