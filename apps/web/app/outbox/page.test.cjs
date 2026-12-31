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
      const answer=respond(request);await answer.later;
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
    // Effects do not run here: the account is read, and so is what the application waits for.
    if(name==="@/components/useMe")return {useMe:()=>({email_verified:true})};
    if(name==="@/components/useReview")return {isDone:entry=>["sent","cancelled","sending"].includes(entry.status),
      useReview:entry=>({entry,review:{application_status:"ready",rejected:false,refusals:[],own_answers:[],drafts:{},may_have_arrived:false},current:true,known:true,error:"",retry(){}})};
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

const letter={id:"x-1",target:"cover_letter",field:"",label:"",before:"The letter I read.",text:"Dear team,\n\nI build services.",basis:"Your stored profile.",proposed_by:"agent",status:"pending",version:3,created_at:"2026-01-02T10:00:00Z"};
const reply={...letter,id:"x-2",target:"answer",field:"why",label:"Why us?",before:"",text:"Go, SQL",selections:["Go","SQL"]};
const proposed={...shown,status:"approved",answers:[{field:"why",label:"Why us?",type:"multiselect",required:true,answer:"",source:"unanswered",needs_review:true}],corrections:[letter,reply]};
const open=(entry,respond)=>page({0:[entry],1:entry},respond||(()=>({status:200,body:entry})),["@/components/OutboxCorrections"]);
const row=(p,title="Engineer")=>p.find(n=>n.type==="button"&&n.key!==undefined&&JSON.stringify(n.props.children)?.includes(`"children":"${title}"`));
const named=(p,name)=>p.find(n=>n.type==="button"&&n.props["aria-label"]===name);
const press=async(p,name)=>{const button=named(p,name);assert.ok(button&&!button.props.disabled,name);button.props.onClick();for(let i=0;i<20;i++)await new Promise(setImmediate)};

test("a proposed wording shows exactly, with its source, beside what is sent now",()=>{
  const p=open(proposed);
  assert.ok(p.shows("The letter I read.")&&p.shows(letter.text));
  assert.match(p.text(),/Proposal x-1, by an agent.*Your stored profile\./);
  assert.match(p.text(),/Using it withdraws the approval you gave/);
  assert.match(open({...proposed,corrections:[{...letter,basis:"Verified by JobPilot."}]}).text(),/JobPilot has not checked this against your profile or CV/);
  assert.ok(p.shows("Go")&&p.shows("SQL")&&!p.shows("Go, SQL"));
  assert.doesNotMatch(open({...proposed,status:"ready"}).text(),/withdraws the approval/);
});

test("accepting and declining name the version on screen",async()=>{
  for(const [name,path,said] of [["Use this wording: Cover letter","/outbox/o-1/corrections/x-1/accept",/now carries that wording.*approving again/],["Decline: Why us?","/outbox/o-1/corrections/x-2/decline",/Declined/]]){
    const after={...proposed,status:"ready",version:4,cover_letter:letter.text,corrections:[]};
    const p=open(proposed,request=>({status:200,body:request.method==="POST"?after:[after]}));
    await press(p,name);
    const sent=p.sent.find(request=>request.method==="POST");
    assert.equal(sent.path,path);
    assert.deepEqual({...sent.body},{version:3});
    assert.match(p.values[3],said);
    assert.equal(p.values[1].version,4);
  }
});

test("while a refused application is read again, another can be opened and the old one cannot decide",async()=>{
  const second={...shown,id:"o-2",job:{id:"j-2",title:"Analyst",company:"Example"}},now={...proposed,version:5,corrections:[]};
  const settle=async()=>{for(let i=0;i<20;i++)await new Promise(setImmediate)};
  for(const again of [{status:200,body:now},{status:500,body:{error:"Unavailable."}}]){
    let answer;const waiting={get status(){return again.status},body:again.body,later:new Promise(resolve=>{answer=resolve})};
    let listed;const list={status:200,body:[now,second],later:new Promise(resolve=>{listed=resolve})};
    const p=page({0:[proposed,second],1:proposed},request=>request.method==="POST"?{status:409,body:{error:"This correction is already replaced."}}:request.path==="/outbox"?list:waiting,["@/components/OutboxCorrections"]);
    await press(p,"Use this wording: Cover letter");
    row(p,"Analyst").props.onClick();
    answer();await settle();
    assert.equal(p.values[1].id,"o-2");
    // The list is still on its way.
    row(p).props.onClick();
    assert.ok(named(p,"Use this wording: Cover letter").props.disabled);
    row(p,"Analyst").props.onClick();listed();await settle();
    assert.equal(p.values[1].id,"o-2");
    row(p).props.onClick();
    assert.equal(p.values[1].version,5);
  }
});

