package onlinebulletins

import (
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A one-character frame may be narrower than the PDF heading detector.
// Restore only an unused glyph whose complete title recurs in the article.
// Both fresh and reused candidates still require independent update and layout checks.
func restoreSplitTitles(doc *Document, source GeometryDocument) {
	pages := doc.LayoutManifest.Pages
	if doc.SourceAssetChecksum != source.SourceSHA256 || doc.LayoutManifest.RendererVersion != "v13" || len(pages) != len(source.Pages) {
		return
	}
	for _, c := range doc.Components {
		body := c.BodySection
		if body == nil || len(body.Title.Sentences) != 1 {
			continue
		}
		title := &body.Title.Sentences[0]
		loc := title.Source
		if loc == nil || !loc.StartsPDFPage || loc.Page < 3 || loc.Page > len(pages)-2 || loc.Box.Y > .15 || len(title.Spans) != 1 {
			continue
		}
		i := loc.Page - 1
		if len(pages[i].Slots) == 0 {
			continue
		}
		slot := pages[i].Slots[0]
		text := title.Spans[0].Text
		expected := Fragment{SentenceID: title.ID, End: utf8.RuneCountInString(text)}
		if !slot.SourceLine || slot.BlockID != body.Title.ID || len(slot.Fragments) != 1 || slot.Fragments[0] != expected {
			continue
		}
		previous := source.Pages[i-1].Texts
		if len(previous) == 0 {
			continue
		}
		last := previous[len(previous)-1]
		prefix := strings.TrimSpace(last.Text)
		r, n := utf8.DecodeRuneInString(prefix)
		if n != len(prefix) || !unicode.Is(unicode.Han, r) || last.Box.Y < .8 || math.Abs(last.Box.X-loc.Box.X) > .002 ||
			slices.ContainsFunc(pages[i-1].Slots, func(s Slot) bool { return recognitionBoxesOverlap(s.Box, last.Box) }) {
			continue
		}
		page := source.Pages[i]
		if !slices.ContainsFunc(page.Frames, func(f GeometryFrame) bool {
			return f.Element == "bodyHeadingFrame" && recognitionBoxesOverlap(f.Box, loc.Box) && math.Abs(f.Box.X+f.Box.Width-loc.Box.X-loc.Box.Width) <= .002
		}) {
			continue
		}
		if !slices.ContainsFunc(page.Texts, func(t GeometryText) bool {
			rest, matched := strings.CutPrefix(t.Text, text)
			return matched && strings.HasPrefix(strings.TrimSpace(rest), "～") && t.FontFamily == last.FontFamily &&
				t.FontSize == last.FontSize && recognitionBoxesOverlap(t.Box, loc.Box)
		}) {
			continue
		}
		full := prefix + text
		if !slices.ContainsFunc(body.Blocks, func(b Block) bool {
			return slices.ContainsFunc(b.Sentences, func(s Sentence) bool { return strings.Contains(sentenceIdentityText(s), full) })
		}) || !slices.ContainsFunc(page.Texts, func(t GeometryText) bool { return strings.Contains(t.Text, full) }) {
			continue
		}
		title.Spans[0].Text = full
		slot.Fragments[0].End++
	}
}
