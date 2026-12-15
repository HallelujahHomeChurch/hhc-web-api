import {createHash} from 'node:crypto';

// Chromium can report nested span rectangles more than once. Count the union
// of each visual line once when estimating the unwrapped subtitle width.
function lineWidths(slot) {
  const bounds = new Map();
  for (const fragment of slot?.fragments ?? []) {
    for (const {x, y, width} of fragment.lines) {
      if (width <= 0) continue;
      const prior = bounds.get(y);
      bounds.set(y, prior ? [Math.min(prior[0], x), Math.max(prior[1], x + width)] : [x, x + width]);
    }
  }
  return [...bounds.values()].map(([left, right]) => right - left);
}

function fitSubtitle(slot, measured, pageWidth, pageHeight) {
  const widths = lineWidths(measured);
  const available = slot.box.width * pageWidth;
  const required = widths.reduce((sum, width) => sum + width, 0);
  // Allow one point for rounding and retain a readable source heading.
  const ratio = (available - 1) / required;
  const shrink = widths.length >= 2 && ratio >= .8 && ratio < 1 && slot.style.fontSize * ratio >= 12;
  if (shrink) {
    slot.style.fontSize *= ratio;
    slot.style.lineHeight *= ratio;
  }
  // A printed frame can be shorter than the replacement font. Allocate
  // at most two lines and two points of ink overhang. Composition must
  // still reject any collision with the following text.
  if (!widths.length || widths.length > 2 || widths.some(w => w > available)) return shrink;
  const top = slot.box.y * pageHeight;
  const bottom = Math.max(...measured.fragments.flatMap(fragment =>
    fragment.lines.filter(line => line.width > 0).map(line => line.y + line.height)));
  const height = shrink ? slot.style.lineHeight + 1 : bottom - top;
  const limit = slot.style.lineHeight * (shrink ? 1 : widths.length) + 2;
  if (!(height > slot.box.height * pageHeight + .9 && height <= limit && top + height <= pageHeight)) return shrink;
  slot.box.height = height / pageHeight;
  return true;
}

// Printed hymn columns can leave a narrow gutter. Grow only a diagnosed
// one-line lyric frame into empty space, never move text or narrow a column.
function fitHymnLines(page, measured, findings, lyricIds) {
  const metrics = new Map(measured.slots.map(s => [s.slotId, s]));
  let changed = false;
  for (const slot of page.slots) {
    if (!slot.sourceLine || !lyricIds.has(slot.blockId) || !findings.has(slot.id)) continue;
    const ink = inkBounds(metrics.get(slot.id));
    if (!ink || Math.abs(ink.left - slot.box.x * measured.width) > 1) continue;
    const extra = ink.right - (slot.box.x + slot.box.width) * measured.width;
    if (!(extra > .9 && extra <= 2 && ink.right <= measured.width)) continue;
    const occupied = [...page.slots, ...page.fixedSlots ?? []].some(({box}) =>
      box.x > slot.box.x && box.x * measured.width < ink.right + 1 &&
      box.y < slot.box.y + slot.box.height && box.y + box.height > slot.box.y);
    if (occupied) continue;
    slot.box.width = ink.right / measured.width - slot.box.x;
    changed = true;
  }
  return changed;
}

function fitAttribution(page, title, component, measurements, pageWidth) {
  const separator = page.fixedSlots?.find(s => s.id === `fixed-${component.id}-speakerSeparator` && s.element === 'speakerSeparator');
  const speakers = component.bodySection.contributors?.filter(c => c.role === 'speaker') ?? [];
  if (!separator || speakers.length !== 1) return false;
  const authorSlots = page.slots.filter(s => s.blockId === speakers[0].name.id);
  if (authorSlots.length !== 1 || !authorSlots[0].sourceLine) return false;
  const author = authorSlots[0];
  // Only reposition an attribution that shares the printed title's baseline.
  if ([separator, author].some(s => Math.abs(s.box.y - title.box.y) > title.box.height / 2)
      || separator.box.x <= title.box.x || author.box.x < separator.box.x + separator.box.width - .001) return false;
  const titleWidths = lineWidths(measurements.get(title.id));
  const authorWidths = lineWidths(measurements.get(author.id));
  const separatorWidths = lineWidths(measurements.get(separator.id));
  if ([titleWidths, authorWidths, separatorWidths].some(widths => widths.length !== 1)) return false;
  const width = (titleWidths[0] + 1) / pageWidth;
  const shift = title.box.x + width - separator.box.x;
  // A separator glyph can extend a fraction of a point past its source box.
  const nameStart = Math.max(author.box.x + shift, separator.box.x + shift + (separatorWidths[0] + 1) / pageWidth);
  const nameShift = nameStart - author.box.x;
  if (shift <= 0 || (author.box.width - nameShift) * pageWidth < authorWidths[0] + 1) return false;
  // A source subtitle may follow the speaker on the same line. Keep its
  // trailing edge fixed when moving the name would otherwise cover it.
  const trailing = page.slots.filter(s => s.sourceLine && s.componentId === title.componentId &&
    s.blockId === component.bodySection.subtitle?.id && s.box.x > author.box.x && s.box.y === author.box.y);
  if (trailing.length === 1) {
    const [subtitle] = trailing;
    const widths = lineWidths(measurements.get(subtitle.id));
    const offset = nameStart + (authorWidths[0] + 1) / pageWidth - subtitle.box.x;
    if (offset > 0) {
      if (widths.length !== 1 || (subtitle.box.width - offset) * pageWidth < widths[0] + 1) return false;
      subtitle.box.x += offset;
      subtitle.box.width -= offset;
    }
  }
  title.box.width = width;
  separator.box.x += shift;
  author.box.x = nameStart;
  author.box.width -= nameShift;
  return true;
}

