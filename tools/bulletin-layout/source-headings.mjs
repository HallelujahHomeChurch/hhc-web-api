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

// Measure source-positioned V12 headings before the expensive full compose.
export async function fitMeasuredSourceHeadings(input, renderer) {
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
  if (!targets.length) return;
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
  if (changed) {
    const submissionJSON = JSON.stringify(submission);
    return {...input, submissionJSON, expectedContentHash: createHash('sha256').update(submissionJSON).digest('hex')};
  }
}
