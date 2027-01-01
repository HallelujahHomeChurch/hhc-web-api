package onlinebulletins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Continuation is derived only from the preceding verified page, never a provider claim.
type RecognitionContinuation struct {
	Group          string   `json:"group"`
	Anchor         string   `json:"anchor"`
	Kind           string   `json:"kind"`
	Title          string   `json:"title"`
	Speakers       []string `json:"speakers"`
	PreviousSHA256 string   `json:"previousSha256"`
}

func recognitionSemanticText(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, value)
}

// A title may contain a literal tilde only when the source independently
// supplies its attribution. Require adjacent native ranges across both
// boundaries. The regular checks still validate each role and its ownership.
func nativeTitleWithAttribution(input RecognitionPage, blocks []RecognitionBlock, title string) bool {
	if len(blocks) < 3 || blocks[0].Mode != "native" || blocks[1].Role != "body_separator" || blocks[2].Role != "body_speaker" || blocks[0].Group == "" {
		return false
	}
	points := []rune(title)
	idx := slices.IndexFunc(points, func(r rune) bool { return strings.ContainsRune("~～〜", r) })
	if idx <= 0 || idx == len(points)-1 || strings.ContainsAny(string(points[idx+1:]), "~～〜") {
		return false
	}
	return adjacentNativeAttribution(input, attributionBlocks(blocks))
}

// Return the original source between two monotonically adjacent native ranges.
// A skipped native run cannot be silently treated as spacing.
func nativeAttributionGap(input RecognitionPage, previous, next RecognitionSourceRange) (string, bool) {
	index := slices.IndexFunc(input.Native, func(p RecognitionText) bool { return p.ID == previous.ID })
	if index < 0 {
		return "", false
	}
	points := []rune(input.Native[index].Text)
	if previous.ID == next.ID {
		if previous.End > next.Start {
			return "", false
		}
		return string(points[previous.End:next.Start]), true
	}
	if index+1 >= len(input.Native) || input.Native[index+1].ID != next.ID {
		return "", false
	}
	return string(points[previous.End:]) + string([]rune(input.Native[index+1].Text)[:next.Start]), true
}

func attributionBoundaryGlyph(part RecognitionText, first bool) Box {
	points := []rune(part.Text)
	if len(part.Characters) == len(points) {
		for i := range points {
			index := i
			if !first {
				index = len(points) - 1 - i
			}
			if !unicode.IsSpace(points[index]) && validBox(part.Characters[index]) {
				return part.Characters[index]
			}
		}
	}
	// Preserve the existing whole-run estimate when native glyphs are unavailable.
	box := part.Box
	box.Width /= float64(len([]rune(recognitionSemanticText(part.Text))))
	if !first {
		box.X += part.Box.Width - box.Width
	}
	return box
}

// Coordinates are normalized; absorb only floating-point roundoff at spacing boundaries.
const attributionGeometryRoundoff = 8 * 0x1p-52

func speakerGlyphsSeparated(left, right Box) bool {
	space := math.Max(math.Min(left.Width, right.Width)/2, splitTitleGeometryTolerance)
	return right.X-(left.X+left.Width) >= space-attributionGeometryRoundoff
}

func printedSpeakerSpace(left, right RecognitionText, gap string) bool {
	before, after := []rune(left.Text), []rune(right.Text)
	return gap != "" || unicode.IsSpace(before[len(before)-1]) || unicode.IsSpace(after[0])
}

func speakerSourceSeparated(left, right RecognitionText, gap string) bool {
	return printedSpeakerSpace(left, right, gap) || speakerGlyphsSeparated(attributionBoundaryGlyph(left, false), attributionBoundaryGlyph(right, true))
}

