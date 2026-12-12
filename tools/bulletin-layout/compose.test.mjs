import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {test} from 'node:test';
import {composeWithDiagnostics} from './compose.mjs';

const input = {expectedContentHash: 'a'.repeat(64), submissionJSON: JSON.stringify({document: {layoutManifest: {rendererArtifactSha256: 'b'.repeat(64)}}})};
test('preserves successful immutable composer output', async () => {
  const result = {submissionJSON: 'unchanged', measurement: {}};
  assert.equal(await composeWithDiagnostics(input, {composeBulletinLayout: async () => result}), result);
});
test('returns only bounded identity and source locations for editable layout failures', async () => {
  const result = await composeWithDiagnostics(input, {composeBulletinLayout: async () => {throw new Error('page_requires_edit', {cause: {pageId: 'p2', slotId: 'title-slot', privateText: 'never export'}})}});
  assert.deepEqual(result, {failure: {contentHash: input.expectedContentHash, rendererArtifactSha256: 'b'.repeat(64), locations: [{pageId: 'p2', slotId: 'title-slot'}]}});
});
test('uses measured overflow locations when composition has no specific cause', async () => {
  const result = await composeWithDiagnostics(input, {composeBulletinLayout: async () => {throw new Error('page_requires_edit')}, measureBulletinLayout: async () => ({overflow: [{pageId: 'p3', slotId: 'paragraph', text: 'never export'}]})});
  assert.deepEqual(result.failure.locations, [{pageId: 'p3', slotId: 'paragraph'}]);
});
test('locates inherited page-only body failures and cover failures without inventing a block', async () => {
  const body = {composeBulletinLayout: async () => {throw new Error('page_requires_edit', {cause: {pageId:'p2', bottom:999}})}, measureBulletinLayout: async () => ({overflow:[{pageId:'p2',slotId:'body'}]})};
  assert.deepEqual((await composeWithDiagnostics(input, body)).failure.locations,[{pageId:'p2',slotId:'body'}]);
  body.measureBulletinLayout=async()=>({overflow:[]});
  assert.deepEqual((await composeWithDiagnostics(input, body)).failure.locations,[{pageId:'p2'}]);
  const coverInput={...input,submissionJSON:JSON.stringify({document:{layoutManifest:{rendererArtifactSha256:'b'.repeat(64),pages:[{pageId:'p1'}]}}})};
  assert.deepEqual((await composeWithDiagnostics(coverInput,{composeBulletinLayout:async()=>{throw new Error('cover_requires_edit')},measureBulletinLayout:async()=>({overflow:[]})})).failure.locations,[{pageId:'p1'}]);
});
test('never diagnoses tampering, unknown failures, invalid IDs or empty evidence as an editable problem', async () => {
  for (const error of [new Error('stale_content'), new Error('private path'), new Error('page_requires_edit', {cause: {pageId: '../private', slotId: 'a'}})]) {
    await assert.rejects(composeWithDiagnostics(input, {composeBulletinLayout: async () => {throw error}}));
  }
  await assert.rejects(composeWithDiagnostics(input, {composeBulletinLayout: async () => {throw new Error('page_requires_edit')}, measureBulletinLayout: async () => ({overflow: []})}));
});

test('preserves actionable evidence across repeated measurements of the same block', async () => {
  const overflow = Array.from({length: 80}, () => ({pageId: 'p2', slotId: 'body'}));
  const renderer = {
    composeBulletinLayout: async () => { throw new Error('page_requires_edit'); },
    measureBulletinLayout: async () => ({overflow}),
  };
  assert.deepEqual((await composeWithDiagnostics(input, renderer)).failure.locations, [overflow[0]]);
  overflow.forEach((location, i) => { location.slotId = 'block-' + i; });
  await assert.rejects(composeWithDiagnostics(input, renderer), /page_requires_edit/);
});

