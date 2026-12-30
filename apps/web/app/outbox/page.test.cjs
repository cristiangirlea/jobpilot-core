const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");

// The page with the real API client over a fake fetch, and state that keeps
// what the handlers set: enough to run an approval to its end.
// State order in the page: items, open, error, notice, busy, sending.
function page(state,respond,real=[]){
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
    if(real.includes(name)){const shown={};vm.runInNewContext(compile(`${__dirname}/../../${name.slice(2)}.tsx`),{exports:shown,require});return shown}
    if(name.startsWith("@/"))return new Proxy({},{get:(_,key)=>key});
    return require(name);
  }});
  // Function components defined in the page are called, so their markup is searched too.
  const find=(tree,match)=>{let hit;(function walk(node){if(hit)return;if(Array.isArray(node))return node.forEach(walk);if(!node||typeof node!=="object")return;if(match(node))return void(hit=node);if(typeof node.type==="function"&&node.type.name!=="")return walk(node.type(node.props));walk(node.props?.children)})(tree);return hit};
  const render=()=>{slot=0;return exports.default()};
  const button=label=>find(render(),n=>n.type==="button"&&n.props.children===label);
  const text=node=>node===null||node===undefined||typeof node==="boolean"?"":typeof node!=="object"?String(node):Array.isArray(node)?node.map(text).join(" ")
    :typeof node.type==="function"?text(node.type(node.props)):text(node.props?.children);
  return {
    text:()=>text(render()),button,find:match=>find(render(),match),
    // As in a browser: only an option that is there can be picked, and only an enabled button pressed.
    pick:value=>{const select=find(render(),n=>n.type==="select");assert.ok(find(select,n=>n.type==="option"&&n.props.value===value),`no option ${value}`);select.props.onChange({target:{value}})},
    click:async label=>{const pressed=button(label);assert.ok(pressed&&!pressed.props.disabled,`${label} cannot be pressed`);pressed.props.onClick();for(let i=0;i<20;i++)await new Promise(setImmediate)},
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

const cv=(id,extra)=>({id,filename:"cv.pdf",kind:"tailored",approved:true,fingerprint:`${id}-0123456789`,...extra});
const first=cv("aaaaaaaa",{label:"Backend CV",role_family:"backend"}),second=cv("bbbbbbbb",{label:"Data CV",role_family:"data",approved:false});
const carrying={...shown,status:"approved",approved_at:"2026-01-01T00:00:00Z",cv_document_id:first.id,cv_decision:"reused",cv:first};

test("the review names the exact CV, and choosing another names the version shown",async()=>{
  const chosen={...carrying,status:"needs_review",approved_at:undefined,cv_document_id:second.id,cv_decision:"chosen",cv:second,version:4};
  const p=page({0:[carrying],1:carrying},request=>({status:200,body:request.path==="/cv"?[first,second]:request.method==="POST"?chosen:[chosen]}));
  assert.match(p.text(),/A tailored CV kept from before · cv\.pdf · version aaaaaaaa/);
  await p.click("Choose CV");
  assert.match(p.text(),/Backend CV · version aaaaaaaa · backend · approved/);
  assert.match(p.text(),/Data CV · version bbbbbbbb · data · not approved/);
  p.pick(second.id);
  assert.equal(p.sent.length,1,"looking through the list changes nothing");
  await p.click("Use this CV");
  assert.equal(`${p.sent[1].method} ${p.sent[1].path}`,"POST /outbox/o-1/cv");
  assert.deepEqual({...p.sent[1].body},{cv_document_id:second.id,version:3});
  assert.match(p.text(),/The CV you chose · cv\.pdf · version bbbbbbbb/);
  assert.match(p.values[3],/^CV chosen\./);
});

test("each earlier application offers its own CV, while the application waits",async()=>{
  const earlier=(id,cv)=>({id,employer:"Example",title:id,status:"applied",relation:"same_role",in_window:true,cv:{document_id:cv.id,filename:cv.filename,fingerprint:cv.fingerprint,state:"available"}});
  const reviewed={...carrying,job:{...carrying.job,application_history:{entries:[earlier("app-1",first),earlier("app-2",second),earlier("app-3",second)]}}};
  const buttons=p=>{const all=[];p.find(n=>{if(n.type==="button"&&n.props.children==="Use this CV")all.push(n);return false});return all};
  for(const [at,cv,id] of [[0,first,"app-1"],[1,second,"app-2"],[2,second,"app-3"]]){
    const p=page({0:[reviewed],1:reviewed},request=>({status:200,body:request.method==="POST"?{...reviewed,cv_document_id:cv.id,cv_decision:"chosen",version:4}:[reviewed]}),["@/components/ApplicationHistory"]);
    assert.equal(buttons(p).length,3);
    assert.ok(buttons(p).every(b=>!b.props.disabled));
    buttons(p)[at].props.onClick();
    for(let i=0;i<20;i++)await new Promise(setImmediate);
    assert.equal(`${p.sent[0].method} ${p.sent[0].path}`,"POST /outbox/o-1/cv");
    assert.deepEqual({...p.sent[0].body},{cv_document_id:cv.id,version:3,earlier_application:id});
    assert.equal(buttons(p).length,cv===first?2:1,"the chosen one is not offered again");
  }
  for(const status of ["sending","sent","cancelled","failed"]){
    const over=page({0:[{...carrying,status}],1:{...carrying,status}},()=>({status:200,body:[]}));
    assert.equal(over.find(n=>n.type==="ApplicationHistory").props.reuse,undefined,status);
  }
});

test("the CV already attached can be confirmed as the choice",async()=>{
  const p=page({0:[carrying],1:carrying},request=>({status:200,body:request.path==="/cv"?[first,second]:request.method==="POST"?{...carrying,cv_decision:"chosen"}:[carrying]}));
  await p.click("Choose CV");
  await p.click("Use this CV");
  assert.deepEqual({...p.sent[1].body},{cv_document_id:first.id,version:3});
});

test("a choice refused because the application changed shows it as it is now",async()=>{
  const refused="This application changed since you opened it, so its CV was not changed. Check it as it is now.";
  const p=page({0:[carrying],1:carrying},request=>request.method==="POST"?{status:409,body:{error:refused,code:"outbox_changed"}}
    :{status:200,body:request.path==="/cv"?[first,second]:request.path==="/outbox"?[now]:now});
  await p.click("Choose CV");p.pick(second.id);await p.click("Use this CV");
  assert.equal(p.values[2],refused);
  assert.equal(p.values[1].version,4);
});

test("an application whose CV is gone offers one, and nothing is sent until one is picked",async()=>{
  const bare={...shown,status:"needs_review",cv_decision:"reused"};
  const p=page({0:[bare],1:bare},()=>({status:200,body:[first]}));
  assert.match(p.text(),/No CV is attached\./);
  await p.click("Choose CV");
  assert.equal(p.button("Use this CV").props.disabled,true);
  p.pick(first.id);
  assert.equal(p.button("Use this CV").props.disabled,false);
});

test("a list of CVs that cannot be read says so and keeps the CV",async()=>{
  const p=page({0:[carrying],1:carrying},()=>({status:500,body:{error:"Internal server error"}}));
  await p.click("Choose CV");
  assert.ok(p.button("Choose CV"));
  assert.equal(p.button("Use this CV"),undefined);
  assert.ok(Object.values(p.values).includes("Internal server error"));
});

test("a sent application shows the file it was sent with, also once deleted, and offers no change",()=>{
  const sent_cv={document_id:first.id,filename:"sent.pdf",fingerprint:"cccccccc11"};
  for(const [entry,words] of [[{...carrying,status:"sent",sent_cv},/Sent with sent\.pdf · version cccccccc(?! · since)/],[{...shown,status:"sent",sent_cv},/Sent with sent\.pdf · version cccccccc · since deleted/]]){
    const p=page({0:[entry],1:entry},()=>({status:200,body:[]}));
    assert.match(p.text(),words);
    assert.equal(p.button("Choose CV"),undefined);
  }
  for(const status of ["sending","failed","cancelled"])
    assert.equal(page({0:[carrying],1:{...carrying,status}},()=>({status:200,body:[]})).button("Choose CV"),undefined,status);
});

test("an application sent through a form that took no CV says so and names none",()=>{
  const entry={...carrying,status:"sent",cv:{...first,alignment:0.4},sent_cv:{document_id:"",filename:"",fingerprint:""}};
  const shows=page({0:[entry],1:entry},()=>({status:200,body:[]})).text();
  assert.match(shows,/Sent without a CV: the employer's form did not ask for one\./);
  assert.doesNotMatch(shows,/cv\.pdf|version|Covers|Preview/);
});

test("every stored CV can be chosen: the attached one is always there, older ones are a hundred away",async()=>{
  const many=Array.from({length:100},(_,i)=>cv(`c${i}`,{label:`CV ${i}`})),oldest=cv("oldest00",{label:"The oldest"});
  const entry={...carrying,status:"ready",cv_document_id:oldest.id,cv:oldest};
  const p=page({0:[entry],1:entry},request=>({status:200,body:request.path==="/cv"?many:request.path==="/cv?offset=100"?[many[99],oldest]:request.method==="POST"?entry:[entry]}));
  await p.click("Choose CV");
  assert.equal(p.text().match(/The oldest · version/g).length,1);
  assert.equal(p.button("Use this CV").props.disabled,false);
  await p.click("Show older CVs");
  assert.equal(p.text().match(/The oldest · version/g).length,1);
  assert.equal(p.text().match(/CV 99 · version/g).length,1);
  assert.equal(p.button("Show older CVs"),undefined);
  await p.click("Use this CV");
  assert.deepEqual({...p.sent.find(request=>request.method==="POST").body},{cv_document_id:oldest.id,version:3});
});

test("older CVs that cannot be read leave the list as it is",async()=>{
  const many=Array.from({length:100},(_,i)=>cv(`c${i}`,{label:`CV ${i}`}));
  const p=page({0:[carrying],1:carrying},request=>request.path==="/cv"?{status:200,body:many}:{status:500,body:{error:"Internal server error"}});
  await p.click("Choose CV");await p.click("Show older CVs");
  assert.match(p.text(),/CV 99 · version/);
  assert.ok(p.button("Show older CVs"));
  assert.ok(Object.values(p.values).includes("Internal server error"));
});

test("coverage is said of the job it was measured on, which the entry does not know",()=>{
  for(const cv_decision of ["generated","chosen","reused"]){
    const entry={...carrying,cv_decision,cv:{...first,alignment:0.4}};
    assert.match(page({0:[entry],1:entry},()=>({status:200,body:[]})).text().replace(/\s+/g," "),/Covers 40 ?% of the technologies of the job it was written for\./,cv_decision);
  }
});

test("a CV from further down the list can be chosen",async()=>{
  const many=Array.from({length:100},(_,i)=>cv(`c${i}`,{label:`CV ${i}`})),older=cv("older000",{label:"An older one"});
  const p=page({0:[carrying],1:carrying},request=>({status:200,body:request.path==="/cv"?many:request.path==="/cv?offset=100"?[older]:request.method==="POST"?carrying:[carrying]}));
  await p.click("Choose CV");
  assert.doesNotMatch(p.text(),/An older one/);
  await p.click("Show older CVs");p.pick(older.id);await p.click("Use this CV");
  assert.deepEqual({...p.sent.find(request=>request.method==="POST").body},{cv_document_id:older.id,version:3});
});

test("each selection of a multi-select answer is shown on its own",()=>{
  const answer={field:"languages",label:"Languages",type:"multiselect",required:true,answer:"English, fluent, Romanian",source:"profile",needs_review:false};
  const listed={...shown,answers:[{...answer,selections:["English, fluent","Romanian"]}]};
  const p=page({0:[listed],1:listed},()=>({status:200,body:[]}));
  assert.ok(p.shows("English, fluent")&&p.shows("Romanian")&&!p.shows(answer.answer));
  const text={...shown,answers:[answer]};
  assert.ok(page({0:[text],1:text},()=>({status:200,body:[]})).shows(answer.answer));
});

test("applying by hand shows on the timeline at once",async()=>{
  const failed={...shown,status:"failed",application_id:"app-1"};
  const p=page({0:[failed],1:failed},()=>({status:200,body:{id:"app-1",status:"applied"}}));
  const version=()=>p.find(n=>n.type==="Timeline").props.version;
  const before=version();
  await p.click("I applied");
  assert.equal(p.values[3],"Recorded as applied.");
  assert.notEqual(version(),before);
});