// Title completeness is independent of the speaker model. Omitted neighboring
// native intervals cannot be assumed to be fixed text if they meet the title.
func nativeTitleCoverage(input RecognitionPage, result RecognitionResult, title RecognitionBlock, fixed []FixedSlot) bool {
	refs, ok := recognitionReferences(input, title)
	parts, partsOK := recognitionBlockParts(input, title)
	if !ok || !partsOK || len(refs) == 0 {
		return false
	}
	first, last := refs[0], refs[len(refs)-1]
	firstIndex := slices.IndexFunc(input.Native, func(p RecognitionText) bool { return p.ID == first.ID })
	lastIndex := slices.IndexFunc(input.Native, func(p RecognitionText) bool { return p.ID == last.ID })
	if firstIndex < 0 || lastIndex < 0 || strings.TrimSpace(string([]rune(input.Native[firstIndex].Text)[:first.Start])) != "" {
		return false
	}
	for j := 1; j < len(refs); j++ {
		gap, ok := nativeAttributionGap(input, refs[j-1], refs[j])
		if !ok || strings.TrimSpace(gap) != "" {
			return false
		}
		// Any same-run gap remaining after assembly coalescing has other ownership.
		if refs[j-1].ID == refs[j].ID && gap != "" {
			return false
		}
	}
	for _, block := range result.Blocks {
		switch block.Role {
		case "fixed_label", "body_date", "body_editor", "body_transcriber", "illustration":
		default:
			continue
		}
		omitted, ok := recognitionReferences(input, block)
		if !ok {
			return false
		}
		for _, ref := range omitted {
			index := slices.IndexFunc(input.Native, func(p RecognitionText) bool { return p.ID == ref.ID })
			if index < 0 || strings.TrimSpace(string([]rune(input.Native[index].Text)[ref.Start:ref.End])) == "" {
				continue
			}
			if ref.ID == first.ID && ref.End <= first.Start || ref.ID == last.ID && ref.Start >= last.End {
				return false
			}
			if index != firstIndex-1 && index != lastIndex+1 {
				continue
			}
			pieces, ok := recognitionBlockParts(input, RecognitionBlock{SourceRanges: []RecognitionSourceRange{ref}})
			if !ok || len(pieces) != 1 {
				return false
			}
			box := pieces[0].Box
			if slices.ContainsFunc(fixed, func(s FixedSlot) bool { return s.SourcePosition && s.Box == box }) {
				continue
			}
			if index == firstIndex-1 && attributionSourceMayMeet(pieces[0], parts[0]) ||
				index == lastIndex+1 && attributionSourceMayMeet(parts[len(parts)-1], pieces[0]) {
				return false
			}
		}
	}
	return true
}

// One proposed speaker must not span evidence of a separate name. Printing
// or omitting whitespace does not resolve whether it belongs to one person.
func nativeSpeakerPartitions(input RecognitionPage, result RecognitionResult, group string) bool {
	for _, block := range result.Blocks {
		if block.Group != group || block.Role != "body_speaker" || block.Mode != "native" {
			continue
		}
		refs, ok := recognitionReferences(input, block)
		parts, partsOK := recognitionBlockParts(input, block)
		if !ok || !partsOK || len(refs) == 0 {
			return false
		}
		for j, part := range parts {
			if strings.IndexFunc(strings.TrimSpace(part.Text), unicode.IsSpace) >= 0 {
				return false
			}
			for k := 1; k < len(part.Characters); k++ {
				left, right := part.Characters[k-1], part.Characters[k]
				if validBox(left) && validBox(right) && speakerGlyphsSeparated(left, right) {
					return false
				}
			}
			if j == 0 {
				continue
			}
			gap, ok := nativeAttributionGap(input, refs[j-1], refs[j])
			if !ok || strings.TrimSpace(gap) != "" || speakerSourceSeparated(parts[j-1], part, gap) {
				return false
			}
		}
	}
	return true
}

