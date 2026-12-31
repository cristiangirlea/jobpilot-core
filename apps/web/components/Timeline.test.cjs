const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");
const {renderToStaticMarkup}=require("react-dom/server");

// mount runs the component once over what it holds, and a fake API client.
function mount(shown={id:""},api=async()=>({events:[],total:0}),props={applicationId:"app-1",version:"1"},apiAs){
  const effects=[],sets=[],exports={};
  const code=ts.transpileModule(fs.readFileSync(`${__dirname}/Timeline.tsx`,"utf8"),{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
  vm.runInNewContext(code,{exports,Date,Error,Array,require(name){
    if(name==="react")return {useState:()=>[shown,value=>sets.push(value)],useEffect:(run,deps)=>effects.push({run,deps})};
    if(name==="@/lib/api")return {api,apiAs};
    if(name==="next/link")return {default:"a"};
    if(name==="@/components/UI")return {ErrorMessage:({message})=>message||null};
    return require(name);
  }});
  return {html:renderToStaticMarkup(exports.Timeline(props)),effects,sets};
}
const settle=()=>new Promise(resolve=>setImmediate(resolve));
const event=over=>({id:"e-1",kind:"approved",occurred_at:"2026-05-01T10:00:00Z",recorded_at:"2026-05-01T10:00:00Z",actor:"user",certainty:"recorded",summary:"Approved for sending",...over});
const show=(events,total=events.length)=>mount({id:"app-1",events:{events,total}}).html;

test("events keep the server's order, and one without a date stands apart",()=>{
  const html=show([event({id:"u",occurred_at:"",actor:"external",certainty:"reported",summary:"Undated import"}),event({}),event({id:"e-2",summary:"Sent later"})]);
  assert.ok(html.indexOf("Approved for sending")<html.indexOf("Sent later"));
  assert.ok(html.indexOf("Date not known")<html.indexOf("Undated import")&&html.indexOf("Sent later")<html.indexOf("Date not known"));
  assert.doesNotMatch(html,/Invalid Date/);
  assert.doesNotMatch(show([event({})]),/Date not known/);
});

test("an unconfirmed attempt never looks like a sent application",()=>{
  const labels={attempted:"Attempt",accepted:"Accepted by the form",unconfirmed:"Not confirmed",failed:"Not sent",reported:"Reported"};
  for(const [certainty,label] of Object.entries(labels)){
    const html=show([event({certainty})]);
    for(const other of Object.values(labels))assert.equal(html.includes(`>${other}<`),other===label,`${certainty}: ${other}`);
  }
  assert.match(show([event({certainty:"unconfirmed"})]),/border-amber-500/);
});

test("an imported event names the kind of its evidence, its own date and when it was recorded",()=>{
  const html=show([event({actor:"external",certainty:"reported",occurred_at:"2026-04-02",summary:"Rejected",evidence_kind:"user_confirmation"})]);
  assert.match(html,/2026-04-02 · recorded /);
  assert.match(html,/Evidence: user confirmation\. The imported record holds the rest\./);
  assert.doesNotMatch(html,/<a |<button/);
  assert.match(show([event({actor:"external",evidence_kind:"rejection"})]),/Evidence: rejection\. The imported/);
});

test("the CV is named by its version and opens",()=>{
  assert.match(show([event({cv:{document_id:"cv-1",fingerprint:"0123456789abcdef"}})]),/href="\/cv\?open=cv-1">CV version 01234567</);
});

test("a shortened timeline says so, and an empty one too",()=>{
  assert.match(show([event({})],60),/The newest 1 of 60 events\./);
  assert.doesNotMatch(show([event({})]),/The newest/);
  assert.match(show([]),/Nothing is recorded yet\./);
});

test("it loads the application's timeline, and again when the version shown changes",async()=>{
  const calls=[],answer={events:[event({})],total:1};
  const view=mount({id:""},async path=>{calls.push(path);return answer});
  assert.match(view.html,/Loading…/);
  assert.deepEqual(Array.from(view.effects[0].deps),["app-1","1"]);
  view.effects[0].run();await settle();
  assert.deepEqual(calls,["/applications/app-1/timeline?limit=50"]);
  assert.equal(view.sets[0].events,answer);
});

test("a failed load says why, and nothing of another application is shown",async()=>{
  const view=mount({id:"app-0",events:{events:[event({summary:"Of another application"})],total:1}},async()=>{throw new Error("The timeline is unavailable.")});
  assert.doesNotMatch(view.html,/Of another application/);
  view.effects[0].run();await settle();
  assert.equal(view.sets[0].error,"The timeline is unavailable.");
  assert.match(mount({id:"app-1",error:"The timeline is unavailable."}).html,/The timeline is unavailable\./);
});

test("an answer without events is a failure of the timeline, not of the page",async()=>{
  for(const answer of [null,{},{events:[null],total:1},{events:[{id:"e-1"}],total:1}]){
    const view=mount({id:""},async()=>answer);
    view.effects[0].run();await settle();
    assert.equal(view.sets[0].error,"The timeline could not be read.");
  }
});

test("an answer that comes after the page moved on is dropped",async()=>{
  const view=mount();
  view.effects[0].run()();await settle();
  assert.deepEqual(view.sets,[]);
});

test("an event about a proposed wording names the proposal, and an agent without saying how it signed in",()=>{
  const html=show([event({actor:"agent",kind:"wording_proposed",correction_id:"0123456789abcdef"}),event({id:"e-2",kind:"wording_accepted",correction_id:"fedcba9876543210"})]);
  assert.match(html,/An assistant · .*Proposal 01234567.*Proposal fedcba98/);
  assert.doesNotMatch(html,/token/);
});

test("a page that names its session gets the timeline of that session only",async()=>{
  const asked=[],of=(session,shown={id:""})=>mount(shown,async()=>{throw new Error("asked without a session")},{applicationId:"app-1",version:"1",session},async(...args)=>{asked.push(args);return {events:[event({})],total:1}});
  const view=of("one");
  view.effects[0].run();await settle();
  assert.deepEqual(asked,[["one","/applications/app-1/timeline?limit=50"]]);
  const got=view.sets[0];
  assert.match(of("one",got).html,/Approved for sending/);
  // Another session asks again, and shows nothing of the first one's meanwhile.
  assert.doesNotMatch(of("two",got).html,/Approved for sending/);
  assert.notDeepEqual(Array.from(of("two").effects[0].deps),Array.from(view.effects[0].deps));
});