test("a decision on an application that changed shows it as it is now",async()=>{
  const now={...proposed,version:5,cover_letter:"Another letter.",corrections:[]};
  const p=open(proposed,request=>request.method==="POST"?{status:409,body:{error:"This application changed since you read it, so nothing was changed. Read it again.",code:"outbox_changed"}}:{status:200,body:request.path==="/outbox"?[now]:now});
  await press(p,"Use this wording: Cover letter");
  assert.match(p.values[2],/nothing was changed/);
  assert.ok(p.shows("Another letter.")&&!p.shows(letter.text));
  const failed=open(proposed,()=>({status:500,body:{error:"Unavailable."}}));
  await press(failed,"Use this wording: Cover letter");
  assert.equal(failed.values[2],"Unavailable.");
  assert.ok(!named(failed,"Use this wording: Cover letter"),"a decision about what could not be read again");
  // It is still listed and can be opened, for the approval it may have.
  row(failed).props.onClick();
  assert.ok(failed.shows(letter.text)&&!named(failed,"Decline: Cover letter"),"it is offered again from the list");
  assert.equal(failed.find(n=>n.type==="Empty"),undefined,"it says nothing is queued");
  assert.match(failed.text(),/could not be read again.*Reload the page/);
  // A second one that cannot be read either leaves the first as it was, until it is read.
  const second={...proposed,id:"o-2",job:{id:"j-2",title:"Analyst",company:"Example"}};let works=false;
  const two=page({0:[proposed,second],1:proposed},request=>works?{status:200,body:request.path==="/outbox"?[now,{...second}]:{...now,status:"cancelled"}}:{status:500,body:{error:"Unavailable."}},["@/components/OutboxCorrections"]);
  await press(two,"Use this wording: Cover letter");
  row(two,"Analyst").props.onClick();
  await press(two,"Decline: Cover letter");
  for(const title of ["Engineer","Analyst","Engineer"]){
    row(two,title).props.onClick();
    assert.ok(two.shows(letter.text)&&!named(two,"Use this wording: Cover letter"),`${title} offers a decision`);
    assert.match(two.text(),/could not be read again/,title);
  }
  works=true;await two.click("Remove");
  for(const title of ["Engineer","Analyst"]){row(two,title).props.onClick();assert.doesNotMatch(two.text(),/could not be read again/,title)}
  assert.ok(named(two,"Use this wording: Cover letter"),"one that was read again takes no decision");
  // Only one of the two reads has to work.
  for(const works of ["/outbox","/outbox/o-1"]){
    const half=open(proposed,request=>request.method==="POST"?{status:409,body:{error:"This correction is already replaced."}}:request.path===works?{status:200,body:works==="/outbox"?[now]:now}:{status:500,body:{error:"Unavailable."}});
    await press(half,"Use this wording: Cover letter");
    assert.deepEqual([half.values[0][0].version,half.values[1].version],[5,5],works);
    assert.doesNotMatch(half.text(),/could not be read again/);
  }
  // Replaced in another tab, which leaves the version as it was.
  const other={...proposed,corrections:[{...letter,status:"replaced"},{...letter,id:"x-9",text:"A newer proposal."}]};
  const late=open(proposed,request=>request.method==="POST"?{status:409,body:{error:"This correction is already replaced."}}:{status:200,body:request.path==="/outbox"?[other]:other});
  await press(late,"Use this wording: Cover letter");
  assert.match(late.values[2],/already replaced/);
  assert.equal(late.values[1].corrections[1].id,"x-9");
  await press(late,"Decline: Cover letter");
  assert.equal(late.sent.filter(request=>request.method==="POST")[1].path,"/outbox/o-1/corrections/x-9/decline");
});

test("voluntary personal questions are listed as left to the user",()=>{
  const p=open({...proposed,form:{skipped:["Gender","Disability status"]}});
  assert.match(p.text(),/Left blank for you.*Gender.*Disability status/s);
  assert.doesNotMatch(open({...proposed,form:{skipped:null}}).text(),/Left blank for you/);
});

test("an accepted wording can be taken back, and a sent application offers no decision",async()=>{
  const used={...proposed,status:"ready",corrections:[{...letter,status:"accepted",accepted_at:"2026-01-03T10:00:00Z",decided_at:"2026-01-03T10:00:00Z"},{...letter,id:"x-00",status:"replaced",text:"One used before.",accepted_at:"2026-01-02T12:00:00Z"},{...letter,id:"x-0",status:"declined",text:"An earlier try."}]};
  const p=open(used,request=>({status:200,body:request.method==="POST"?used:[used]}));
  assert.match(p.text(),/You accepted this on .*no longer used.*One used before\./s);
  assert.match(p.text(),/Earlier proposals.*You declined this.*An earlier try\./s);
  await press(p,"Stop using it: Cover letter");
  assert.equal(p.sent.find(request=>request.method==="POST").path,"/outbox/o-1/corrections/x-1/decline");
  assert.match(p.values[3],/Prepare this application again/);
  for(const status of ["sending","sent","failed","cancelled"]){
    const over=open({...proposed,status});
    assert.ok(over.shows(letter.text),status);
    assert.match(over.text(),/JobPilot has not checked this against your profile or CV/,status);
    assert.ok(!named(over,"Use this wording: Cover letter")&&!named(over,"Decline: Cover letter"),status);
  }
});

test("an application handed back is the user's to finish, unless the posting was already applied to",()=>{
  const failed={...shown,status:"failed",application_id:"a-1",job:{...shown.job,apply_url:"https://jobs.example.test/1"},error:"The form changed."};
  const show=entry=>page({0:[entry],1:entry},()=>({status:200,body:[]}));
  const mine=show(failed);
  assert.match(mine.text(),/Back with you/);
  assert.ok(mine.button("I applied"));assert.ok(mine.shows("Open the employer's form"));
  const why="JobPilot already tried to send an application to this same posting. It may have arrived, so JobPilot does not apply again.";
  for(const error of [failed.error,why,"The employer's form has a CAPTCHA. Open the form and send it yourself."]){
    const held=show({...failed,error,earlier_application:why});
    assert.equal(held.text().split(why).length,2,error);if(error!==why)assert.ok(!held.text().includes(error),error);
    assert.match(held.text(),/Not applying again: nothing is left to do here/);
    assert.doesNotMatch(held.text(),/Back with you|You applied|already applied/i);
    assert.equal(held.button("I applied"),undefined);assert.ok(!held.shows("Open the employer's form"));
  }
});