// A separator owns one visible tilde; narrow its source range only with measured glyph evidence.
func nativeSeparatorRange(input RecognitionPage, block RecognitionBlock) (RecognitionSourceRange, bool) {
	if block.Role != "body_separator" || block.Mode != "native" {
		return RecognitionSourceRange{}, false
	}
	refs, ok := recognitionReferences(input, block)
	if !ok || len(refs) != 1 {
		return RecognitionSourceRange{}, false
	}
	ref := refs[0]
	for _, part := range input.Native {
		if part.ID != ref.ID {
			continue
		}
		points := []rune(part.Text)
		for ref.Start < ref.End && unicode.IsSpace(points[ref.Start]) {
			ref.Start++
		}
		for ref.End > ref.Start && unicode.IsSpace(points[ref.End-1]) {
			ref.End--
		}
		if ref.End-ref.Start == 1 && strings.ContainsRune("~～〜", points[ref.Start]) {
			if (ref.Start != 0 || ref.End != len(points)) && (len(part.Characters) != len(points) || !validBox(part.Characters[ref.Start])) {
				// A fully owned independent run can be retained for review without inventing a glyph box.
				if refs[0].Start == 0 && refs[0].End == len(points) {
					return refs[0], true
				}
				return RecognitionSourceRange{}, false
			}
			return ref, true
		}
		break
	}
	return RecognitionSourceRange{}, false
}

// Preserve every source interval in the attribution, not just its first reference.
func adjacentNativeAttribution(input RecognitionPage, blocks []RecognitionBlock) bool {
	var previous RecognitionSourceRange
	var previousPart RecognitionText
	for i, b := range blocks {
		visualTitle := i == 0 && b.Mode == "visual"
		if b.Group != blocks[0].Group || b.Mode != "native" && !visualTitle {
			return false
		}
		refs, ok := recognitionReferences(input, b)
		parts, partsOK := recognitionBlockParts(input, b)
		if !ok || !partsOK {
			return false
		}
		// Without native title glyphs the native separator anchors the attribution, not the proposed visual box.
		if visualTitle && len(refs) == 0 {
			continue
		}
		if len(refs) == 0 {
			return false
		}
		if b.Role == "body_separator" {
			separator, ok := nativeSeparatorRange(input, b)
			if !ok {
				return false
			}
			refs[0] = separator
		}
		for j, ref := range refs {
			if previous.ID == "" {
				index := slices.IndexFunc(input.Native, func(p RecognitionText) bool { return p.ID == ref.ID })
				if index < 0 || strings.TrimSpace(string([]rune(input.Native[index].Text)[:ref.Start])) != "" {
					return false
				}
			} else {
				gap, adjacent := nativeAttributionGap(input, previous, ref)
				if !adjacent {
					return false
				}
				// Printed blanks on either side of the separator may be unclaimed.
				if strings.TrimSpace(gap) != "" {
					return false
				}
				anotherSpeaker := i > 0 && b.Role == "body_speaker" && blocks[i-1].Role == "body_speaker" && j == 0
				sameRunTitleCut := i == 1 && b.Role == "body_speaker" && j == 0 && previous.ID == ref.ID
				if anotherSpeaker || sameRunTitleCut {
					// Splitting an uninterrupted source run needs printed or measured separation.
					separated := speakerSourceSeparated(previousPart, parts[j], gap)
					if !separated {
						return false
					}
				}
				if i >= 1 {
					space := printedSpeakerSpace(previousPart, parts[j], gap)
					// Printed separation can account for local padding, but not a jump to another column.
					firstSpeaker := b.Role == "body_speaker" && j == 0 && !anotherSpeaker
					padding := space && (b.Role == "body_separator" || firstSpeaker || anotherSpeaker && previous.ID == ref.ID)
					if !attributionRunsAdjacent(input, previousPart, parts[j], padding) {
						return false
					}
				}
			}
			previous, previousPart = ref, parts[j]
		}
	}
	index := slices.IndexFunc(input.Native, func(p RecognitionText) bool { return p.ID == previous.ID })
	return index >= 0 && strings.TrimSpace(string([]rune(input.Native[index].Text)[previous.End:])) == ""
}

// Omitted source with either measured glyph or enclosing run proximity
// still warrants review; uncertainty in the bounding run cannot clear it.
func attributionSourceMayMeet(left, right RecognitionText) bool {
	return attributionSharesSourceLine(left, right) &&
		(attributionRunsNear(attributionBoundaryGlyph(left, false), attributionBoundaryGlyph(right, true), 0) ||
			attributionRunsNear(left.Box, right.Box, 0))
}

