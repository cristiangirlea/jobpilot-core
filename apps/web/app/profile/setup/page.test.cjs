const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");

// The page with the real API client over a fake fetch, and state that keeps
// what the handlers set: enough to run a save to its end.
// State order in the page: profile, error, saved, loading, loaded.
function page(state,respond){
  const compile=file=>ts.transpileModule(fs.readFileSync(file,"utf8"),{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
  const values={3:false,...state},sent=[];
  const client={};
  vm.runInNewContext(compile(`${__dirname}/../../../lib/api.ts`),{exports:client,process:{env:{}},Headers,Error,Object,JSON,Number,
    fetch:async(url,options={})=>{
      sent.push({method:options.method||"GET",path:url.replace(/^.*\/api/,""),body:options.body&&JSON.parse(options.body)});
      const answer=respond(values);
      return {ok:answer.status<400,status:answer.status,json:async()=>answer.body,headers:{get:()=>null}};
    }});
  let slot=0;
  const effects=[];
  const react={
    useState:initial=>{const i=slot++;if(!(i in values))values[i]=initial;return [values[i],v=>{values[i]=typeof v==="function"?v(values[i]):v}];},
    useEffect:fn=>{effects.push(fn)},
  };
  const exports={};
  vm.runInNewContext(compile(`${__dirname}/page.tsx`),{exports,JSON,Promise,Object,Error,require(name){
    if(name==="react")return react;
    if(name==="@/lib/api")return client;
    if(name.startsWith("@/"))return new Proxy({},{get:(_,key)=>key});
    return require(name);
  }});
  // Each call renders the page afresh from the state the handlers left.
  const render=()=>{slot=0;effects.length=0;return exports.default()};
  const find=(tree,match)=>{let hit;(function walk(node){if(hit)return;if(Array.isArray(node))return node.forEach(walk);if(!node||typeof node!=="object")return;if(match(node))return void(hit=node);walk(node.props?.children)})(tree);return hit};
  return {
    submit:()=>find(render(),n=>n.type==="form").props.onSubmit({preventDefault(){}}),
    // Runs the page's load as the browser would on first render.
    load:async()=>{render();effects.forEach(fn=>fn());for(let i=0;i<10;i++)await new Promise(setImmediate)},
    sent,values};
}

const loaded={name:"Ana Example",given_name:"Ana",family_name:"Example",email:"ana@example.test",phone:"",location:"",linkedin:"",github:"",portfolio:"",current_title:"Backend Engineer",desired_titles:["Backend Engineer"],seniority:"senior",seniorities:["senior"],years_experience:5,certifications:[],languages:["English"],salary_expectation:0,rate_expectation:0,currency:"EUR",work_preference:[],preferred_countries:[],preferred_timezones:[],work_authorization:"",notice_period:"",industry_preferences:[],summary:"Builds payment services.",experiences:[{id:"1",company:"Example Co",title:"Engineer"}],skills:[{id:"2",name:"Go"}],projects:[]};
const ok=body=>()=>({status:200,body});

test("a save sends only the fields changed since the page loaded",async()=>{
  const p=page({0:{...loaded,summary:"Builds data platforms."},4:loaded},ok(loaded));
  await p.submit();
  assert.deepEqual(p.sent,[{method:"PUT",path:"/profile",body:{summary:"Builds data platforms."}}]);
});

test("a changed seniority choice is sent as the list alone",async()=>{
  const p=page({0:{...loaded,seniorities:["senior","lead"]},4:loaded},ok(loaded));
  await p.submit();
  assert.deepEqual(p.sent[0].body,{seniorities:["senior","lead"]});
});

test("a save with nothing changed sends an empty body",async()=>{
  const p=page({0:loaded,4:loaded},ok(loaded));
  await p.submit();
  assert.deepEqual(p.sent[0].body,{});
});

test("after a save the form shows the saved profile and keeps what was typed meanwhile",async()=>{
  // The server holds a name a CV import saved; the user edits the phone while the save is on its way.
  const p=page({0:{...loaded,summary:"Builds data platforms."},4:loaded},values=>{
    values[0]={...values[0],phone:"+40 700 000 000"};
    return {status:200,body:{...loaded,name:"Ana Imported",summary:"Builds data platforms."}};
  });
  await p.submit();
  assert.equal(p.values[0].name,"Ana Imported");
  assert.equal(p.values[0].summary,"Builds data platforms.");
  assert.equal(p.values[0].phone,"+40 700 000 000");
  assert.equal(p.values[4].name,"Ana Imported");
  assert.equal(p.values[4].phone,"");
  assert.equal(p.values[2],"Profile saved. Existing jobs were re-scored with your selected seniority levels.");
});

test("the profile the page loads is what later saves are measured against",async()=>{
  const p=page({3:true},values=>({status:200,body:loaded}));
  await p.load();
  assert.equal(p.values[3],false);
  p.values[0]={...p.values[0],summary:"Builds data platforms."};
  await p.submit();
  assert.deepEqual(p.sent.map(s=>[s.method,s.body]),[["GET",undefined],["PUT",{summary:"Builds data platforms."}]]);
});

test("a save the API kept but could not re-score is not sent again by the next save",async()=>{
  const notRescored={status:500,body:{error:"The change was saved, but your matches may not be re-scored. Save your profile again to re-score them.",code:"not_rescored"}};
  const p=page({0:{...loaded,summary:"Builds data platforms."},4:loaded},()=>notRescored);
  await p.submit();
  assert.equal(p.values[1],notRescored.body.error);
  await p.submit();
  assert.deepEqual(p.sent.map(s=>s.body),[{summary:"Builds data platforms."},{}]);
});

test("a refused save keeps the edits and shows the API's words",async()=>{
  const edited={...loaded,email:"not an address"};
  const p=page({0:edited,4:loaded},()=>({status:422,body:{error:"Profile email is invalid."}}));
  await p.submit();
  assert.equal(p.values[1],"Profile email is invalid.");
  assert.deepEqual(p.values[0],edited);
  assert.deepEqual(p.values[4],loaded);
});
