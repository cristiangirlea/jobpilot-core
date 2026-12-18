const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");

// The page with the real API client over a fake fetch, and state that keeps
// what the handlers set: enough to run an approval to its end.
// State order in the page: items, open, error, notice, busy, sending.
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
  vm.runInNewContext(compile(`${__dirname}/page.tsx`),{exports,JSON,Promise,Object,Error,Math,Date,require(name){
    if(name==="react")return react;
    if(name==="@/lib/api")return client;
    if(name==="@/components/useMe")return {useMe:()=>null};
    if(name.startsWith("@/"))return new Proxy({},{get:(_,key)=>key});
    return require(name);
  }});
  // Function components defined in the page are called, so their markup is searched too.
  const find=(tree,match)=>{let hit;(function walk(node){if(hit)return;if(Array.isArray(node))return node.forEach(walk);if(!node||typeof node!=="object")return;if(match(node))return void(hit=node);if(typeof node.type==="function"&&node.type.name!=="")return walk(node.type(node.props));walk(node.props?.children)})(tree);return hit};
  const render=()=>{slot=0;return exports.default()};
  const button=label=>find(render(),n=>n.type==="button"&&n.props.children===label);
  return {
    click:async label=>{button(label).props.onClick();for(let i=0;i<20;i++)await new Promise(setImmediate)},
    shows:text=>!!find(render(),n=>n.props?.children===text),
    sent,values};
}

const shown={id:"o-1",job_id:"j-1",status:"ready",channel:"ats_form",ats_provider:"greenhouse",cover_letter:"The letter I read.",cover_letter_source:"template",answers:[],blockers:[],notices:[],needs_review:0,version:3,job:{id:"j-1",title:"Engineer",company:"Example"}};
const now={...shown,cover_letter:"Another letter.",version:4};
const changed="This application was prepared again since you opened it, so this did not approve it. Check it as it is now.";

test("approving names the version the page shows",async()=>{
  const p=page({0:[shown],1:shown},request=>({status:200,body:request.method==="POST"?{...shown,status:"approved"}:[shown]}));
  await p.click("Approve");
  assert.equal(`${p.sent[0].method} ${p.sent[0].path}`,"POST /outbox/o-1/approve");
  assert.deepEqual({...p.sent[0].body},{version:3});
  assert.equal(p.values[2],"");
  assert.match(p.values[3],/^Approved\./);
});

test("an approval refused because it was prepared again shows the new content, unapproved",async()=>{
  const p=page({0:[shown],1:shown},request=>request.method==="POST"?{status:409,body:{error:changed,code:"outbox_changed"}}
    :{status:200,body:request.path==="/outbox"?[now]:now});
  await p.click("Approve");
  assert.deepEqual(p.sent.map(r=>`${r.method} ${r.path}`),["POST /outbox/o-1/approve","GET /outbox/o-1","GET /outbox"]);
  assert.equal(p.values[2],changed);
  assert.equal(p.values[3],"");
  assert.ok(p.shows("Another letter.")&&!p.shows("The letter I read."));
  await p.click("Approve");
  assert.deepEqual({...p.sent[3].body},{version:4});
});

test("when the new content cannot be read, the old one is not left open to approve",async()=>{
  const p=page({0:[shown],1:shown},request=>request.method==="POST"?{status:409,body:{error:changed,code:"outbox_changed"}}
    :{status:request.path==="/outbox"?200:404,body:request.path==="/outbox"?[]:{error:"Not found"}});
  await p.click("Approve");
  assert.equal(p.values[1],null);
  assert.equal(p.values[2],changed);
});

test("any other refusal keeps what is open and says why",async()=>{
  const p=page({0:[shown],1:shown},()=>({status:409,body:{error:"This posting has closed."}}));
  await p.click("Approve");
  assert.equal(p.sent.length,1);
  assert.equal(p.values[1],shown);
  assert.equal(p.values[2],"This posting has closed.");
});

test("removing needs no version",async()=>{
  const p=page({0:[shown],1:shown},request=>({status:200,body:request.method==="POST"?{...shown,status:"cancelled"}:[shown]}));
  await p.click("Remove");
  assert.equal(p.sent[0].path,"/outbox/o-1/cancel");
  assert.deepEqual({...p.sent[0].body},{});
});