func attributionSharesSourceLine(left, right RecognitionText) bool {
	if left.SourceLine > 0 && right.SourceLine > 0 {
		return left.SourceLine == right.SourceLine
	}
	return sourceBoxesShareBaseline(left.Box, right.Box)
}

func attributionRunsNear(left, right Box, extraGap float64) bool {
	return validBox(left) && validBox(right) && right.X >= left.X &&
		right.X-(left.X+left.Width) <= math.Max(left.Height, right.Height)+splitTitleGeometryTolerance+attributionGeometryRoundoff+extraGap
}

func attributionRunsAdjacent(input RecognitionPage, left, right RecognitionText, padding bool) bool {
	if !attributionSharesSourceLine(left, right) {
		return false
	}
	// Native source order remains meaningful when neighboring glyph boxes overlap.
	a, b := attributionBoundaryGlyph(left, false), attributionBoundaryGlyph(right, true)
	extraGap := 0.0
	if padding {
		extraGap = math.Max(a.Width, b.Width)
	}
	if !attributionRunsNear(a, b, extraGap) || b.X+b.Width <= a.X+a.Width {
		return false
	}
	for _, frame := range input.Frames {
		box := frame.Box
		center := b.Y + b.Height/2
		if box.X >= a.X+a.Width-splitTitleGeometryTolerance && box.X < b.X+b.Width-splitTitleGeometryTolerance &&
			box.X+box.Width > a.X+a.Width+splitTitleGeometryTolerance && center >= box.Y-attributionGeometryRoundoff && center <= box.Y+box.Height+attributionGeometryRoundoff {
			return false
		}
	}
	return true
}

// A horizontal blank at the original native boundary can make a nearby run
// ambiguous even beyond the strict cross-run attribution limit.
func attributionTailMayMeet(last, original, next RecognitionText) bool {
	if attributionSourceMayMeet(last, next) {
		return true
	}
	if !attributionSharesSourceLine(last, next) {
		return false
	}
	before, after := []rune(original.Text), []rune(next.Text)
	if !unicode.Is(unicode.Zs, before[len(before)-1]) && !unicode.Is(unicode.Zs, after[0]) {
		return false
	}
	left, right := attributionBoundaryGlyph(last, false), attributionBoundaryGlyph(next, true)
	// Native blanks have no glyph box; use one local glyph width as a review margin only.
	return attributionRunsNear(left, right, math.Max(left.Width, right.Width))
}

func attributionBlocks(blocks []RecognitionBlock) []RecognitionBlock {
	if len(blocks) < 3 || blocks[1].Role != "body_separator" {
		return nil
	}
	return speakerAttributionBlocks(blocks)
}

func speakerAttributionBlocks(blocks []RecognitionBlock) []RecognitionBlock {
	if len(blocks) < 2 {
		return nil
	}
	first := 1
	if blocks[first].Role == "body_separator" {
		first++
	}
	end := first
	for end < len(blocks) && blocks[end].Role == "body_speaker" && blocks[end].Group == blocks[0].Group {
		end++
	}
	if end == first {
		return nil
	}
	return blocks[:end]
}

func independentFrameAttribution(input RecognitionPage, result RecognitionResult, titleIndex int, frame Box, ref RecognitionSourceRange) bool {
	for i, block := range result.Blocks {
		if i == titleIndex || block.Role != "body_title" || !splitTitleFrameNear(frame, block.Box) {
			continue
		}
		sequence := attributionBlocks(result.Blocks[i:])
		if len(sequence) == 0 {
			continue
		}
		claimed, ok := nativeSeparatorRange(input, sequence[1])
		if ok && claimed == ref && completeNativeAttribution(input, result, i) && nativeSpeakerPartitions(input, result, block.Group) {
			return true
		}
	}
	return false
}

