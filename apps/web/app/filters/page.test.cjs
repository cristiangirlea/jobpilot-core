const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");

// The page with the real API client over a fake fetch, and state that keeps
// what the handlers set: enough to run a save to its end.
// State order in the page: items, form, error, saved, profile.
function page(state,respond){
  const compile=file=>ts.transpileModule(fs.readFileSync(file,"utf8"),{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
  const values={...state},sent=[];
  const client={};
  vm.runInNewContext(compile(`${__dirname}/../../lib/api.ts`),{exports:client,process:{env:{}},Headers,Error,Object,JSON,Number,
    fetch:async(url,options={})=>{
      const request={method:options.method||"GET",path:url.replace(/^.*\/api/,""),body:options.body&&JSON.parse(options.body)};
      sent.push(request);
      const answer=respond(request);
      return {ok:answer.status<400,status:answer.status,json:async()=>answer.body,headers:{get:()=>null}};
    }});
  let slot=0;
  const react={
    useState:initial=>{const i=slot++;if(!(i in values))values[i]=initial;return [values[i],v=>{values[i]=typeof v==="function"?v(values[i]):v}];},
    useEffect:()=>{},
  };
  const exports={};
  vm.runInNewContext(compile(`${__dirname}/page.tsx`),{exports,JSON,Promise,Object,Error,window:{scrollTo(){}},require(name){
    if(name==="react")return react;
    if(name==="@/lib/api")return client;
    if(name.startsWith("@/"))return new Proxy({},{get:(_,key)=>key});
    return require(name);
  }});
  const render=()=>{slot=0;return exports.default()};
  const find=(tree,match)=>{let hit;(function walk(node){if(hit)return;if(Array.isArray(node))return node.forEach(walk);if(!node||typeof node!=="object")return;if(match(node))return void(hit=node);walk(node.props?.children)})(tree);return hit};
  return {
    submit:async()=>{await find(render(),n=>n.type==="form").props.onSubmit({preventDefault(){}});for(let i=0;i<10;i++)await new Promise(setImmediate)},
    sent,values};
}

const stored={id:"f-1",name:"Main",active:true,included_titles:[],excluded_title_words:[],locations:["Lisbon"],remote_types:["remote"],min_salary:0,currency:"EUR",employment_types:[],excluded_industries:[],required_skills:[],included_technologies:[],excluded_technologies:["PHP"],max_age_days:30,reject_eligibility_requirements:false,reject_unlisted_languages:false,history_mode:"warn",history_lookback:"all",history_since:"",version:4};
const changed="This filter was changed since it was opened; your changes were not saved. Open it again to see the change.";

test("a save of an opened preset sends the version it was opened at",async()=>{
  const p=page({0:[stored],1:{...stored,locations:["Porto"]}},()=>({status:200,body:stored}));
  await p.submit();
  assert.equal(p.sent[0].method,"PUT");
  assert.equal(p.sent[0].path,"/filters/f-1");
  assert.equal(p.sent[0].body.version,4);
  assert.deepEqual(p.sent[0].body.locations,["Porto"]);
});

test("a save refused because the preset changed says so and lists it as it now stands",async()=>{
  const now={...stored,excluded_technologies:["PHP","Perl"],version:5};
  const p=page({0:[stored],1:{...stored,locations:["Porto"]}},request=>request.method==="PUT"
    ?{status:409,body:{error:changed,code:"filter_changed"}}
    :{status:200,body:[now]});
  await p.submit();
  assert.deepEqual(p.sent.map(r=>`${r.method} ${r.path}`),["PUT /filters/f-1","GET /filters"]);
  assert.equal(p.values[2],changed);
  assert.deepEqual(p.values[0],[now]);
  // The edits stay in the form, so nothing typed is lost.
  assert.deepEqual(p.values[1].locations,["Porto"]);
  assert.equal(p.values[3],"");
});

test("another refusal shows its message without reloading",async()=>{
  const p=page({0:[stored],1:{...stored,name:""}},()=>({status:422,body:{error:"Filter name is required and numeric limits cannot be negative."}}));
  await p.submit();
  assert.deepEqual(p.sent.map(r=>`${r.method} ${r.path}`),["PUT /filters/f-1"]);
  assert.equal(p.values[2],"Filter name is required and numeric limits cannot be negative.");
});

test("a preset listed without a version, as an older API lists it, is saved without one",async()=>{
  const {version,...unversioned}=stored;
  const p=page({0:[unversioned],1:{...unversioned,locations:["Porto"]}},()=>({status:200,body:unversioned}));
  await p.submit();
  assert.equal("version" in p.sent[0].body,false);
});
