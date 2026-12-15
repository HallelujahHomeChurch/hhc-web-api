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

function fitSubtitle(slot, measured, pageWidth) {
  const widths = lineWidths(measured);
  if (widths.length < 2) return false;
  const available = slot.box.width * pageWidth;
  const required = widths.reduce((sum, width) => sum + width, 0);
  // Allow one point for rounding and retain a readable source heading.
  const ratio = (available - 1) / required;
  if (!(ratio >= .8 && ratio < 1 && slot.style.fontSize * ratio >= 12)) return false;
  slot.style.fontSize *= ratio;
  slot.style.lineHeight *= ratio;
  return true;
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
    const shift = overlap + 1;
    const room = (right.box.x + right.box.width) * measured.width - second.right;
    if (!(overlap > 0 && shift <= first.height / 2 && room >= shift + 1)) continue;
    right.box.x += shift / measured.width;
    right.box.width -= shift / measured.width;
    changed = true;
  }
  return changed;
}

// Fit diagnosed source-positioned runs before full composition and validation.
export async function fitMeasuredSourceLayout(input, renderer) {
  const submission = JSON.parse(input.submissionJSON);
  const {document} = submission;
  if (!['v12', 'v13'].includes(document.layoutManifest.rendererVersion)) return;
  const components = new Map(document.components.map(c => [c.id, c]));
  const targets = [];
  for (const page of document.layoutManifest.pages) {
    if (page.pageId === document.pages[1]?.id) {
      const subtitle = page.fixedSlots?.find(s => s.element === 'subtitle' && s.sourcePosition);
      if (subtitle) targets.push({page, subtitle});
    }
    for (const title of page.slots) {
      const component = components.get(title.componentId);
      if (title.sourceLine && component?.bodySection?.title?.id === title.blockId) {
        targets.push({page, title, component});
      }
    }
  }
  const bodyBlocks = new Set(document.components.flatMap(c => (c.bodySection?.blocks ?? []).map(b => b.id)));
  if (!targets.length && !bodyBlocks.size) return;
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
      ? fitSubtitle(subtitle, slots.get(subtitle.id), measured.width)
      : fitAttribution(page, title, component, slots, measured.width);
    changed ||= fitted;
  }
  for (const measured of measurement.pages) {
    const findings = overflow.get(measured.pageId);
    if (!findings || findings.size < 2) continue;
    const page = document.layoutManifest.pages.find(p => p.pageId === measured.pageId);
    if (page && fitSourcePairs(page, measured, findings, bodyBlocks)) changed = true;
  }
  if (changed) {
    const submissionJSON = JSON.stringify(submission);
    return {...input, submissionJSON, expectedContentHash: createHash('sha256').update(submissionJSON).digest('hex')};
  }
}