// A fully visual title without a printed separator needs an actual first speaker glyph at its edge.
func directVisualSpeakerAdjacent(input RecognitionPage, speaker RecognitionBlock, starts []RecognitionSourceRange) bool {
	if speaker.Mode != "native" || len(starts) == 0 {
		return false
	}
	refs, ok := recognitionReferences(input, speaker)
	parts, partsOK := recognitionBlockParts(input, speaker)
	if !ok || !partsOK || len(refs) == 0 {
		return false
	}
	first := refs[0]
	index := slices.IndexFunc(input.Native, func(part RecognitionText) bool { return part.ID == first.ID })
	if index < 0 {
		return false
	}
	points := []rune(input.Native[index].Text)
	for first.Start < first.End && unicode.IsSpace(points[first.Start]) {
		first.Start++
	}
	if first.Start == first.End || strings.TrimSpace(string(points[:first.Start])) != "" {
		return false
	}
	first.End = first.Start + 1
	if slices.ContainsFunc(starts, func(ref RecognitionSourceRange) bool { return ref != first }) {
		return false
	}
	// A candidate box shifted past a native separator must not turn the name into a separator-free attribution.
	if index > 0 {
		previous := input.Native[index-1]
		last, _ := utf8.DecodeLastRuneInString(strings.TrimRightFunc(previous.Text, unicode.IsSpace))
		if strings.ContainsRune("~～〜", last) && attributionTailMayMeet(previous, previous, parts[0]) {
			return false
		}
	}
	return true
}

// A standalone separator followed by an omitted native run is unresolved source
// evidence on an unanchored visual page, even when both reads invent the same box.
func unresolvedNativeAttribution(input RecognitionPage, result RecognitionResult) bool {
	covered := map[string][]bool{}
	for _, part := range input.Native {
		covered[part.ID] = make([]bool, len([]rune(part.Text)))
	}
	for _, block := range result.Blocks {
		if block.Role != "fixed_label" {
			continue
		}
		refs, ok := recognitionReferences(input, block)
		if !ok {
			continue
		}
		for _, ref := range refs {
			for i := ref.Start; i < ref.End; i++ {
				covered[ref.ID][i] = true
			}
		}
	}
	fullyOmitted := func(part RecognitionText) bool {
		for i, point := range []rune(part.Text) {
			if !unicode.IsSpace(point) && !covered[part.ID][i] {
				return false
			}
		}
		return true
	}
	for i, part := range input.Native {
		if !fullyOmitted(part) || i > 0 && attributionSourceMayMeet(input.Native[i-1], part) {
			continue
		}
		points := []rune(part.Text)
		start := slices.IndexFunc(points, func(point rune) bool { return !unicode.IsSpace(point) })
		if start < 0 || !strings.ContainsRune("~～〜", points[start]) {
			continue
		}
		if strings.IndexFunc(string(points[start+1:]), unicode.IsLetter) >= 0 {
			// A single native run can contain the separator and name; measure their boundary.
			parts, ok := recognitionBlockParts(input, RecognitionBlock{SourceRanges: []RecognitionSourceRange{{ID: part.ID, Start: start, End: start + 1}, {ID: part.ID, Start: start + 1, End: len(points)}}})
			if ok && attributionRunsAdjacent(input, parts[0], parts[1], false) {
				return true
			}
		} else if isSpeakerSeparator(part.Text) && i+1 < len(input.Native) {
			next := input.Native[i+1]
			if fullyOmitted(next) && strings.IndexFunc(next.Text, unicode.IsLetter) >= 0 && attributionSourceMayMeet(part, next) {
				return true
			}
		}
	}
	return false
}

