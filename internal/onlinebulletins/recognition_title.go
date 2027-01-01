package onlinebulletins

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const splitTitleGeometryTolerance = .002

func splitTitleIntervalsMeet(aStart, aEnd, bStart, bEnd float64) bool {
	return aStart <= bEnd+splitTitleGeometryTolerance && bStart <= aEnd+splitTitleGeometryTolerance
}

func splitTitleFrameNear(frame, text Box) bool {
	return validBox(frame) && validBox(text) &&
		splitTitleIntervalsMeet(frame.X, frame.X+frame.Width, text.X, text.X+text.Width) &&
		splitTitleIntervalsMeet(frame.Y, frame.Y+frame.Height, text.Y, text.Y+text.Height)
}

// Review can use nearby geometry. Automatic restoration additionally requires
// positive intersection and coverage of the actual text on all four edges.
func splitTitleFrameCovers(frame, text Box) bool {
	return validBox(frame) && validBox(text) && recognitionBoxesOverlap(frame, text) &&
		frame.X <= text.X+splitTitleGeometryTolerance && frame.Y <= text.Y+splitTitleGeometryTolerance &&
		frame.X+frame.Width >= text.X+text.Width-splitTitleGeometryTolerance &&
		frame.Y+frame.Height >= text.Y+text.Height-splitTitleGeometryTolerance
}

// The first non-space native scalar after the title provides review evidence,
// even if both reads omitted its separator or speaker role. Never infer the
// speaker or use this raw source evidence as automatic restoration authority.
func splitTitleSourceAttribution(input RecognitionPage, title RecognitionBlock) bool {
	refs, ok := recognitionReferences(input, title)
	if !ok || len(refs) == 0 {
		return false
	}
	parts, ok := recognitionBlockParts(input, title)
	if !ok || len(parts) == 0 {
		return false
	}
	last := refs[len(refs)-1]
	index := slices.IndexFunc(input.Native, func(part RecognitionText) bool { return part.ID == last.ID })
	if index < 0 {
		return false
	}
	baseline := input.Native[index].Box
	for j := index; j < len(input.Native); j++ {
		part := input.Native[j]
		if !validBox(part.Box) || part.Box.X+splitTitleGeometryTolerance < baseline.X ||
			math.Abs(part.Box.Y-baseline.Y) > math.Max(part.Box.Height, baseline.Height) {
			return false
		}
		start := 0
		if j == index {
			start = last.End
		}
		for _, point := range []rune(part.Text)[start:] {
			if !unicode.IsSpace(point) {
				// Consecutive source IDs can belong to independent columns.
				return strings.ContainsRune("~～〜", point) && (j == index || attributionTailMayMeet(parts[len(parts)-1], input.Native[index], part))
			}
		}
	}
	return false
}

// The first raw glyph beside a source frame can establish the need for attribution review,
// but never provides authority to invent a speaker or restore a visual title.
func visualTitleFrameGlyphs(input RecognitionPage, result RecognitionResult, titleIndex int) ([]RecognitionSourceRange, bool) {
	title := result.Blocks[titleIndex]
	if title.Mode != "visual" {
		return nil, false
	}
	var anchors, plausible []Box
	for _, frame := range input.Frames {
		box := frame.Box
		if splitTitleFrameNear(box, title.Box) {
			anchors = append(anchors, box)
		} else if splitTitleIntervalsMeet(box.X, box.X+box.Width, title.Box.X, title.Box.X+title.Box.Width) {
			// A misplaced visual box cannot rule out a neighboring source row in the same column.
			margin := math.Max(box.Height, title.Box.Height) + splitTitleGeometryTolerance
			if box.Y <= title.Box.Y+title.Box.Height+margin && title.Box.Y <= box.Y+box.Height+margin {
				plausible = append(plausible, box)
			}
		}
	}
	if len(anchors) == 0 {
		for _, box := range plausible {
			// A nearby frame already anchored to another complete attribution belongs to that article.
			if slices.ContainsFunc(frameEdgeSeparators(input, box), func(ref RecognitionSourceRange) bool {
				return !independentFrameAttribution(input, result, titleIndex, box, ref)
			}) {
				anchors = append(anchors, box)
			}
		}
	}
	if len(anchors) == 0 {
		// Without a local source frame, an unexplained framed attribution remains ambiguous.
		if len(title.SourceIDs)+len(title.SourceRanges) == 0 {
			for _, frame := range input.Frames {
				for _, ref := range frameEdgeSeparators(input, frame.Box) {
					if !independentFrameAttribution(input, result, titleIndex, frame.Box, ref) {
						return nil, true
					}
				}
			}
		}
		anchors = []Box{title.Box}
	}
	var starts []RecognitionSourceRange
	for _, frame := range anchors {
		starts = append(starts, frameEdgeGlyphs(input, frame)...)
	}
	return starts, false
}

