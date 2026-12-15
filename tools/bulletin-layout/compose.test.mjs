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

for (const rendererVersion of ['v12', 'v13']) {
  test(`fits only a diagnosed subtitle within its line-height allowance (${rendererVersion})`, async () => {
    const subtitle = {id:'sub', element:'subtitle', sourcePosition:true,
      box:{x:.2, y:.25, width:.6, height:.03}, style:{fontSize:18, lineHeight:23}};
    const page = {pageId:'second', slots:[], fixedSlots:[subtitle]};
    const document = {pages:[{id:'first'}, {id:page.pageId}], components:[],
      layoutManifest:{rendererVersion, pages:[{pageId:'first', slots:[]}, page]}};

    const location = {pageId:page.pageId, slotId:subtitle.id};
    async function fit({height=24, width=350, overflow=[location], y=201, rows=1}={}) {
      const submissionJSON = JSON.stringify({document});
      const line = {x:120, y, width, height};
      const slot = {slotId:subtitle.id, fragments:[{lines:Array.from({length:rows}, (_, i) => ({...line, y:y+i*23}))}]};
      const measured = {pageId:page.pageId, width:600, height:800, slots:[slot]};
      const result = await composeWithDiagnostics({submissionJSON}, {
        measureBulletinLayout: async () => ({pages:[measured], overflow}),
        composeBulletinLayout: async input => input,
      });
      return JSON.parse(result.submissionJSON).document.layoutManifest.pages[1].fixedSlots[0];
    }
    const fitted = await fit();
    assert.equal(fitted.box.height, 25/800);
    assert.deepEqual({...fitted, box:{...fitted.box, height:subtitle.box.height}}, subtitle);
    for (const options of [{height:26}, {height:20}, {width:361}, {overflow:[]}]) {
      assert.deepEqual(await fit(options), subtitle);
    }
    const twoLines = await fit({height:23, rows:2});
    assert.equal(twoLines.box.height, 47/800);
    assert.deepEqual(twoLines.style, subtitle.style);
    assert.deepEqual(await fit({height:23, rows:3}), subtitle);
    subtitle.box.y=.97;
    assert.deepEqual(await fit({y:777}), subtitle);
    subtitle.sourcePosition=false;
    subtitle.box.y=.25;
    assert.deepEqual(await fit(), subtitle);
    document.components.push({id:'body',bodySection:{blocks:[{id:'paragraph'}]}});
    page.slots.push({id:'row',componentId:'body',blockId:'paragraph',sourceLine:true});
    assert.equal((await fit()).box.height, 25/800);
    page.slots[0].sourceLine=false;
    assert.deepEqual(await fit(), subtitle);
  });
}

test('a diagnosed lyric line can use a two-point gutter only if it is clear', async () => {
  const slot = {id:'line', blockId:'verse', sourceLine:true, box:{x:.1,y:.2,width:.4,height:.03}};
  const page = {pageId:'p', slots:[slot], fixedSlots:[]};
  const document = {pages:[{id:'p'}], components:[{hymnLyrics:{hymns:[{sections:[{lines:[{id:'verse'}]}]}]}}],
    layoutManifest:{rendererVersion:'v13',pages:[page]}};
  const line = {x:60, y:160, width:241.5, height:14};
  async function fit() {
    const result = await composeWithDiagnostics({submissionJSON:JSON.stringify({document})}, {
      measureBulletinLayout:async () => ({pages:[{pageId:'p',width:600,height:800,
        slots:[{slotId:'line', fragments:[{lines:[line]}]}]}],overflow:[{pageId:'p',slotId:'line'}]}),
      composeBulletinLayout:async candidate => candidate,
    });
    return JSON.parse(result.submissionJSON).document.layoutManifest.pages[0].slots[0];
  }
  assert.ok(Math.abs((await fit()).box.width - 241.5/600) < 1e-12);
  page.fixedSlots.push({box:{x:.502, y:.2, width:.2, height:.03}});
  assert.deepEqual(await fit(), slot);
  page.fixedSlots.length = 0;
  line.width = 243;
  assert.deepEqual(await fit(), slot);
});