// Bind the actual source separator instead of allowing another claimed separator to clear review.
func visualFrameAttributionReview(input RecognitionPage, result RecognitionResult, titleIndex int) bool {
	title := result.Blocks[titleIndex]
	if title.Mode != "visual" {
		return false
	}
	starts, uncertain := visualTitleFrameGlyphs(input, result, titleIndex)
	if uncertain {
		return true
	}
	separators := separatorGlyphs(input, starts)
	sequence := attributionBlocks(result.Blocks[titleIndex:])
	if len(separators) == 0 {
		if len(title.SourceIDs)+len(title.SourceRanges) != 0 {
			return false
		}
		// A fully visual title needs either its native separator or direct source continuity to the speaker.
		if len(sequence) != 0 {
			return true
		}
		direct := speakerAttributionBlocks(result.Blocks[titleIndex:])
		if len(direct) != 0 {
			return !directVisualSpeakerAdjacent(input, direct[1], starts)
		}
		if len(starts) != 0 || slices.ContainsFunc(input.Frames, func(frame RecognitionFrame) bool { return splitTitleFrameNear(frame.Box, title.Box) }) {
			return false
		}
		return unresolvedNativeAttribution(input, result)
	}
	if len(sequence) == 0 {
		return true
	}
	claimed, ok := nativeSeparatorRange(input, sequence[1])
	return !ok || slices.ContainsFunc(separators, func(ref RecognitionSourceRange) bool { return ref != claimed })
}

// Raw native adjacency warrants review. Only a complete, exclusively owned
// title/separator/speaker sequence can authorize automatic title restoration.
func nativeAttributionStatus(input RecognitionPage, result RecognitionResult, titleIndex int) (present, verified bool) {
	title := result.Blocks[titleIndex]
	if visualFrameAttributionReview(input, result, titleIndex) {
		return true, false
	}
	present = splitTitleSourceAttribution(input, title)
	for _, block := range result.Blocks {
		if block.Group == title.Group && (block.Role == "body_separator" || block.Role == "body_speaker") {
			present = true
		}
	}
	return present, present && completeNativeAttribution(input, result, titleIndex)
}

func completeNativeAttribution(input RecognitionPage, result RecognitionResult, titleIndex int) bool {
	title := result.Blocks[titleIndex]
	sequence := speakerAttributionBlocks(result.Blocks[titleIndex:])
	if len(sequence) == 0 || !adjacentNativeAttribution(input, sequence) {
		return false
	}
	if sequence[1].Role == "body_separator" {
		separator, ok := nativeSeparatorRange(input, sequence[1])
		if !ok || separator.End-separator.Start != 1 {
			return false
		}
	}
	if title.Mode == "native" {
		for _, b := range sequence[1:] {
			if math.Abs(title.Box.Y-b.Box.Y) > math.Max(title.Box.Height, b.Box.Height) || b.Box.X < title.Box.X {
				return false
			}
		}
	}
	// A later speaker for this group that is not part of the adjacent sequence
	// cannot borrow the verified attribution of the first speaker.
	for _, b := range result.Blocks[titleIndex+len(sequence):] {
		if b.Group == title.Group && b.Role == "body_speaker" {
			return false
		}
	}
	last := sequence[len(sequence)-1]
	refs, _ := recognitionReferences(input, last)
	parts, _ := recognitionBlockParts(input, last)
	index := slices.IndexFunc(input.Native, func(p RecognitionText) bool { return p.ID == refs[len(refs)-1].ID })
	if index+1 < len(input.Native) {
		next := input.Native[index+1]
		if attributionTailMayMeet(parts[len(parts)-1], input.Native[index], next) {
			// An independently owned title is a boundary; an omitted or
			// unrelated adjacent run is insufficient to establish the name's end.
			for _, b := range result.Blocks {
				if b.Role != "body_title" || b.Group == title.Group {
					continue
				}
				refs, ok := recognitionReferences(input, b)
				if ok && len(refs) > 0 && refs[0].ID == next.ID && strings.TrimSpace(string([]rune(next.Text)[:refs[0].Start])) == "" {
					return true
				}
			}
			return false
		}
	}
	return true
}