function inkBounds(slot) {
  let bounds;
  for (const fragment of slot?.fragments ?? []) {
    for (const {x, y, width, height} of fragment.lines) {
      if (width <= 0) continue;
      if (!bounds) bounds = {left: x, right: x + width, y, height};
      if (Math.abs(y - bounds.y) > 1) return;
      bounds.left = Math.min(bounds.left, x);
      bounds.right = Math.max(bounds.right, x + width);
    }
  }
  return bounds;
}

// Compare both edges in each coordinate system. A shared top alone can also
// describe a taller adjacent run, so only allow small, proportional drift.
function alignedRuns(a, b) {
  const tolerance = Math.min(a.height, b.height) / 8;
  return Math.abs(a.y - b.y) <= tolerance && Math.abs((a.y + a.height) - (b.y + b.height)) <= tolerance;
}

// Repair only two diagnosed source runs sharing a baseline and a body section.
// Use rendered ink rather than the source allocation (which can span the row).
function fitSourcePairs(page, measured, findings, bodyBlocks) {
  const rows = [];
  const metrics = new Map(measured.slots.map(slot => [slot.slotId, slot]));
  // Mixed font sizes can share a printed baseline but have different tops.
  // Group all nearby runs, including unflagged ones, to reject ambiguous rows.
  const runs = page.slots.filter(s => s.sourceLine && bodyBlocks.has(s.blockId));
  for (const slot of runs.sort((a, b) => a.box.y - b.box.y)) {
    const row = rows.at(-1);
    const previous = row?.at(-1).box;
    if (previous && slot.box.y - previous.y <= Math.min(slot.box.height, previous.height) / 8) row.push(slot);
    else rows.push([slot]);
  }
  let changed = false;
  for (const row of rows) {
    if (row.length !== 2 || !row.every(slot => findings.has(slot.id))) continue;
    const [left, right] = row.sort((a, b) => a.box.x - b.box.x);
    if (left.componentId !== right.componentId || left.box.x >= right.box.x) continue;
    const first = inkBounds(metrics.get(left.id));
    const second = inkBounds(metrics.get(right.id));
    if (!first || !second) continue;
    if (left.box.y === right.box.y) {
      if (Math.abs(first.y - second.y) > 1) continue;
    } else if (!alignedRuns(left.box, right.box) || !alignedRuns(first, second)) continue;
    const overlap = first.right - second.left;
    // Prefer one point of clearance. Keep the half-line displacement cap
    // even when the two runs can only be separated by a fraction of a point.
    const shift = Math.min(overlap + 1, first.height / 2);
    const room = (right.box.x + right.box.width) * measured.width - second.right;
    if (!(overlap > 0 && shift >= overlap + .2 && room >= shift + 1)) continue;
    right.box.x += shift / measured.width;
    right.box.width -= shift / measured.width;
    changed = true;
  }
  return changed;
}

// A printed cover can place the two headings side by side, while a canonical
// title wraps over its neighbour. Let the pinned cover composer measure both
// rows together instead of restoring the printed offsets after composition.
function fitCoverHeadings(page, findings) {
  const headings = page.fixedSlots?.filter(slot =>
    ['title', 'subtitle'].includes(slot.element)) ?? [];
  if (!headings.some(slot => slot.sourcePosition)) return false;
  if (!headings.some(slot => findings.has(slot.id))) return false;
  for (const slot of headings) delete slot.sourcePosition;
  return true;
}