for (const rendererVersion of ['v12', 'v13']) test(`fits a wrapped ${rendererVersion} paper subtitle and an attributed source line using measured ink`, async () => {
  const box = (x, y, width) => ({x, y, width, height: .02});
  const subtitle = {id:'subtitle', element:'subtitle', sourcePosition:true, box:box(.1,.15,.7), style:{fontSize:20,lineHeight:25}};
  const heading = {id:'title',componentId:'body',blockId:'heading', sourceLine:true,box:box(.15,.3,.2)};
  const separator = {id:'fixed-body-speakerSeparator',element:'speakerSeparator',box:box(.35,.3,.02)};
  const speaker = {id:'name',componentId:'body',blockId:'speaker', sourceLine:true,box:box(.37,.3,.5)};
  const doc = {pages:[{id:'cover',width:600},{id:'p2',width:600}],components:[{id:'body',bodySection:{title:{id:'heading'},contributors:[{role:'speaker',name:{id:'speaker'}}]}}],layoutManifest:{rendererVersion,pages:[
    {pageId:'cover',slots:[]},{pageId:'p2',slots:[heading,speaker],fixedSlots:[subtitle,separator]}]}};
  const original=JSON.stringify({document:doc});
  const findings=[subtitle,heading,separator,speaker].map(slot=>({pageId:'p2',slotId:slot.id}));
  const line=(x,y,width)=>({x,y,width,height:16});
  const measured=(slot,lines)=>({slotId:slot.id,box:line(slot.box.x*600,slot.box.y*800,slot.box.width*600),fragments:[{lines}]});
  const measurement={pages:[{pageId:'p2',width:600,slots:[
    measured(subtitle,[line(60,120,400),line(60,145,60),line(60,120,400),line(60,145,60)]),
    measured(heading,[line(90,240,146)]),measured(separator,[line(210,240,12.2)]),measured(speaker,[line(222,240,28)])]}],overflow:findings};
  let calls=0, crampedInput;
  const renderer={measureBulletinLayout:async()=>measurement,composeBulletinLayout:async candidate=>{
    calls++;
    if (candidate.submissionJSON===crampedInput) throw new Error('page_requires_edit',{cause:{findings}});
    const page=JSON.parse(candidate.submissionJSON).document.layoutManifest.pages[1];
    assert.ok(page.fixedSlots[0].style.fontSize>17 && page.fixedSlots[0].style.fontSize<19);
    assert.equal(page.slots[0].box.x,heading.box.x);
    assert.ok(page.slots[0].box.width*600>=146);
    assert.ok(page.fixedSlots[1].box.x>=heading.box.x+146/600);
    assert.ok((page.slots[1].box.x-page.fixedSlots[1].box.x)*600 >= 13.19);
    assert.equal(candidate.expectedContentHash,createHash('sha256').update(candidate.submissionJSON).digest('hex'));
    return {measurement:{overflow:[]}};
  }};
  assert.deepEqual(await composeWithDiagnostics({submissionJSON:original},renderer),{measurement:{overflow:[]}});
  assert.equal(calls,1);
  const attempted=[];
  const rejectsFit={...renderer,composeBulletinLayout:async candidate=>{
    attempted.push(candidate.submissionJSON);
    if (candidate.submissionJSON!==original) throw new Error('page_requires_edit');
    return {original:true};
  }};
  assert.deepEqual(await composeWithDiagnostics({submissionJSON:original},rejectsFit),{original:true});
  assert.equal(attempted.length,2);
  assert.notEqual(attempted[0],original);
  assert.equal(attempted[1],original);
  speaker.box.width=.055;
  subtitle.sourcePosition=false;
  calls=0;
  crampedInput=JSON.stringify({document:doc});
  const cramped=await composeWithDiagnostics({submissionJSON:crampedInput},renderer);
  assert.deepEqual(cramped.failure.locations,findings);
  assert.equal(calls,1);
});

for (const [rendererVersion, contentLocale] of [['v12','zh-Hant'], ['v13','zh-Hans']]) {
  test(`fits only measured same-row body collisions in ${rendererVersion} ${contentLocale}`, async () => {
    const slots = ['left', 'right'].map((id, i) => ({
      id, componentId: 'body', blockId: id, sourceLine: true,
      box: {x: i ? .5 : .2, y: .3, width: i ? .4 : .5, height: .02},
    }));
    const page = {pageId:'page', slots};
    const document = {contentLocale, pages:[{id:'page'}],
      components:[{id:'body',bodySection:{blocks:slots.map(s => ({id:s.id}))}}],
      layoutManifest:{rendererVersion,pages:[page]}};
    const lines = [[{x:120,y:240,width:181.3,height:16}],[{x:300,y:240,width:100,height:16}]];
    const measurement = {pages:[{pageId:'page',width:600,slots:slots.map((s,i) => ({
      slotId:s.id,fragments:[{lines:lines[i]}],
    }))}], overflow:slots.map(s => ({pageId:'page',slotId:s.id}))};
    const compose = () => composeWithDiagnostics({submissionJSON:JSON.stringify({document})}, {
      measureBulletinLayout:async () => measurement, composeBulletinLayout:async candidate => candidate,
    });
    const fitted = await compose();
    const expected = structuredClone(document);
    expected.layoutManifest.pages[0].slots[1].box.x += 2.3/600;
    expected.layoutManifest.pages[0].slots[1].box.width -= 2.3/600;
    const actual = JSON.parse(fitted.submissionJSON).document;
    const box = actual.layoutManifest.pages[0].slots[1].box;
    assert.ok(Math.abs(box.x - expected.layoutManifest.pages[0].slots[1].box.x) < 1e-12);
    assert.ok(Math.abs(box.x + box.width - .9) < 1e-12);
    expected.layoutManifest.pages[0].slots[1].box = box;
    assert.deepEqual(actual, expected);
    assert.equal(fitted.expectedContentHash, createHash('sha256').update(fitted.submissionJSON).digest('hex'));
    for (const [x, width] of [[290,100], [300,240], [302,100]]) {
      // Excessive overlap, insufficient room, and already fitting.
      lines[1][0].x = x;
      lines[1][0].width = width;
      assert.equal((await compose()).submissionJSON, JSON.stringify({document}));
    }
    lines[1][0] = {x:300,y:243,width:100,height:16};
    assert.equal((await compose()).submissionJSON, JSON.stringify({document}));
  });
}