// Range partitioning and provider group spelling may vary; retained block boundaries and scalar ownership may not.
func recognitionSemanticSHA256(input RecognitionPage, result RecognitionResult) (string, bool) {
	type article struct {
		anchor, kind, title string
		speakers            []string
		prose, separator    bool
	}
	groups := map[string]*article{}
	if c := input.Continuation; c != nil && c.Group != "" {
		groups[c.Group] = &article{anchor: c.Anchor, kind: c.Kind, title: c.Title, speakers: c.Speakers, prose: true}
	}
	var articles []*article
	assignments := map[string]string{}
	var order []string
	otherGroups := map[string]string{}
	bindOmittedRoles := input.Page >= 2 && (input.Page <= input.TotalPages-2 || input.Page == input.TotalPages-1 && slices.ContainsFunc(result.Blocks, func(b RecognitionBlock) bool { return b.Role == "body_title" }))
	for i, block := range result.Blocks {
		role := block.Role
		omitted := role == "fixed_label" || role == "body_date" || role == "body_transcriber" || role == "body_editor"
		value := block.Text
		if block.Mode == "native" && len(block.SourceIDs)+len(block.SourceRanges) > 0 {
			var ok bool
			value, _, ok = recognitionNativeValue(input, block)
			if !ok {
				return "", false
			}
		}
		value = recognitionSemanticText(value)
		if strings.HasPrefix(role, "body_") && !omitted && value == "" {
			return "", false
		}
		if role == "body_speaker" && strings.ContainsAny(value, "~～〜") {
			return "", false
		}
		if role == "body_title" && strings.ContainsAny(value, "~～〜") && !nativeTitleWithAttribution(input, result.Blocks[i:], value) {
			return "", false
		}
		refs, ok := recognitionReferences(input, block)
		if !ok {
			return "", false
		}
		var scalars []string
		for _, ref := range refs {
			var text []rune
			for _, native := range input.Native {
				if native.ID == ref.ID {
					text = []rune(native.Text)
					break
				}
			}
			for i := ref.Start; i < ref.End; i++ {
				if !unicode.IsSpace(text[i]) {
					scalars = append(scalars, fmt.Sprintf("%s:%d", ref.ID, i))
				}
			}
		}
		ownerAnchor := ""
		if strings.HasPrefix(role, "body_") && !omitted {
			if role == "body_title" {
				if groups[block.Group] != nil {
					return "", false
				}
				anchor := strings.Join(scalars, ",")
				if anchor == "" {
					anchor = fmt.Sprintf("p%d-visual-%d:%s", input.Page, len(articles), value)
				}
				group := &article{anchor: anchor, kind: block.SectionKind, title: value}
				groups[block.Group] = group
				articles = append(articles, group)
			}
			owner := groups[block.Group]
			if owner == nil {
				return "", false
			}
			switch role {
			case "body_speaker":
				if owner.prose || slices.Contains(owner.speakers, value) {
					return "", false
				}
				owner.speakers = append(owner.speakers, value)
			case "body_separator":
				if owner.prose || strings.Trim(value, "~～〜") != "" || owner.separator {
					return "", false
				}
				owner.separator = true
			case "body_paragraph", "body_topic", "body_quote":
				owner.prose = true
			}
			ownerAnchor = owner.anchor
		} else if !omitted && (strings.HasPrefix(role, "hymn_") || role == "cover_work" || role == "cover_word" || role == "cover_worship" || role == "back_summary" || role == "announcement" || role == "prayer") {
			family := role
			if strings.HasPrefix(role, "hymn_") {
				family = "hymn"
			}
			key := family + ":" + block.Group
			if otherGroups[key] == "" {
				anchor := fmt.Sprintf("p%d-visual:%s", input.Page, value)
				if len(scalars) > 0 {
					anchor = scalars[0]
				}
				otherGroups[key] = anchor
			}
			ownerAnchor = otherGroups[key]
		}
		classification := role + ":" + ownerAnchor
		footerRoles := map[string]string{}
		if omitted {
			classification = "omitted"
			// Bind omitted source-range roles on body pages irrespective of
			// text composition or geometry. The adjacent page may reveal a
			// title that neither read could identify from this page alone.
			if bindOmittedRoles {
				for _, ref := range refs {
					for _, native := range input.Native {
						if ref.ID != native.ID {
							continue
						}
						value := classification + ":" + role + ":" + block.Mode
						points := []rune(strings.TrimSpace(native.Text))
						if role == "fixed_label" && block.Mode == "native" && len(points) == 1 && unicode.Is(unicode.Han, points[0]) && len(refs) == 1 && ref.Start == 0 && ref.End == len([]rune(native.Text)) {
							value += ":whole"
						}
						footerRoles[native.ID] = value
					}
				}
			}
		}
		if !omitted {
			order = append(order, "block:"+classification)
		}
		for _, scalar := range scalars {
			assignments[scalar] = classification
			id, _, _ := strings.Cut(scalar, ":")
			if value := footerRoles[id]; value != "" {
				assignments[scalar] = value
			}
			if !omitted {
				order = append(order, scalar+":"+classification)
			}
		}
		for _, imageID := range block.ImageIDs {
			key := "image:" + imageID
			assignments[key] = classification
			if !omitted {
				order = append(order, key+":"+classification)
			}
		}
		if block.Mode == "visual" && !omitted && role != "illustration" {
			order = append(order, "visual:"+classification+":"+block.Text, "visual-topic-frame:"+recognitionVisualTopicFrameStatus(input, block))
			if role == "body_title" {
				order = append(order, fmt.Sprintf("visual-attribution-review:%t", visualFrameAttributionReview(input, result, i)))
			}
		}

	}
	// A gap owned by another block cannot be an equivalent whitespace-only partition.
	for id, positions := range nativeTextGapOwners(input, result) {
		for offset, owner := range positions {
			if owner != "" {
				assignments[fmt.Sprintf("text-gap:%s:%d", id, offset)] = owner
			}
		}
	}
	// Bind the exact source intervals that will be rendered, including whitespace.
	projected, ok := coalesceNativeTextRanges(input, result)
	if !ok {
		return "", false
	}
	for i, block := range projected.Blocks {
		if block.Mode != "native" {
			continue
		}
		switch block.Role {
		case "fixed_label", "illustration", "body_date", "body_transcriber", "body_editor":
			continue
		}
		refs, ok := recognitionReferences(input, renderedNativeRecognitionBlock(input, projected, i))
		if !ok {
			return "", false
		}
		encoded, _ := json.Marshal(refs)
		order = append(order, "native-ranges:"+string(encoded))
	}
	var inventory []any
	for _, a := range articles {
		if a.separator && len(a.speakers) == 0 {
			return "", false
		}
		inventory = append(inventory, []any{a.anchor, a.kind, a.title, a.speakers})
	}
	raw, _ := json.Marshal([]any{input.SourceSHA256, input.Page, input.Continuation, inventory, assignments, order})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), true
}

