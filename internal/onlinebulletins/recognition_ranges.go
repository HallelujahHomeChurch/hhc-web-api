package onlinebulletins

import (
	"slices"
	"strings"
	"unicode"
)

// Offsets count Unicode scalars in the immutable native text, not UTF-8 bytes.
type RecognitionSourceRange struct {
	ID    string `json:"id"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

func recognitionReferences(input RecognitionPage, block RecognitionBlock) ([]RecognitionSourceRange, bool) {
	if len(block.SourceIDs) > 0 && len(block.SourceRanges) > 0 {
		return nil, false
	}
	native := make(map[string]int, len(input.Native))
	for i, part := range input.Native {
		native[part.ID] = i
	}
	refs := append([]RecognitionSourceRange(nil), block.SourceRanges...)
	for _, id := range block.SourceIDs {
		index, exists := native[id]
		if !exists {
			return nil, false
		}
		refs = append(refs, RecognitionSourceRange{ID: id, End: len([]rune(input.Native[index].Text))})
	}
	last, end := -1, 0
	for _, ref := range refs {
		index, exists := native[ref.ID]
		if !exists || ref.Start < 0 || ref.End <= ref.Start || ref.End > len([]rune(input.Native[index].Text)) || index < last || index == last && ref.Start < end {
			return nil, false
		}
		last, end = index, ref.End
	}
	return refs, true
}

func recognitionBlockParts(input RecognitionPage, block RecognitionBlock) ([]RecognitionText, bool) {
	refs, ok := recognitionReferences(input, block)
	if !ok {
		return nil, false
	}
	native := make(map[string]RecognitionText, len(input.Native))
	for _, part := range input.Native {
		native[part.ID] = part
	}
	parts := make([]RecognitionText, 0, len(refs))
	for _, ref := range refs {
		part := native[ref.ID]
		points := []rune(part.Text)
		if ref.Start != 0 || ref.End != len(points) {
			if len(part.Characters) != len(points) {
				return nil, false
			}
			var glyphs []GeometryText
			for i := ref.Start; i < ref.End; i++ {
				if unicode.IsSpace(points[i]) {
					continue
				}
				if !validBox(part.Characters[i]) {
					return nil, false
				}
				glyphs = append(glyphs, GeometryText{Box: part.Characters[i]})
			}
			if len(glyphs) == 0 {
				return nil, false
			}
			part.Box = textBounds(glyphs)
			part.sourceByteStart = len(string(points[:ref.Start]))
			part.Text = string(points[ref.Start:ref.End])
			part.Characters = part.Characters[ref.Start:ref.End]
		}
		parts = append(parts, part)
	}
	return parts, true
}

func recognitionNativeValue(input RecognitionPage, block RecognitionBlock) (string, Box, bool) {
	parts, ok := recognitionBlockParts(input, block)
	if !ok || len(parts) == 0 {
		return "", Box{}, false
	}
	var value strings.Builder
	var geometry []GeometryText
	for _, part := range parts {
		value.WriteString(part.Text)
		geometry = append(geometry, GeometryText{Box: part.Box})
	}
	return value.String(), textBounds(geometry), true
}

func rangedNativeText(block RecognitionBlock) bool {
	if block.Mode != "native" || len(block.SourceRanges) == 0 {
		return false
	}
	switch block.Role {
	case "fixed_label", "illustration", "body_separator", "body_date", "body_transcriber", "body_editor":
		return false
	default:
		return true
	}
}

// Identify ownership of whitespace at validated range boundaries within native runs.
func nativeTextGapOwners(input RecognitionPage, result RecognitionResult) map[string]map[int]string {
	gaps := map[string]map[int]string{}
	if !slices.ContainsFunc(result.Blocks, rangedNativeText) {
		return gaps
	}
	native := make(map[string][]rune, len(input.Native))
	for _, part := range input.Native {
		native[part.ID] = []rune(part.Text)
	}
	addGap := func(id string, start, end int) {
		if start >= end || slices.ContainsFunc(native[id][start:end], func(point rune) bool { return !unicode.IsSpace(point) }) {
			return
		}
		if gaps[id] == nil {
			gaps[id] = map[int]string{}
		}
		for n := start; n < end; n++ {
			gaps[id][n] = ""
		}
	}
	for _, block := range result.Blocks {
		if !rangedNativeText(block) {
			continue
		}
		for i, ref := range block.SourceRanges {
			if i == 0 || block.SourceRanges[i-1].ID != ref.ID {
				addGap(ref.ID, 0, ref.Start)
			} else {
				addGap(ref.ID, block.SourceRanges[i-1].End, ref.Start)
			}
			if i+1 == len(block.SourceRanges) || block.SourceRanges[i+1].ID != ref.ID {
				addGap(ref.ID, ref.End, len(native[ref.ID]))
			}
		}
	}
	if len(gaps) == 0 {
		return gaps
	}
	// Whole-ID claims cannot coexist with a validated partial range on that ID.
	for _, block := range result.Blocks {
		for _, ref := range block.SourceRanges {
			if positions := gaps[ref.ID]; positions != nil {
				for n := ref.Start; n < ref.End; n++ {
					if _, exists := positions[n]; exists {
						positions[n] = block.Role + ":" + block.Mode
					}
				}
			}
		}
	}
	return gaps
}

// Coalesce only independently validated native ranges of a single retained text block.
func coalesceNativeTextRanges(input RecognitionPage, result RecognitionResult) (RecognitionResult, bool) {
	if !slices.ContainsFunc(result.Blocks, rangedNativeText) {
		return result, true
	}
	native := make(map[string][]rune, len(input.Native))
	for _, part := range input.Native {
		native[part.ID] = []rune(part.Text)
	}
	owners := nativeTextGapOwners(input, result)
	unclaimedSpace := func(id string, n int) bool {
		owner, exists := owners[id][n]
		return exists && owner == ""
	}
	result.Blocks = slices.Clone(result.Blocks)
	for i, block := range result.Blocks {
		if !rangedNativeText(block) {
			continue
		}
		merged := make([]RecognitionSourceRange, 0, len(block.SourceRanges))
		for j, ref := range block.SourceRanges {
			// Restore only contiguous unclaimed spaces up to the next ownership boundary.
			if j == 0 || block.SourceRanges[j-1].ID != ref.ID {
				for ref.Start > 0 && unclaimedSpace(ref.ID, ref.Start-1) {
					ref.Start--
				}
			}
			if j+1 == len(block.SourceRanges) || block.SourceRanges[j+1].ID != ref.ID {
				for ref.End < len(native[ref.ID]) && unclaimedSpace(ref.ID, ref.End) {
					ref.End++
				}
			}
			if len(merged) > 0 {
				last := &merged[len(merged)-1]
				if last.ID == ref.ID {
					for last.End < ref.Start && unclaimedSpace(ref.ID, last.End) {
						last.End++
					}
					for ref.Start > last.End && unclaimedSpace(ref.ID, ref.Start-1) {
						ref.Start--
					}
					if last.End == ref.Start {
						last.End = ref.End
						continue
					}
				}
			}
			merged = append(merged, ref)
		}
		if slices.Equal(merged, block.SourceRanges) {
			continue
		}
		block.SourceRanges = merged
		var ok bool
		block.Text, block.Box, ok = recognitionNativeValue(input, block)
		if !ok {
			return result, false
		}
		result.Blocks[i] = block
	}
	return result, true
}

// Use the same attribution spacing projection for rendering and independent verification.
func renderedNativeRecognitionBlock(input RecognitionPage, result RecognitionResult, index int) RecognitionBlock {
	block := result.Blocks[index]
	if block.Role == "body_separator" {
		if ref, ok := nativeSeparatorRange(input, block); ok {
			block.SourceIDs, block.SourceRanges = nil, []RecognitionSourceRange{ref}
		}
		return block
	}
	separatorIndex := index + 1
	if block.Role == "body_speaker" {
		separatorIndex = index - 1
	} else if block.Role != "body_title" {
		return block
	}
	if separatorIndex < 0 || separatorIndex >= len(result.Blocks) {
		return block
	}
	separator := result.Blocks[separatorIndex]
	if separator.Group != block.Group {
		return block
	}
	separatorRef, separatorOK := nativeSeparatorRange(input, separator)
	refs, ok := recognitionReferences(input, block)
	if !ok || !separatorOK || len(refs) == 0 {
		return block
	}
	// Separator-owned padding can move to its neighboring title or name;
	// another block's claim must remain outside the projected ranges.
	limit := func(start, end int, fromStart bool) int {
		for i, other := range result.Blocks {
			if i == index || i == separatorIndex {
				continue
			}
			for _, ref := range other.SourceRanges {
				if ref.ID == separatorRef.ID && ref.Start < end && ref.End > start {
					if fromStart {
						end = max(start, ref.Start)
					} else {
						start = min(end, ref.End)
					}
				}
			}
		}
		if fromStart {
			return end
		}
		return start
	}
	if block.Role == "body_title" {
		last := &refs[len(refs)-1]
		if last.ID == separatorRef.ID {
			gap, adjacent := nativeAttributionGap(input, *last, separatorRef)
			if adjacent && strings.TrimSpace(gap) == "" {
				last.End = limit(last.End, separatorRef.Start, true)
				block.SourceIDs, block.SourceRanges = nil, refs
			}
		}
	} else if separatorRef.ID == refs[0].ID {
		gap, adjacent := nativeAttributionGap(input, separatorRef, refs[0])
		if adjacent && strings.TrimSpace(gap) == "" {
			refs[0].Start = limit(separatorRef.End, refs[0].Start, false)
			block.SourceIDs, block.SourceRanges = nil, refs
		}
	}
	return block
}

func recognitionVisualReferences(input RecognitionPage, block RecognitionBlock, refs []RecognitionSourceRange) bool {
	for _, part := range input.Native {
		points := []rune(part.Text)
		claimed := make([]bool, len(points))
		for _, ref := range refs {
			if ref.ID == part.ID {
				for i := ref.Start; i < ref.End; i++ {
					claimed[i] = true
				}
			}
		}
		if len(part.Characters) == 0 {
			for _, used := range claimed {
				if used != recognitionBoxesOverlap(block.Box, part.Box) {
					return false
				}
			}
			continue
		}
		for i, point := range points {
			if !unicode.IsSpace(point) && claimed[i] != recognitionBoxesOverlap(block.Box, part.Characters[i]) {
				return false
			}
		}
	}
	return true
}