// The paper renderer preserves hard source lines. Scale only diagnosed
// overlong paragraphs, once per block, retaining the original line spacing,
// fragment boundaries and relative sizes of all inline spans.
function fitBodyLines(document, measurement, overflow, bodyBlocks) {
  let changed = false;
  const scales = new Map();
  for (const page of document.layoutManifest.pages) {
    const findings = overflow.get(page.pageId);
    if (!findings?.size) continue;
    const measured = measurement.pages.find(p => p.pageId === page.pageId);
    if (!measured) continue;
    const slots = new Map(measured.slots.map(s => [s.slotId, s]));
    for (const slot of page.slots) {
      if (!slot.sourceLine || !bodyBlocks.has(slot.blockId) || !findings.has(slot.id)) continue;
      const metric = slots.get(slot.id);
      // Older PDFs sometimes allocate 14 points for a 15-point source
      // line. Restore only the missing leading, within clear space above
      // the next row. Neither the baseline nor the text moves.
      const top = slot.box.y * measured.height;
      const bottom = top + slot.box.height * measured.height;
      let end = top;
      let left = Infinity;
      let right = -Infinity;
      for (const fragment of metric?.fragments ?? []) {
        for (const line of fragment.lines) {
          if (line.width <= 0) continue;
          end = Math.max(end, line.y + line.height);
          left = Math.min(left, line.x);
          right = Math.max(right, line.x + line.width);
        }
      }
      if (end > bottom + .9 && end <= bottom + 2 && end + .25 <= measured.height &&
          !page.slots.some(other => other.box.y > slot.box.y && other.box.y * measured.height < end + .25)) {
        slot.box.height = (end + .25 - top) / measured.height;
        changed = true;
      }
      // Mixed-size spans on one source line can have different tops.
      // Measure their horizontal union only when the row fits vertically.
      if (end > bottom + 2 || Math.abs(left - slot.box.x * measured.width) > 1) continue;
      const width = slot.box.width * measured.width;
      if (right - left <= width + 1) continue;
      const scale = (width - 2) / (right - left);
      scales.set(slot.blockId, Math.min(scale, scales.get(slot.blockId) ?? 1));
    }
  }
  for (const component of document.components) {
    for (const block of component.bodySection?.blocks ?? []) {
      const scale = scales.get(block.id);
      if (!(scale >= .9 && scale < 1 && block.style.fontSize * scale >= 12)) continue;
      block.style.fontSize *= scale;
      for (const sentence of block.sentences) {
        for (const span of sentence.spans) {
          if (span.fontSize != null) span.fontSize *= scale;
        }
      }
      changed = true;
    }
  }
  return changed;
}

// Fit diagnosed source-positioned runs before full composition and validation.
export async function fitMeasuredSourceLayout(input, renderer) {
  const submission = JSON.parse(input.submissionJSON);
  const {document} = submission;
  if (!['v12', 'v13'].includes(document.layoutManifest.rendererVersion)) return;
  const components = new Map(document.components.map(c => [c.id, c]));
  const bodyBlocks = new Set(document.components.flatMap(c => (c.bodySection?.blocks ?? []).map(b => b.id)));
  const targets = [];
  for (const page of document.layoutManifest.pages) {
    if (page.pageId === document.pages[1]?.id) {
      // A source body retains its page slots during composition, including
      // a canonical subtitle without printed coordinates (issue 1658).
      const sourceBody = page.slots.some(slot => slot.sourceLine && bodyBlocks.has(slot.blockId));
      const subtitle = page.fixedSlots?.find(s => s.element === 'subtitle' && (s.sourcePosition || sourceBody));
      if (subtitle) targets.push({page, subtitle});
    }
    for (const title of page.slots) {
      const component = components.get(title.componentId);
      if (title.sourceLine && component?.bodySection?.title?.id === title.blockId) {
        targets.push({page, title, component});
      }
    }
  }
  const lyricIds = new Set(document.components.flatMap(c => (c.hymnLyrics?.hymns ?? [])
    .flatMap(h => h.sections.flatMap(section => section.lines.map(line => line.id)))));
  if (!targets.length && !bodyBlocks.size && !lyricIds.size) return;
  const measurement = await renderer.measureBulletinLayout(input);
  const overflow = new Map();
  for (const {pageId, slotId} of measurement.overflow) {
    if (!overflow.has(pageId)) overflow.set(pageId, new Set());
    overflow.get(pageId).add(slotId);
  }
  let changed = false;
  for (const {page, subtitle, title, component} of targets) {
    if (!overflow.get(page.pageId)?.has((subtitle ?? title).id)) continue;
    const measured = measurement.pages.find(p => p.pageId === page.pageId);
    if (!measured) continue;
    const slots = new Map(measured.slots.map(s => [s.slotId, s]));
    const fitted = subtitle
      ? fitSubtitle(subtitle, slots.get(subtitle.id), measured.width, measured.height)
      : fitAttribution(page, title, component, slots, measured.width);
    changed ||= fitted;
  }
  for (const measured of measurement.pages) {
    const findings = overflow.get(measured.pageId);
    if (!findings) continue;
    const page = document.layoutManifest.pages.find(p => p.pageId === measured.pageId);
    if (page && lyricIds.size && fitHymnLines(page, measured, findings, lyricIds)) changed = true;
    if (page && findings.size >= 2 && fitSourcePairs(page, measured, findings, bodyBlocks)) changed = true;
  }
  const cover = document.layoutManifest.pages.find(p => p.pageId === document.pages[0]?.id);
  if (cover && overflow.has(cover.pageId) && fitCoverHeadings(cover, overflow.get(cover.pageId))) changed = true;
  if (fitBodyLines(document, measurement, overflow, bodyBlocks)) changed = true;
  if (changed) {
    const submissionJSON = JSON.stringify(submission);
    return {...input, submissionJSON, expectedContentHash: createHash('sha256').update(submissionJSON).digest('hex')};
  }
}