func NextRecognitionContinuation(input RecognitionPage, result RecognitionResult) (*RecognitionContinuation, error) {
	signature, ok := recognitionSemanticSHA256(input, result)
	if !ok || result.SemanticSHA256 != signature {
		return nil, ErrRecognition
	}
	next := RecognitionContinuation{Speakers: []string{}}
	if input.Continuation != nil {
		next = *input.Continuation
		next.Speakers = slices.Clone(next.Speakers)
	}
	for _, block := range result.Blocks {
		switch block.Role {
		case "body_title":
			refs, _ := recognitionReferences(input, block)
			anchor := fmt.Sprintf("p%d:%s", input.Page, block.Group)
			if len(refs) > 0 {
				anchor = fmt.Sprintf("%s:%d", refs[0].ID, refs[0].Start)
			}
			next.Group, next.Anchor, next.Kind, next.Title, next.Speakers = block.Group, anchor, block.SectionKind, recognitionSemanticText(block.Text), []string{}
		case "body_speaker":
			if block.Group == next.Group {
				next.Speakers = append(next.Speakers, recognitionSemanticText(block.Text))
			}
		}
	}
	raw, _ := json.Marshal([]any{input, result})
	digest := sha256.Sum256(raw)
	next.PreviousSHA256 = hex.EncodeToString(digest[:])
	return &next, nil
}