func frameEdgeSeparators(input RecognitionPage, frame Box) []RecognitionSourceRange {
	return separatorGlyphs(input, frameEdgeGlyphs(input, frame))
}

func separatorGlyphs(input RecognitionPage, glyphs []RecognitionSourceRange) []RecognitionSourceRange {
	var separators []RecognitionSourceRange
	for _, ref := range glyphs {
		for _, part := range input.Native {
			if part.ID == ref.ID && strings.ContainsRune("~～〜", []rune(part.Text)[ref.Start]) {
				separators = append(separators, ref)
				break
			}
		}
	}
	return separators
}

func frameEdgeGlyphs(input RecognitionPage, frame Box) []RecognitionSourceRange {
	if !validBox(frame) {
		return nil
	}
	edge := frame.X + frame.Width
	nearest := math.Inf(1)
	var first []RecognitionSourceRange
	for _, part := range input.Native {
		points := []rune(part.Text)
		for offset, point := range points {
			if unicode.IsSpace(point) {
				continue
			}
			box := part.Box
			measured := len(part.Characters) == len(points)
			if measured {
				box = part.Characters[offset]
			}
			center := box.Y + box.Height/2
			gap := box.X - edge
			// Use the measured frame row and local glyph height; do not estimate unmeasured scalar positions.
			if validBox(box) && center >= frame.Y-attributionGeometryRoundoff && center <= frame.Y+frame.Height+attributionGeometryRoundoff &&
				gap >= -splitTitleGeometryTolerance-attributionGeometryRoundoff && gap <= box.Height+splitTitleGeometryTolerance+attributionGeometryRoundoff {
				if box.X < nearest-attributionGeometryRoundoff {
					nearest = box.X
					first = nil
				}
				if math.Abs(box.X-nearest) <= attributionGeometryRoundoff {
					first = append(first, RecognitionSourceRange{ID: part.ID, Start: offset, End: offset + 1})
				}
			}
			if !measured {
				break
			}
		}
	}
	return first
}

func recognitionBlockText(block Block) string {
	var text strings.Builder
	for _, sentence := range block.Sentences {
		text.WriteString(sentenceIdentityText(sentence))
	}
	return text.String()
}

