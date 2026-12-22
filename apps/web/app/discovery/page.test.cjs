const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");

const settle=async()=>{for(let i=0;i<20;i++)await new Promise(setImmediate)};

// The admin's page with the real API client over a fake API, and state that
// keeps what the handlers set. Without a state it is the page as first opened,
// otherwise one whose loading is done.
// State order: settings, sources, runs, suggestions, source, detectUrl, error, notice, running, testing, detecting, saving, loaded.
function page(state,respond){
  const compile=file=>ts.transpileModule(fs.readFileSync(file,"utf8"),{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
  const values=state?{12:true,...state}:{},effects=[],sent=[],client={},exports={};
  vm.runInNewContext(compile(`${__dirname}/../../lib/api.ts`),{exports:client,process:{env:{}},Headers,Error,
    fetch:async(url,options={})=>{
      const request={method:options.method||"GET",path:url.replace(/^.*\/api/,""),body:options.body&&JSON.parse(options.body)};
      sent.push(request);
      const answer=await respond(request);
      return {ok:answer.status<400,status:answer.status,json:async()=>answer.body,headers:{get:()=>null}};
    }});
  let slot=0;
  const react={useEffect:run=>effects.push(run),useState(initial){const i=slot++;if(!(i in values))values[i]=initial;return [values[i],v=>{values[i]=typeof v==="function"?v(values[i]):v}]}};
  vm.runInNewContext(compile(`${__dirname}/page.tsx`),{exports,Error,Set,Date,require(name){
    if(name==="react")return react;
    if(name==="@/lib/api")return client;
    if(name==="@/components/useMe")return {useMe:()=>({admin:true})};
    if(name.startsWith("@/"))return new Proxy({},{get:(_,key)=>key});
    return require(name);
  }});
  const render=()=>{slot=0;return exports.default().type()};
  const all=match=>{const hits=[];(function walk(node){if(Array.isArray(node))return node.forEach(walk);if(!node||typeof node!=="object")return;if(match(node))hits.push(node);walk(node.props?.children)})(render());return hits};
  const button=label=>all(n=>n.type==="button"&&n.props.children===label)[0];
  const form=label=>all(n=>n.type==="form").find(f=>JSON.stringify(f).includes(`"${label}"`)).props.onSubmit({preventDefault(){}});
  return {sent,values,button,form,open:()=>{render();effects.shift()();return settle()},select:()=>all(n=>n.type==="select")[0],requests:()=>sent.map(r=>`${r.method} ${r.path}`)};
}

const settings={enabled:false,interval_minutes:360,auto_prepare:true,min_score:75,max_jobs_per_run:100,version:4};
const source={id:"s-1",provider:"greenhouse",name:"Example",identifier:"example",search_query:"",excluded_search_query:"",active:true,last_error:"board not found",version:4};
const changed="Changed since it was opened; your changes were not saved.";
// Stores the two objects as the API does.
function api(now={}){
  const stored={settings:{...settings},source:{...source},...now};
  return request=>{
    const key=request.path==="/discovery/settings"?"settings":"source";
    if(request.method==="PUT"){
      if(request.body.version!==stored[key].version)return {status:409,body:{error:changed,code:"discovery_changed"}};
      stored[key]={...stored[key],...request.body,version:stored[key].version+1};
      return {status:200,body:stored[key]};
    }
    return {status:200,body:{"/discovery/settings":stored.settings,"/discovery/sources":[stored.source]}[request.path]||[]};
  };
}

test("settings are saved from the version they were opened at, and again from the one answered",async()=>{
  const p=page({0:{...settings,min_score:90}},api());
  await p.form("Save automation");
  assert.equal(p.values[7],"Discovery automation saved.");
  await p.form("Save automation");
  assert.deepEqual(p.sent.map(r=>r.body.version),[4,5]);
  assert.equal(p.values[6],"");
});

test("settings changed elsewhere are refused, shown as they now stand, and then saved",async()=>{
  const p=page({0:{...settings,min_score:90},7:"Discovery automation saved."},api({settings:{...settings,max_jobs_per_run:7,version:5}}));
  await p.form("Save automation");
  assert.deepEqual(p.requests(),["PUT /discovery/settings","GET /discovery/settings"]);
  assert.equal(p.values[6],changed);
  assert.equal(p.values[7],"");
  assert.deepEqual([p.values[0].max_jobs_per_run,p.values[0].min_score,p.values[0].version],[7,75,5]);
  await p.form("Save automation");
  assert.equal(p.values[6],"");
  assert.equal(p.values[7],"Discovery automation saved.");
});

test("a source changed elsewhere is not paused over, and only the list is read again",async()=>{
  const typed={...settings,min_score:90};
  const p=page({0:typed,1:[source]},api({source:{...source,name:"Renamed",version:5}}));
  await p.button("Pause").props.onClick();
  assert.deepEqual(p.requests(),["PUT /discovery/sources/s-1","GET /discovery/sources"]);
  assert.equal(p.values[6],changed);
  assert.equal(p.values[0],typed);
  assert.equal(p.values[1][0].name,"Renamed");
  assert.equal(p.values[1][0].active,true);
  await p.button("Pause").props.onClick();
  assert.equal(p.values[6],"");
  assert.deepEqual([p.values[1][0].name,p.values[1][0].active],["Renamed",false]);
});

test("an edited source keeps its version, also when its provider is changed",async()=>{
  const now={...source,active:false,version:5};
  const p=page({1:[source]},api({source:now}));
  p.button("Edit").props.onClick();
  p.select().props.onChange({target:{value:"lever"}});
  await p.form("Save source");
  assert.equal(p.sent[0].body.version,4);
  assert.equal(p.values[6],changed);
  assert.deepEqual(p.values[1],[now]);
  // What was typed stays in the form.
  assert.deepEqual([p.values[4].id,p.values[4].provider],["s-1","lever"]);
});

test("the edit buttons wait until the page shows the new version",async()=>{
  const answers=api();let release;
  const held=new Promise(resolve=>{release=resolve});
  const p=page({1:[source]},async request=>{if(request.path==="/discovery/runs")await held;return answers(request)});
  const paused=p.button("Pause").props.onClick();
  await settle();
  assert.deepEqual(["Resume","Edit","Save automation"].map(label=>p.button(label).props.disabled),[true,true,true]);
  release();await paused;
  assert.equal(p.values[1][0].version,5);
  assert.deepEqual(["Resume","Edit","Save automation"].map(label=>p.button(label).props.disabled),[false,false,false]);
});

test("another refusal shows its message without reloading",async()=>{
  const p=page({1:[source]},()=>({status:409,body:{error:"That source exists already."}}));
  await p.button("Pause").props.onClick();
  assert.deepEqual(p.requests(),["PUT /discovery/sources/s-1"]);
  assert.equal(p.values[6],"That source exists already.");
  assert.equal(p.button("Pause").props.disabled,false);
});

test("a new source names no version",async()=>{
  const p=page({},()=>({status:200,body:[]}));
  await p.form("Add source");
  assert.equal(p.sent[0].method,"POST");
  assert.equal("version" in p.sent[0].body,false);
});

test("the settings cannot be saved until the stored ones are shown",async()=>{
  for(const failing of [false,true]){
    let release;const held=new Promise(resolve=>{release=resolve}),answers=api();
    const p=page(null,async request=>{
      if(request.path!=="/discovery/suggestions")return answers(request);
      await held;return failing?{status:500,body:{error:"Could not be read."}}:{status:200,body:[]}});
    await p.open();
    const early=p.sent.length;
    assert.equal(p.button("Save automation").props.disabled,true);
    await p.form("Save automation");
    assert.equal(p.sent.length,early);
    release();await settle();
    assert.equal(p.button("Save automation").props.disabled,failing);
    await p.form("Save automation");
    assert.deepEqual(p.sent.slice(early).map(r=>`${r.method} ${r.body.version}`),failing?[]:["PUT 4"]);
    assert.equal(p.values[6],failing?"Could not be read.":"");
  }
});

test("a source paused while the page cannot be read again is shown and resumed from its new version",async()=>{
  const answers=api();
  const p=page({1:[source]},request=>request.path==="/discovery/runs"?{status:500,body:{error:"Could not be read."}}:answers(request));
  await p.button("Pause").props.onClick();
  assert.equal(p.values[6],"Could not be read.");
  await p.button("Resume").props.onClick();
  assert.deepEqual(p.sent.filter(r=>r.method==="PUT").map(r=>[r.body.version,r.body.active]),[[4,false],[5,true]]);
});