for (const rendererVersion of ['v12', 'v13']) test(`fits a wrapped ${rendererVersion} paper subtitle and an attributed source line using measured ink`, async () => {
  const box = (x, y, width) => ({x, y, width, height: .02});
  const subtitle = {id:'subtitle', element:'subtitle', sourcePosition:true, box:box(.1,.15,.7), style:{fontSize:20,lineHeight:25}};
  const heading = {id:'title',componentId:'body',blockId:'heading', sourceLine:true,box:box(.15,.3,.2)};
  const separator = {id:'fixed-body-speakerSeparator',element:'speakerSeparator',box:box(.35,.3,.02)};
  const speaker = {id:'name',componentId:'body',blockId:'speaker', sourceLine:true,box:box(.37,.3,.5)};
  const trailing = {id:'tail',componentId:'body',blockId:'tail',sourceLine:true,box:box(.42,.3,.45)};
  const doc = {pages:[{id:'cover',width:600},{id:'p2',width:600}],components:[{id:'body',bodySection:{title:{id:'heading'},subtitle:{id:'tail'},contributors:[{role:'speaker',name:{id:'speaker'}}]}}],layoutManifest:{rendererVersion,pages:[
    {pageId:'cover',slots:[]},{pageId:'p2',slots:[heading,speaker,trailing],fixedSlots:[subtitle,separator]}]}};
  const original=JSON.stringify({document:doc});
  const findings=[subtitle,heading,separator,speaker].map(slot=>({pageId:'p2',slotId:slot.id}));
  const line=(x,y,width)=>({x,y,width,height:16});
  const measured=(slot,lines)=>({slotId:slot.id,box:line(slot.box.x*600,slot.box.y*800,slot.box.width*600),fragments:[{lines}]});
  const measurement={pages:[{pageId:'p2',width:600,slots:[
    measured(subtitle,[line(60,120,400),line(60,145,60),line(60,120,400),line(60,145,60)]),
    measured(heading,[line(90,240,146)]),measured(separator,[line(210,240,12.2)]),measured(speaker,[line(222,240,28)]),measured(trailing,[line(252,240,70)])]}],overflow:findings};
  let calls=0, crampedInput;
  const renderer={measureBulletinLayout:async()=>measurement,composeBulletinLayout:async candidate=>{
    calls++;
    if (candidate.submissionJSON===crampedInput) throw new Error('page_requires_edit',{cause:{findings}});
    const page=JSON.parse(candidate.submissionJSON).document.layoutManifest.pages[1];
    assert.ok(page.fixedSlots[0].style.fontSize>17 && page.fixedSlots[0].style.fontSize<19);
    assert.equal(page.slots[0].box.x,heading.box.x);
    assert.ok((page.slots[2].box.x - page.slots[1].box.x)*600 >= 28.99);
    assert.ok(Math.abs(page.slots[2].box.x + page.slots[2].box.width - .87) < 1e-12);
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

test('fits a mixed-size source pair only when the measured lines share a baseline', async () => {
  // Issue 1730, page 13 has two source boxes of different heights on one row.
  // The right box starts slightly higher. Input order is independent of x and y.
  const slots = [
    {id:'right', box:{x:.341547, y:.124428, width:.620211, height:.018410}},
    {id:'next', box:{x:.114332, y:.147442, width:.847427, height:.016676}},
    {id:'left', box:{x:.114332, y:.126062, width:.847427, height:.016676}},
  ].map(s => ({...s, componentId:'body', blockId:s.id, sourceLine:true}));
  const document = {pages:[{id:'p13'}],
    components:[{id:'body',bodySection:{blocks:slots.map(s => ({id:s.id}))}}],
    layoutManifest:{rendererVersion:'v13',pages:[{pageId:'p13',slots}]}};
  const left = {x:68.063,y:106.125,width:139.957,height:13.5};
  const right = {x:203.32,y:104.754,width:335.883,height:13.5};
  const overflow = ['left','right'].map(slotId => ({pageId:'p13',slotId}));
  const measureBulletinLayout = async () => ({overflow,pages:[{pageId:'p13',width:595.313,height:841.91,slots:[
    {slotId:'left',fragments:[{lines:[left]}]}, {slotId:'right',fragments:[{lines:[right]}]},
  ]}]});
  const compose = (composeBulletinLayout = async candidate => candidate) =>
    composeWithDiagnostics({submissionJSON:JSON.stringify({document})}, {measureBulletinLayout, composeBulletinLayout});
  const fitted = await compose();
  const actual = JSON.parse(fitted.submissionJSON).document.layoutManifest.pages[0].slots;
  assert.deepEqual(actual.slice(1), slots.slice(1));
  assert.ok(Math.abs(actual[0].box.x - slots[0].box.x - 5.7/595.313) < 1e-12);
  assert.equal(actual[0].box.y, slots[0].box.y);
  assert.ok(Math.abs(actual[0].box.x + actual[0].box.width - .961758) < 1e-12);
  // A failed recomposition must still report the original two blockers.
  const attempts = [];
  const rejected = await compose(async candidate => {
    attempts.push(candidate.submissionJSON);
    throw new Error('page_requires_edit', {cause:{findings:overflow}});
  });
  assert.deepEqual(attempts, [fitted.submissionJSON, JSON.stringify({document})]);
  assert.deepEqual(rejected.failure.locations, overflow);
  // A 6.5-point collision can be cleared without moving the run
  // more than half of its 13.5-point height.
  const width = left.width;
  left.width = right.x - left.x + 6.5;
  const tight = JSON.parse((await compose()).submissionJSON).document.layoutManifest.pages[0].slots[0];
  assert.ok(Math.abs(tight.box.x - slots[0].box.x - 6.75/595.313) < 1e-12);
  left.width += .2;
  assert.equal((await compose()).submissionJSON, JSON.stringify({document}));
  left.width = width;
  right.y -= 2;
  assert.equal((await compose()).submissionJSON, JSON.stringify({document}));
  right.y += 2;
  right.height -= 1;
  assert.equal((await compose()).submissionJSON, JSON.stringify({document}));
  right.height += 1;
  slots[0].box.height += .003;
  assert.equal((await compose()).submissionJSON, JSON.stringify({document}));
  slots[0].box.height -= .003;
  slots[1].box.y = .125;
  assert.equal((await compose()).submissionJSON, JSON.stringify({document}));
});

test('recomposes the printed title and subtitle together only on diagnosed cover overflow', async () => {
  const fixedSlots = ['title', 'subtitle', 'visionMission'].map(element =>
    ({id:element, element, sourcePosition:true}));
  const document = {pages:[{id:'cover'}, {id:'body'}],
    components:[{id:'body',bodySection:{blocks:[{id:'text'}]}}],
    layoutManifest:{rendererVersion:'v13',pages:[
      {pageId:'cover',slots:[],fixedSlots}, {pageId:'body',slots:[]}]}};
  // A flowing subtitle can also be obscured by a restored title.
  delete fixedSlots[1].sourcePosition;
  const original = JSON.stringify({document});
  const compose = slotId => composeWithDiagnostics({submissionJSON:original}, {
    measureBulletinLayout: async () => ({overflow:[{pageId:'cover',slotId}],pages:[]}),
    composeBulletinLayout: async candidate => candidate,
  });
  for (const id of ['title','subtitle']) {
    const result = await compose(id);
    const page = JSON.parse(result.submissionJSON).document.layoutManifest.pages[0];
    assert.deepEqual(page.fixedSlots, [{id:'title',element:'title'},
      {id:'subtitle',element:'subtitle'}, fixedSlots[2]]);
    assert.equal(result.expectedContentHash, createHash('sha256').update(result.submissionJSON).digest('hex'));
  }
  assert.equal((await compose('visionMission')).submissionJSON, original);
});

test('fits only diagnosed source rows while preserving page, text and proportional emphasis', async () => {
  const slots = ['line1','line2'].map((id, i) => ({id, blockId:'text', componentId:'body',
    sourceLine:true, box:{x:.1,y:.2 + i*.03,width:.8,height:14/800}}));
  const block = {id:'text',style:{fontSize:14,lineHeight:18},sentences:[
    {spans:[{text:'內文'}, {text:'重點',fontSize:15}]}]};
  const document = {pages:[{id:'cover'}, {id:'p17'}],
    components:[{id:'body',bodySection:{blocks:[block]}}],
    layoutManifest:{rendererVersion:'v13',pages:[
      {pageId:'cover',slots:[]}, {pageId:'p17',slots}]}};
  const lines = [[{x:60,y:160,width:490,height:13.5}, {x:550,y:161.5,width:14,height:12}],
    [{x:60,y:185.5,width:510,height:13.5}]];
  const measureBulletinLayout = async () => ({
    overflow:slots.map(s => ({pageId:'p17',slotId:s.id})),
    pages:[{pageId:'p17',width:600,height:800,slots:slots.map((s,i) =>
      ({slotId:s.id,fragments:[{lines:lines[i]}]}))}]});
  const compose = async () => JSON.parse((await composeWithDiagnostics(
    {submissionJSON:JSON.stringify({document})},
    {measureBulletinLayout, composeBulletinLayout:async candidate => candidate})).submissionJSON).document;
  const expected = structuredClone(document);
  const fitted = expected.components[0].bodySection.blocks[0];
  fitted.style.fontSize *= 478/510;
  fitted.sentences[0].spans[1].fontSize *= 478/510;
  expected.layoutManifest.pages[1].slots[1].box.height = 15.25/800;
  assert.deepEqual(await compose(), expected);
  lines[1][0].y = 184;
  block.style.fontSize = 12;
  assert.deepEqual(await compose(), document);
  block.style.fontSize = 14;
  lines[1][0].width = 570;
  assert.deepEqual(await compose(), document);
  slots[1].sourceLine = false;
  slots[0].sourceLine = false;
  assert.deepEqual(await compose(), document);
});