// A one-character frame may be narrower than the PDF heading detector.
// Restore only an unused glyph whose complete title recurs in the article.
// Native heading geometry and verified source ownership must both support the prefix.
func restoreSplitTitles(doc *Document, source GeometryDocument, inputs []RecognitionPage, results []RecognitionResult) []ReviewIssue {
	pages := doc.LayoutManifest.Pages
	if !hashPattern.MatchString(source.SourceSHA256) || doc.SourceAssetChecksum != source.SourceSHA256 || len(pages) != len(source.Pages) || len(inputs) != len(pages) || len(results) != len(pages) {
		return nil
	}
	var issues []ReviewIssue
	for _, c := range doc.Components {
		body := c.BodySection
		if body == nil || len(body.Title.Sentences) == 0 {
			continue
		}
		title := &body.Title.Sentences[0]
		loc := title.Source
		if loc == nil || loc.Page < 2 || loc.Page >= len(pages) {
			continue
		}
		i := loc.Page - 1
		text := recognitionBlockText(body.Title)
		singleSentence := len(body.Title.Sentences) == 1
		// Every article, including those later on the same page, needs a
		// complete attribution. Review is independent of split-title geometry.
		nativeHeading, sourceAttribution, completeAttribution, visualHeading := false, false, false, false
		coverageVerified := true
		for j, block := range results[i].Blocks {
			if block.Role != "body_title" ||
				templateID("body-", fmt.Sprintf("%d:%s", loc.Page, block.Group)) != c.ID {
				continue
			}
			visualHeading = block.Mode == "visual"
			coverageVerified = nativeSpeakerPartitions(inputs[i], results[i], block.Group)
			sourceAttribution, completeAttribution = nativeAttributionStatus(inputs[i], results[i], j)
			if !visualHeading {
				coverageVerified = coverageVerified && nativeTitleCoverage(inputs[i], results[i], block, pages[i].FixedSlots)
				nativeHeading = completeAttribution && len(attributionBlocks(results[i].Blocks[j:])) == 3 && strings.TrimSpace(block.Text) == strings.TrimSpace(text) && recognitionBoxesOverlap(block.Box, loc.Box)
			}
			break
		}
		if !coverageVerified || sourceAttribution && !completeAttribution {
			issues = append(issues, ReviewIssue{Code: "ambiguous_body_heading", ComponentID: c.ID, BlockID: body.Title.ID, SentenceID: title.ID, SourcePage: loc.Page, Blocking: true})
			continue
		}
		if doc.LayoutManifest.RendererVersion != "v13" || !loc.StartsPDFPage || loc.Page < 3 || loc.Page > len(pages)-2 {
			continue
		}
		expected := Fragment{SentenceID: title.ID, End: utf8.RuneCountInString(text)}
		var slot Slot
		if len(pages[i].Slots) > 0 {
			slot = pages[i].Slots[0]
		}
		exactSlot := singleSentence && len(title.Spans) == 1 && slot.SourceLine && slot.BlockID == body.Title.ID && len(slot.Fragments) == 1 && slot.Fragments[0] == expected
		previous := recognitionSourceLines(source.Pages[i-1], false)
		page := source.Pages[i]
		nextFramed := slices.ContainsFunc(page.Frames, func(f GeometryFrame) bool {
			return f.Element == "bodyHeadingFrame" && splitTitleFrameNear(f.Box, loc.Box)
		})
		strictNextFrame := slices.ContainsFunc(page.Frames, func(f GeometryFrame) bool {
			return f.Element == "bodyHeadingFrame" && splitTitleFrameCovers(f.Box, loc.Box) && math.Abs(f.Box.X+f.Box.Width-loc.Box.X-loc.Box.Width) <= splitTitleGeometryTolerance
		})
		priorInput := inputs[i-1]
		var last GeometryText
		var full string
		restorable, candidates := false, 0
		// The prior page's retained source order, rather than a fixed Y cutoff,
		// bounds the omitted suffix. A frame or verbatim repeat also warrants
		// review when a source run lies alongside earlier retained material.
		lastRetained := -1
		retained := map[string]bool{}
		for _, block := range results[i-1].Blocks {
			switch block.Role {
			case "fixed_label", "body_editor", "body_transcriber", "body_date", "illustration":
				continue
			}
			refs, ok := recognitionReferences(priorInput, block)
			if ok {
				for _, ref := range refs {
					retained[ref.ID] = true
				}
			}
		}
		// Input catalog order is the physical source order. Match successive
		// identities even if two runs carry identical text and boxes.
		nativeIndices := make([][]int, len(previous))
		cursor := 0
		for lineIndex, line := range previous {
			for _, part := range line.parts {
				index := slices.IndexFunc(priorInput.Native[cursor:], func(n RecognitionText) bool { return n.Text == part.Text && n.Box == part.Box })
				if index >= 0 {
					index += cursor
					cursor = index + 1
					if retained[priorInput.Native[index].ID] {
						lastRetained = lineIndex
					}
				}
				nativeIndices[lineIndex] = append(nativeIndices[lineIndex], index)
			}
		}
		for lineIndex, line := range previous {
			for partIndex, raw := range line.parts {
				nativeIndex := nativeIndices[lineIndex][partIndex]
				for _, rangePart := range omittedTitleRanges(priorInput, results[i-1], raw, nativeIndex) {
					part := rangePart.part
					prefix := strings.TrimSpace(part.Text)
					numericText := norm.NFKC.String(prefix)
					number, numberErr := strconv.Atoi(numericText)
					numeric := numberErr == nil && strings.IndexFunc(numericText, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
					fixedOverlap := slices.ContainsFunc(pages[i-1].FixedSlots, func(s FixedSlot) bool { return recognitionBoxesOverlap(s.Box, part.Box) })
					fixedContentOverlap := slices.ContainsFunc(pages[i-1].FixedSlots, func(s FixedSlot) bool {
						return s.Element != "pageNumber" && recognitionBoxesOverlap(s.Box, part.Box)
					})
					fixedExact := slices.ContainsFunc(pages[i-1].FixedSlots, func(s FixedSlot) bool {
						// A proposed page label still needs the source checks below.
						return s.Box == part.Box && s.Element != "pageNumber"
					})
					if !validBox(part.Box) || prefix == "" || fixedExact {
						continue
					}
					combined := prefix + text
					visibleTitle := strings.TrimRightFunc(combined, unicode.IsSpace)
					corroborated := slices.ContainsFunc(body.Blocks, func(b Block) bool {
						if !singleSentence {
							return strings.Contains(recognitionBlockText(b), visibleTitle)
						}
						return slices.ContainsFunc(b.Sentences, func(s Sentence) bool { return strings.Contains(sentenceIdentityText(s), visibleTitle) })
					}) && slices.ContainsFunc(page.Texts, func(t GeometryText) bool { return strings.Contains(t.Text, visibleTitle) })
					framed := slices.ContainsFunc(source.Pages[i-1].Frames, func(f GeometryFrame) bool {
						return f.Element == "bodyHeadingFrame" && splitTitleFrameNear(f.Box, part.Box)
					})
					strictFrame := slices.ContainsFunc(source.Pages[i-1].Frames, func(f GeometryFrame) bool {
						return f.Element == "bodyHeadingFrame" && splitTitleFrameCovers(f.Box, part.Box) && math.Abs(f.Box.X-part.Box.X) <= splitTitleGeometryTolerance && math.Abs(f.Box.X+f.Box.Width-part.Box.X-part.Box.Width) <= splitTitleGeometryTolerance
					})
					nativeTitle := slices.ContainsFunc(page.Texts, func(t GeometryText) bool {
						rest, matched := strings.CutPrefix(t.Text, text)
						separator, _ := utf8.DecodeRuneInString(strings.TrimSpace(rest))
						return matched && strings.ContainsRune("~～〜", separator) && t.FontFamily == part.FontFamily &&
							t.FontSize == part.FontSize && recognitionBoxesOverlap(t.Box, loc.Box)
					})
					// A visual title has no measured full-text column or frame coverage.
					// Its proposed box cannot rule out an omitted suffix or establish a numeric footer.
					sameColumn := visualHeading || splitTitleIntervalsMeet(part.Box.X, part.Box.X+part.Box.Width, loc.Box.X, loc.Box.X+loc.Box.Width)
					// The scalar value alone cannot identify a page number.
					// Require its own whole fixed native run, physical sequence
					// and measured page-number band, outside the title column.
					if numeric && rangePart.wholeFixed && len(line.parts) == 1 && !framed && !sameColumn {
						priorPage := source.Pages[i-1]
						footer := part
						footer.Box.Y = 1 - part.Box.Y - part.Box.Height
						headerNumber := number == priorPage.Number-1 && bodyPageNumberPlacement(line, priorPage)
						footerNumber := (number == priorPage.Number || number == priorPage.Number-1) && lineIndex == len(previous)-1 &&
							bodyPageNumberPlacement(geometryLine{parts: []GeometryText{footer}}, priorPage)
						if headerNumber || footerNumber {
							continue
						}
					}
					// Any nonempty omitted source interval may precede a heading.
					// Its Unicode category cannot establish fixed content ownership.
					if !framed && !corroborated && (fixedContentOverlap || nativeIndex < 0 || lineIndex < lastRetained || !sameColumn || !visualHeading && !nextFramed && !nativeHeading && !sourceAttribution && !nativeTitle) {
						continue
					}
					candidates++
					last, full = part, combined
					// A rendered paragraph slot can span the whole column.
					// It cannot establish source ownership, but its overlap
					// still precludes the previous narrow automatic correction.
					occupied := slices.ContainsFunc(pages[i-1].Slots, func(s Slot) bool { return recognitionBoxesOverlap(s.Box, part.Box) })
					r, n := utf8.DecodeRuneInString(prefix)
					restorable = !visualHeading && lineIndex == len(previous)-1 && len(line.parts) == 1 && nativeIndex >= 0 && nativeIndex == len(priorInput.Native)-1 &&
						n == len(prefix) && unicode.Is(unicode.Han, r) && part.Box.Y >= .8 && loc.Box.Y <= .15 &&
						!occupied && !fixedOverlap && exactSlot && math.Abs(part.Box.X-loc.Box.X) <= splitTitleGeometryTolerance && corroborated && rangePart.wholeFixed &&
						strictFrame && strictNextFrame && nativeHeading && nativeTitle && boundedText(full, true)
				}
			}
		}
		if candidates == 0 {
			continue
		}
		if candidates != 1 || !restorable {
			issues = append(issues, ReviewIssue{Code: "ambiguous_body_heading", ComponentID: c.ID, BlockID: body.Title.ID, SentenceID: title.ID, SourcePage: i, Blocking: true})
			continue
		}
		// Keep the prefix on its physical source page. The same sentence continues
		// in its existing title slot, so it does not widen the measured frame.
		prefixSlot := Slot{sourcePage: i, ID: templateID("slot-", slot.ID+":split-title-prefix"), ComponentID: c.ID, BlockID: body.Title.ID, Box: last.Box, SourceLine: true, Fragments: []Fragment{{SentenceID: title.ID, End: 1}}}
		pages[i-1].Slots = append(pages[i-1].Slots, prefixSlot)
		title.Spans[0].Text = full
		loc.Page, loc.Box = i, last.Box
		pages[i].Slots[0].ContinuationOf = prefixSlot.ID
		slot.Fragments[0].Start++
		slot.Fragments[0].End++
		markRecognitionPageStarts(doc)
	}
	return issues
}

type omittedTitleRange struct {
	part       GeometryText
	wholeFixed bool
}

// Resolve omitted ownership by native ID and scalar range. A verified native
// credit is excluded; partially owned runs keep their own measured geometry.
func omittedTitleRanges(input RecognitionPage, result RecognitionResult, raw GeometryText, nativeIndex int) []omittedTitleRange {
	if nativeIndex < 0 {
		return []omittedTitleRange{{part: raw}}
	}
	native := input.Native[nativeIndex]
	var ranges []omittedTitleRange
	owned := false
	for _, block := range result.Blocks {
		refs, ok := recognitionReferences(input, block)
		if !ok {
			continue
		}
		for _, ref := range refs {
			if ref.ID != native.ID {
				continue
			}
			owned = true
			credit := block.Role == "body_editor" || block.Role == "body_transcriber" || block.Role == "body_date"
			if credit && block.Mode == "native" || !credit && block.Role != "fixed_label" {
				continue
			}
			part := raw
			whole := ref.Start == 0 && ref.End == utf8.RuneCountInString(native.Text)
			if !whole {
				pieces, ok := recognitionBlockParts(input, RecognitionBlock{SourceRanges: []RecognitionSourceRange{ref}})
				if ok && len(pieces) == 1 {
					part.Text, part.Box = pieces[0].Text, pieces[0].Box
				}
			}
			ranges = append(ranges, omittedTitleRange{part: part, wholeFixed: whole && len(refs) == 1 && block.Role == "fixed_label" && block.Mode == "native"})
		}
	}
	if !owned {
		return []omittedTitleRange{{part: raw}}
	}
	return ranges
}
