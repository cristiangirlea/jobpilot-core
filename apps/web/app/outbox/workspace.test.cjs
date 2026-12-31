const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");
const {mount,answer,settle}=require("../mount.cjs");

const job={id:"j-1",title:"Engineer",company:"Example Works",location:"Remote",description:"Build things."};
const cv={id:"c-1",kind:"base",filename:"ana.md",fingerprint:"abcdef1234567890",approved:true};
const question=(field,label,extra)=>({field,label,type:"textarea",required:true,answer:"",source:"unanswered",needs_review:true,...extra});
const entry=(id,status,extra)=>({id,job_id:"j-1",application_id:`ap-${id}`,status,channel:"ats_form",ats_provider:"greenhouse",cover_letter:"Dear team.",cover_letter_source:"template",
  cv_document_id:"c-1",cv,answers:[],blockers:[],notices:[],needs_review:0,version:1,job,...extra});
const why=question("why","Why this company?"),blocked=`A required question has no answer: "Why this company?"`;
const asking=entry("a","needs_review",{answers:[why],blockers:[blocked]});

// The server's review of an entry, as GET /outbox/{id} adds it and no other answer does.
const review=extra=>({application_status:"ready",rejected:false,refusals:[],own_answers:[],drafts:{},may_have_arrived:false,...extra});
const down=()=>answer(500,{error:"Unavailable."});

// The outbox over a server whose answers the test gives, by request. record is
// what the user recorded of each application, reviews what else it says of one.
async function outbox(list,{on={},search="",record={},reviews={},me={}}={}){
  const server={list,on,record,reviews},bodies=[];
  const page=mount("app/outbox/page.tsx",(request,body)=>{
    if(body)bodies.push([request,JSON.parse(body)]);
    if(server.on[request])return server.on[request](server);
    if(request==="GET /outbox")return answer(200,[...server.list]);
    const one=/^GET \/outbox\/(.+)$/.exec(request);
    if(one){const found=server.list.find(x=>x.id===one[1]);return found?answer(200,{...found,review:review({application_status:server.record[found.application_id]??"ready",...server.reviews[found.id]})}):answer(404,{error:"Not found."})}
    if(/\/timeline/.test(request))return answer(200,{events:[],total:0});
    return answer(200,request==="GET /health"?{sending:true}:request==="GET /me"?{admin:true,email_verified:true,...me}:[]);
  },{search});
  const render=async()=>(await page.run()).replace(/\s+/g," ");
  let text=await render();
  const button=label=>page.find(n=>n.type==="button"&&(n.props["aria-label"]===label||[].concat(n.props.children).filter(x=>["string","number"].includes(typeof x)).join("")===label));
  const part=name=>page.find(n=>n.props?.role==="tabpanel"&&n.props.id===`part-${name}`);
  const o={page,server,bodies,button,part,
    text:()=>text,shown:()=>["job","cv","letter","questions","activity"].filter(x=>part(x)&&!part(x).props.hidden),
    open:async id=>{page.find(n=>n.type==="button"&&n.key===id).props.onClick();text=await render();return text},
    press:async label=>{const b=button(label);assert.ok(b,`no button ${label}`);assert.ok(!b.props.disabled,`${label} cannot be pressed`);b.props.onClick();await settle();text=await render();return text},
    type:async(match,value)=>{page.find(match).props.onChange({target:{value}});text=await render();return text},
    tab:async name=>{page.find(n=>n.props?.role==="tab"&&n.props.id===`tab-${name}`).props.onClick();text=await render();return text}};
  return o;
}
const area=n=>n.type==="textarea";
const approvals=o=>o.page.sent.filter(x=>/^POST .*\/(approve|accept)$/.test(x));

test("the job, the CV, what is left and the next step stay in view in every section",async()=>{
  const o=await outbox([entry("a","needs_review",{answers:[why,question("pay","Expected pay?")],cv:{...cv,approved:false},
    blockers:["The CV is a draft. Read it and approve it.",blocked,`A required question has no answer: "Expected pay?"`]})]);
  await o.open("a");
  assert.deepEqual(o.shown(),["job"]);
  for(const name of ["cv","letter","questions","activity","job"]){
    await o.tab(name);
    assert.deepEqual(o.shown(),[name]);
    const head=o.page.find(n=>/lg:sticky/.test(n.props?.className??""));
    assert.ok(head,"the head is gone");
    assert.match(o.text(),/Engineer +Example Works/);
    assert.match(o.text(),/CV: +ana\.md · version abcdef12, not approved · 3 to fix/);
    assert.match(o.text(),/Next: +read the CV and approve it\./);
    assert.ok(o.button("Approve").props.disabled);
  }
  await o.press("Go to the CV");
  assert.deepEqual(o.shown(),["cv"]);
});

test("the sections are tabs the keyboard moves through",async()=>{
  const o=await outbox([entry("a","ready")]);
  await o.open("a");
  const focused=[],children=[0,1,2,3,4].map(i=>({focus:()=>focused.push(i)}));
  const key=async name=>{let kept=true;const tab=o.page.find(n=>n.props?.role==="tab"&&n.props["aria-selected"]);
    tab.props.onKeyDown({key:name,preventDefault(){kept=false},currentTarget:{parentElement:{children}}});await o.page.run();return kept};
  for(const [name,to] of [["ArrowRight","cv"],["ArrowLeft","job"],["ArrowLeft","activity"],["ArrowRight","job"],["End","activity"],["Home","job"]]){
    assert.equal(await key(name),false);
    assert.deepEqual(o.shown(),[to],name);
  }
  assert.deepEqual(focused,[1,0,4,0,4,0]);
  assert.equal(await key("Tab"),true,"Tab leaves the list");
  assert.equal(o.page.find(n=>n.props?.role==="tab"&&n.props.id==="tab-cv").props.tabIndex,-1);
});

test("an answer typed in one section is still there after looking at another",async()=>{
  const o=await outbox([asking]);
  await o.open("a");await o.press("Go to the questions");
  await o.press("Write an answer: Why this company?");
  await o.type(area,"I use its tools.");
  await o.tab("job");await o.tab("questions");
  assert.equal(o.page.find(area).props.value,"I use its tools.");
});

test("a proposed answer waits for its own decision: nothing is approved or sent",async()=>{
  const proposed={...asking,corrections:[{id:"x-1",target:"answer",field:"why",label:why.label,before:"",text:"I use its tools.",basis:"I wrote this myself.",proposed_by:"user",status:"pending",version:1,created_at:"2026-01-01T00:00:00Z"}]};
  const o=await outbox([asking],{on:{"POST /outbox/a/corrections":s=>{s.list=[proposed];return answer(201,proposed)}}});
  await o.open("a");await o.press("Write an answer: Why this company?");
  assert.ok(o.button("Propose for this application").props.disabled,"an empty answer");
  await o.type(area,"  I use its tools. ");
  await o.press("Propose for this application");
  assert.deepEqual(o.bodies,[["POST /outbox/a/corrections",{version:1,field:"why",answer:"I use its tools.",basis:"I wrote this myself."}]]);
  assert.match(o.text(),/Proposed wording, not used yet/);
  assert.match(o.text(),/1 to fix/);
  assert.ok(o.button("Approve").props.disabled);
  assert.deepEqual(approvals(o),[]);
  // A second thought takes the place of the first.
  await o.press("Write an answer: Why this company?");await o.type(area,"Another reason.");await o.press("Propose for this application");
  assert.equal(o.bodies[1][1].replaces,"x-1");
});

test("a save conflict shows the application as it is now and keeps what was typed",async()=>{
  const now={...asking,version:2,cover_letter:"A newer letter."},message="This application changed since you read it.";
  const o=await outbox([asking],{on:{"POST /outbox/a/corrections":s=>{s.list=[now];return answer(409,{error:message,code:"outbox_changed"})}}});
  await o.open("a");await o.press("Write an answer: Why this company?");await o.type(area,"I use its tools.");
  await o.press("Propose for this application");
  assert.ok(o.text().includes(message)&&o.text().includes("A newer letter."));
  assert.equal(o.page.find(area).props.value,"I use its tools.");
  o.server.on={"POST /outbox/a/corrections":()=>answer(201,now)};
  await o.press("Propose for this application");
  assert.equal(o.bodies[1][1].version,2);
  assert.ok(!o.text().includes(message));
});

test("a failed save says so beside the answer and keeps it, also when nothing can be read",async()=>{
  const o=await outbox([asking]);
  await o.open("a");await o.press("Write an answer: Why this company?");await o.type(area,"I use its tools.");
  o.server.on={"POST /outbox/a/corrections":down,"POST /answers":down,"GET /outbox/a":down,"GET /outbox":down};
  for(const label of ["Propose for this application","Save to my answers"]){
    await o.press(label);
    assert.ok(o.page.find(n=>n.props?.role==="alert"&&n.props.children==="Unavailable."),label);
    assert.equal(o.page.find(area).props.value,"I use its tools.");
    // What is shown may be out of date by then: it says so, and can be asked for again.
    assert.match(o.text(),/What is left to do could not be read, so nothing can be approved: +Unavailable\./);
    assert.ok(o.button("Approve").props.disabled&&o.button("Try again"));
    assert.doesNotMatch(o.text(),/Proposed\.|Saved to your answers/);
  }
});

test("a saved answer is approved by a step of its own, and used once the application is prepared again",async()=>{
  const ready=entry("a","ready",{version:2,answers:[{...why,answer:"I use its tools.",source:"bank",needs_review:false}]});
  const o=await outbox([asking],{on:{"POST /answers":()=>answer(201,{id:"b-1",approved:false,updated_at:read}),"PATCH /answers/b-1":()=>answer(200,{id:"b-1",approved:true}),
    "POST /jobs/j-1/compose":s=>{s.list=[ready];const {job:_,...composed}=ready;return answer(201,composed)}}});
  await o.open("a");await o.press("Write an answer: Why this company?");await o.type(area,"I use its tools.");
  assert.match(await o.press("Save to my answers"),/Saved to your answers for this job, not approved/);
  assert.deepEqual(o.bodies,[["POST /answers",{question_text:"Why this company?",answer:"I use its tools.",approved:false,scope:"job",job_id:"j-1"}]]);
  assert.match(await o.press("Approve this answer: Why this company?"),/Approved\. Prepare this application again/);
  assert.deepEqual(o.bodies[1],["PATCH /answers/b-1",{approved:true,updated_at:read}]);
  assert.ok(o.button("Approve").props.disabled,"the application does not carry it yet");
  await o.press("Prepare again");
  assert.match(o.text(),/nothing to fix/);
  assert.ok(!o.button("Approve").props.disabled);
  assert.deepEqual(approvals(o),[]);
  // One stored again elsewhere since is not approved, and nothing here puts it back.
  const changed="This answer changed since you read it, so nothing was approved. Check it as it is now.";
  const late=await outbox([asking],{on:{"POST /answers":()=>answer(201,{id:"b-1",updated_at:read}),"PATCH /answers/b-1":()=>answer(409,{error:changed})}});
  await late.open("a");await late.press("Write an answer: Why this company?");await late.type(area,"I use its tools.");await late.press("Save to my answers");
  assert.ok((await late.press("Approve this answer: Why this company?")).includes(changed));
  assert.doesNotMatch(late.text(),/Approved\. Prepare/);
  // Other words are another answer.
  const p=await outbox([asking],{on:{"POST /answers":()=>answer(201,{id:"b-1"})}});
  await p.open("a");await p.press("Write an answer: Why this company?");await p.type(area,"One.");await p.press("Save to my answers");await p.type(area,"Two.");
  assert.equal(p.button("Approve this answer: Why this company?"),undefined);
});

const read="2026-01-01T00:00:00.123456Z",waits={state:"waiting",updated_at:read};
const words="Because of its product.",draft=question("why","Why this company?",{answer:words,source:"ai",entry_id:"b-7"});
const unread=`A required question carries a drafted answer you have not approved: "Why this company?". Approve it in the answer bank first.`;

test("a required answer drafted for the user holds the approval back until it is reviewed",async()=>{
  const o=await outbox([entry("a","ready",{answers:[draft]})],{reviews:{a:{refusals:[unread],drafts:{why:waits}}},
    on:{"PATCH /answers/b-7":s=>{s.reviews={a:{drafts:{why:{...waits,state:"approved"}}}};return answer(200,{id:"b-7"})}}});
  assert.match(await o.open("a"),/1 to fix/);
  assert.match(o.text(),/Next: +settle the answers listed below\./);
  assert.ok(o.text().includes(unread));
  assert.ok(o.button("Approve").props.disabled);
  await o.press("Approve the draft: Why this company?");
  // The draft as it was read, and never its wording: another one stored since is refused.
  assert.deepEqual(o.bodies,[["PATCH /answers/b-7",{approved:true,updated_at:read,outbox:{id:"a",version:1,field:"why"}}]]);
  // The application carries these words already, so it is not prepared again.
  assert.match(o.text(),/Approved, as this application carries it\./);
  assert.match(o.text(),/nothing to fix/);
  assert.ok(!o.button("Approve").props.disabled&&!o.button("Prepare again")&&!o.button("Approve the draft: Why this company?"));
  assert.deepEqual(approvals(o),[]);
});

test("a draft is approved only while it still says what the page shows",async()=>{
  const changed="This answer changed since you read it, so nothing was approved. Check it as it is now.";
  const o=await outbox([entry("a","ready",{answers:[draft]})],{reviews:{a:{drafts:{why:waits}}},
    on:{"PATCH /answers/b-7":s=>{s.reviews={a:{drafts:{why:{state:"changed",updated_at:"2026-01-02T00:00:00Z"}}}};return answer(409,{error:changed})}}});
  await o.open("a");await o.press("Approve the draft: Why this company?");
  assert.ok(o.text().includes(changed));
  assert.match(o.text(),/says something else by now\. Prepare this application again/);
  assert.equal(o.button("Approve the draft: Why this company?"),undefined);
  // Refused for an application that changed, which is then shown as it is now, also when the question is gone.
  const moved="This application changed since you read it, so nothing was approved. Check it as it is now.";
  for(const now of [entry("a","ready",{version:2,answers:[{...draft,answer:"Now with other words."}]}),entry("a","ready",{version:2,answers:[]})]){
    const p=await outbox([entry("a","ready",{answers:[draft]})],{reviews:{a:{drafts:{why:waits}}},on:{"PATCH /answers/b-7":s=>{s.list=[now];return answer(409,{error:moved,code:"outbox_changed"})}}});
    await p.open("a");
    await p.press("Approve the draft: Why this company?");
    assert.ok(p.text().includes(moved));
    assert.equal(p.page.sent.filter(x=>x==="GET /outbox").length,2,"the list is read again too");
    assert.ok(!p.text().includes(words));
    assert.equal(p.text().includes("Now with other words."),now.answers.length>0);
  }
  // What was typed for another question stays when the application cannot be read again, and nothing is approved until it is.
  const two=[draft,question("pay","Expected pay?")],now=entry("a","ready",{version:2,answers:[{...draft,answer:"Now with other words."},two[1]]});
  for(const listed of [true,false]){
    const p=await outbox([entry("a","ready",{answers:two})],{reviews:{a:{drafts:{why:waits}}}});
    await p.open("a");await p.press("Write an answer: Expected pay?");await p.type(area,"About the usual.");
    p.server.on={"PATCH /answers/b-7":()=>answer(409,{error:moved,code:"outbox_changed"}),"GET /outbox/a":down,...(listed?{}:{"GET /outbox":down})};p.server.list=[now];
    await p.press("Approve the draft: Why this company?");
    assert.ok(p.text().includes(moved));
    assert.equal(p.page.find(area).props.value,"About the usual.");
    assert.ok(p.button("Approve").props.disabled);
    assert.ok(!p.button("Approve the draft: Why this company?")||p.button("Approve the draft: Why this company?").props.disabled);
    p.server.on={};await p.press("Try again");
    assert.ok(p.text().includes("Now with other words."));
    assert.equal(p.page.find(area).props.value,"About the usual.");
  }
  // Nor is it offered where how it stands is not known.
  for(const on of [{},{"GET /outbox/a":down}]){
    const p=await outbox([entry("a","ready",{answers:[draft]})],{on});
    await p.open("a");
    assert.equal(p.button("Approve the draft: Why this company?"),undefined);
  }
});

test("everything the server would refuse an approval for is said, and holds it back",async()=>{
  const refusals=[`The answer to "Why?" is approved for another job only.`,`The saved answer to "How?" was deleted or is no longer approved in the answer bank.`];
  const o=await outbox([entry("a","needs_review",{blockers:[blocked],answers:[why]})],{reviews:{a:{refusals}}});
  assert.match(await o.open("a"),/3 to fix/);
  for(const text of [blocked,...refusals])assert.ok(o.text().includes(text),text);
  assert.ok(o.button("Approve").props.disabled);
});

test("what is approved is the application as it was read, not as the list had it",async()=>{
  // Prepared again elsewhere since the list was read.
  const now=entry("a","ready",{version:2,cover_letter:"A newer letter."}),refusal=`The answer to "Why?" is approved for another job only.`;
  for(const refusals of [[refusal],[]]){
    const o=await outbox([entry("a","ready")]);
    o.server.on={"GET /outbox/a":()=>answer(200,{...now,review:review({refusals})}),"POST /outbox/a/approve":()=>answer(200,{...now,status:"approved"})};
    await o.open("a");
    assert.ok(o.text().includes("A newer letter."));
    assert.equal(o.text().includes(refusal),refusals.length>0);
    assert.equal(!!o.button("Approve").props.disabled,refusals.length>0);
    if(!refusals.length){await o.press("Approve");assert.deepEqual(o.bodies,[["POST /outbox/a/approve",{version:2}]])}
  }
  // The approval of its CV was withdrawn, which makes no new version.
  const waiting="The CV is a draft. Read it and approve it.";
  const o=await outbox([entry("a","ready")],{on:{"GET /outbox/a":()=>answer(200,{...entry("a","needs_review",{cv:{...cv,approved:false},blockers:[waiting]}),review:review()}),
    "POST /cv/c-1/approve":s=>{s.on={};return answer(200,{})}}});
  await o.open("a");
  assert.ok(o.button("Approve").props.disabled&&o.text().includes(waiting));
  await o.press("Approve CV");
  assert.ok(!o.button("Approve").props.disabled&&!o.text().includes(waiting));
});

test("an application nothing was read of yet is not taken for ready",()=>{
  const exports={},file=`${__dirname}/../../components/useReview.ts`;
  const code=ts.transpileModule(fs.readFileSync(file,"utf8"),{compilerOptions:{module:ts.ModuleKind.CommonJS}}).outputText;
  // The first render, before any effect of it ran.
  vm.runInNewContext(code,{exports,require:name=>name==="react"?{useState:first=>[first,()=>{}],useEffect(){}}:{}});
  const first=exports.useReview(entry("a","ready"),"session",0);
  assert.equal(first.known,false);
  assert.equal(first.review,undefined);
});

test("a choice is made from the form's own options",async()=>{
  const o=await outbox([entry("a","needs_review",{blockers:[blocked],answers:[question("where","Where?",{type:"select",options:["Here","There, too"]}),question("which","Which?",{type:"multiselect",options:["Go, Rust","SQL","None"]})]})],
    {on:{"POST /outbox/a/corrections":()=>answer(500,{error:"Unavailable."})}});
  await o.open("a");
  await o.press("Write an answer: Where?");
  await o.type(n=>n.type==="select"&&n.props.value==="","There, too");
  await o.press("Propose for this application");
  assert.equal(o.bodies[0][1].answer,"There, too");
  await o.press("Close");await o.press("Write an answer: Which?");
  const tick=async(label,checked)=>{const box=o.page.find(n=>n.type==="label"&&n.key===label);box.props.children[0].props.onChange({target:{checked}});await o.page.run()};
  await tick("SQL",true);await tick("Go, Rust",true);await tick("None",true);await tick("None",false);
  await o.press("Propose for this application");
  assert.equal(o.bodies[1][1].answer,"Go, Rust, SQL");
});

test("what only the applicant can do on the employer's form is not asked for here",async()=>{
  const o=await outbox([entry("a","needs_review",{blockers:["You have to make this declaration yourself."],answers:["declaration","upload","personal"].map(x=>question(x,`Own ${x}?`,{source:x}))})]);
  assert.match(await o.open("a"),/Next: +clear what is listed below\./);
  assert.equal(o.page.find(n=>/^Write an answer/.test(n.props?.["aria-label"]??"")),undefined);
});

test("without a CV the next step is to choose one, whether or not a blocker says so",async()=>{
  const gone="This application's CV was deleted. Prepare it again to attach another.";
  for(const [blockers,refusals] of [[["The CV was deleted. Choose another."],[]],[[],[gone]]]){
    const o=await outbox([entry("a",blockers.length?"needs_review":"ready",{cv_document_id:undefined,cv:undefined,blockers})],{reviews:{a:{refusals}}});
    assert.match(await o.open("a"),/CV: +none attached · 1 to fix/);
    assert.match(o.text(),/Next: +choose a CV\./);
    assert.ok(o.button("Approve").props.disabled);
    await o.press("Go to the CV");
    assert.ok(o.button("Choose CV"));
  }
});

test("a posting that closed can only be removed",async()=>{
  const o=await outbox([entry("a","ready",{job:{...job,closed_at:"2026-01-01T00:00:00Z",closed_reason:"the employer took it down"},answers:[question("why","Why?",{required:false})]})]);
  assert.match(o.text(),/posting closed/);
  assert.match(await o.open("a"),/Next: +remove it\. The posting has closed/);
  assert.match(o.text(),/This posting has closed ?: the employer took it down/);
  assert.ok(o.button("Approve").props.disabled&&!o.button("Remove").props.disabled);
  assert.equal(o.button("Write an answer: Why?"),undefined);
});

test("an application completed on the employer's form asks for nothing more, and is not called sent",async()=>{
  const record={"ap-a":"applied"};
  const o=await outbox([entry("a","failed",{error:"The form asks for a CAPTCHA."})],{record:{}});
  assert.match(await o.open("a"),/Next: +apply on the employer's form, then record it here\./);
  o.server.record=record;
  await o.press("I applied");
  assert.match(o.text(),/Next: +nothing\. You recorded this application as applied\./);
  assert.equal(o.button("I applied"),undefined);
  assert.doesNotMatch(o.text(),/Sent through|It was sent/);
  assert.ok(o.button("Back with you (1)")&&!o.page.find(n=>n.type==="button"&&[].concat(n.props.children).includes("Sent")));
  // One still open would go out a second time.
  for(const [status,next] of [["ready",/Next: +remove it\. You recorded/],["approved",/Next: +remove it, or it is sent as well\./]]){
    const p=await outbox([entry("a",status)],{record});
    assert.match(await p.open("a"),next);
    assert.ok(!p.button("Remove").props.disabled);
    assert.ok(p.button(status==="ready"?"Approve":"Approved").props.disabled);
  }
  // Applied to and then withdrawn, it may be applied to again.
  const again=await outbox([entry("a","ready")],{record:{"ap-a":"withdrawn"}});
  await again.open("a");
  assert.ok(!again.button("Approve").props.disabled);
});

test("an imported application is shown as imported and counted nowhere",async()=>{
  const imported={id:"h-1",employer:"Example Works",title:"Engineer",requisition:"",applied_at:"2025-05-01",outcome_at:"",status:"received",source:"spreadsheet",evidence_kind:"note",evidence_ref:"row 4",relation:"same_role",title_changed:false,in_window:true,date_unknown:false};
  const o=await outbox([entry("a","ready",{job:{...job,application_history:{mode:"warn",lookback:"all",blocked:false,entries:[imported]}}})]);
  assert.match(await o.open("a"),/Earlier applications to this company/);
  assert.ok(o.button("All (1)")&&o.button("Ready to approve (1)"));
  assert.ok(!o.button("Approve").props.disabled);
});

test("nothing is approved or recorded before it is known what is left",async()=>{
  for(const [status,label] of [["ready","Approve"],["failed","I applied"]]){
    let tell;const o=await outbox([entry("a",status,{error:"Stopped."})]);
    o.server.on={"GET /outbox/a":()=>new Promise(resolve=>{tell=()=>resolve(answer(500,{error:"Unavailable."}))})};
    assert.match(await o.open("a"),status==="ready"?/checking what is left….*Next: +wait until it is known/:/Next: +read below why it stopped/);
    assert.ok(o.button(label).props.disabled);
    tell();await settle();const text=(await o.page.run()).replace(/\s+/g," ");
    assert.match(text,/What is left to do could not be read, so nothing can be approved: +Unavailable\./);
    assert.doesNotMatch(text,/nothing to fix/);
    assert.ok(o.button(label).props.disabled&&!o.button("Remove").props.disabled);
    o.server.on={};
    await o.press("Try again");
    assert.ok(!o.button(label).props.disabled&&!/What is left to do could not/.test(o.text()));
  }
});

test("one that may have reached the employer is not to be applied to again",async()=>{
  const o=await outbox([entry("a","failed",{error:"The employer's form did not confirm the application."})],{reviews:{a:{may_have_arrived:true}}});
  assert.match(await o.open("a"),/Next: +check with the employer whether it arrived, before you apply again\./);
  assert.doesNotMatch(o.text(),/apply on the employer's form, then/);
});

test("a job rejected since leaves only the removal",async()=>{
  const o=await outbox([entry("a","needs_review",{answers:[why],blockers:[blocked]})],{reviews:{a:{rejected:true}}});
  assert.match(await o.open("a"),/This job is rejected now by one of your rules/);
  assert.match(o.text(),/Next: +remove it\./);
  assert.ok(o.button("Approve").props.disabled&&!o.button("Remove").props.disabled);
  for(const label of ["Write an answer: Why this company?","Prepare with my approved answers"])assert.equal(o.button(label),undefined,label);
});

test("an unconfirmed email address holds back what the server would refuse",async()=>{
  for(const [me,held] of [[{verification_required:true,email_verified:false},true],[{verification_required:false,email_verified:false},false],[{verification_required:true},false]]){
    const o=await outbox([entry("a","ready",{answers:[question("why","Why?",{required:false})]})],{me});
    await o.open("a");
    assert.equal(/Confirm your email address first/.test(o.text()),held);
    assert.equal(!!o.button("Approve").props.disabled,held);
    assert.equal(!!o.button("Prepare with my approved answers").props.disabled,held);
    assert.ok(!o.button("Remove").props.disabled);
  }
});

test("a question of the user's own takes a saved answer only, and one without its choices none",async()=>{
  const o=await outbox([entry("a","needs_review",{blockers:[blocked],answers:[question("own","A question of your own?"),question("which","Which?",{type:"multiselect"})]})],{reviews:{a:{own_answers:["own"]}},on:{"POST /answers":()=>answer(201,{id:"b-1"})}});
  await o.open("a");
  assert.equal(o.button("Write an answer: Which?"),undefined);
  assert.match(o.text(),/The choices of this question could not be read/);
  await o.press("Write an answer: A question of your own?");
  assert.equal(o.button("Propose for this application"),undefined);
  assert.match(o.text(),/Only an answer you saved yourself may answer this\./);
  await o.type(area,"Mine.");await o.press("Save to my answers");
  assert.equal(o.bodies.length,1);
});

test("what was typed outlives the question it was typed for",async()=>{
  const refusal="This application changed since you read it.";
  const {answers:_,...rest}=asking;
  // Answered elsewhere, closed, sent, and prepared again from a form without the question.
  for(const now of [{...asking,version:2,answers:[{...why,answer:"Set elsewhere.",source:"correction",needs_review:false}],blockers:[]},{...asking,job:{...job,closed_at:"2026-01-01T00:00:00Z"}},{...asking,status:"sent"},{...rest,answers:[],blockers:[],version:2}]){
    const o=await outbox([asking],{on:{"POST /outbox/a/corrections":s=>{s.list=[now];return answer(409,{error:refusal,code:"outbox_changed"})}}});
    await o.open("a");await o.press("Write an answer: Why this company?");await o.type(area,"I use its tools.");
    await o.press("Propose for this application");
    assert.equal(o.page.find(area)?.props.value,"I use its tools.");
    assert.ok(o.text().includes(refusal));
    assert.match(o.text(),/no longer takes an answer to this question here/);
    assert.equal(o.button("Propose for this application"),undefined);
    assert.ok(!o.button("Save to my answers").props.disabled);
    await o.press("Close");
    assert.equal(o.page.find(area),undefined);
    assert.equal(o.button("Write an answer: Why this company?"),undefined);
  }
});

test("nothing can be typed while an answer is on its way, so nothing typed is lost",async()=>{
  let done;const o=await outbox([asking],{on:{"POST /answers":()=>new Promise(resolve=>{done=()=>resolve(answer(201,{id:"b-1"}))})}});
  await o.open("a");await o.press("Write an answer: Why this company?");await o.type(area,"I use its tools.");
  await o.press("Save to my answers");
  assert.ok(o.page.find(area).props.readOnly);
  done();await settle();await o.page.run();
  assert.ok(!o.page.find(area).props.readOnly);
  assert.equal(o.page.find(area).props.value,"I use its tools.");
});

test("the keyboard follows what is opened and closed",async()=>{
  const o=await outbox([asking]);
  await o.open("a");
  let focused=0;o.page.find(n=>n.type==="h2").props.ref({focus:()=>focused++});
  assert.equal(focused,1);
  assert.ok(!o.button("Write an answer: Why this company?").props.autoFocus,"nothing was closed yet");
  await o.press("Write an answer: Why this company?");
  assert.ok(o.page.find(area).props.autoFocus);
  await o.press("Close");
  assert.ok(o.button("Write an answer: Why this company?").props.autoFocus);
});

test("prepared again, the application keeps its job, also when the list cannot be read",async()=>{
  const {job:_,...composed}={...asking,version:2};
  for(const list of [undefined,down]){
    const o=await outbox([asking]);await o.open("a");
    o.server.on={"POST /jobs/j-1/compose":()=>answer(201,composed),...(list?{"GET /outbox":list}:{})};
    await o.press("Prepare with my approved answers");
    assert.match(o.text(),/Engineer +Example Works +· Remote/);
  }
});

test("a page whose account signed out or changed in another tab does nothing more",async()=>{
  const steps={"Remove":[],"Prepare with my approved answers":[],"Save to my answers":["Write an answer: Why this company?"],"Propose for this application":["Write an answer: Why this company?"]};
  for(const [label,first] of Object.entries(steps)){
    const o=await outbox([asking]);await o.open("a");
    for(const x of first){await o.press(x);await o.type(area,"I use its tools.")}
    const sent=o.page.sent.length;
    o.page.kept.jobpilot_token="another";
    await o.press(label);
    assert.equal(o.page.sent.length,sent,label);
    assert.match(o.text(),/This page shows an account that is no longer signed in here\. Reload it\./);
  }
  // An answer that comes in after the change is not shown either.
  const o=await outbox([entry("a","ready")],{on:{"POST /outbox/a/cancel":()=>{o.page.kept.jobpilot_token="another";return answer(200,entry("a","cancelled"))}}});
  await o.open("a");await o.press("Remove");
  assert.doesNotMatch(o.text(),/Removed from the queue/);
  assert.match(o.text(),/no longer signed in here/);
});

const other=entry("b","sent",{job:{...job,id:"j-2",title:"Analyst",company:"Sample Bank"}});
const rows=o=>["a","b"].filter(id=>o.page.find(n=>n.type==="button"&&n.key===id));

test("the list is searched and narrowed to a status, and the address says so",async()=>{
  const o=await outbox([entry("a","ready"),other]);
  assert.ok(o.button("All (2)")&&o.button("Ready to approve (1)")&&o.button("Sent (1)"));
  const search=n=>n.type==="input"&&n.props.type==="search";
  await o.type(search,"sample b");
  assert.deepEqual(rows(o),["b"]);
  await o.open("b");await o.tab("letter");
  assert.equal(o.page.moved.at(-1),"/page?q=sample+b&application=b&section=letter");
  await o.type(search,"");await o.press("Ready to approve (1)");
  assert.deepEqual(rows(o),["a"]);
  assert.match(o.text(),/Analyst +Sample Bank/,"what is open stays open");
  await o.type(search,"nothing like it");
  assert.match(o.text(),/No application matches\./);
  assert.doesNotMatch(o.text(),/Nothing queued/);
  await o.press("Show all");
  assert.deepEqual(rows(o),["a","b"]);
  await o.press("Back to the list");
  assert.equal(o.page.moved.at(-1),"/page");
});

test("Back closes what was opened, and returns to what was open before",async()=>{
  const o=await outbox([entry("a","ready"),other]);
  await o.open("a");await o.tab("letter");await o.open("b");
  assert.match((await o.page.back()).replace(/\s+/g," "),/Engineer Example Works · Remote/);
  assert.deepEqual(o.shown(),["letter"]);
  await o.page.back();
  assert.deepEqual(o.shown(),[]);
  assert.equal(o.page.location.search,"");
  // One the list does not hold is read by itself, and one that is gone closes.
  const old=await outbox([other],{search:"?application=a",on:{"GET /outbox/a":()=>answer(200,entry("a","ready"))}});
  await old.open("b");
  assert.match(await old.page.back(),/Example Works/);
  await old.open("b");old.server.on={};
  assert.match(await old.page.back(),/Not found\./);
  assert.deepEqual(old.shown(),[]);
});

test("a status there is none of narrows nothing",async()=>{
  const o=await outbox([entry("a","ready"),other],{search:"?status=constructor"});
  assert.deepEqual(rows(o),["a","b"]);
  assert.equal(o.page.moved.at(-1),"/page");
});

test("one further back than the list goes is followed by itself",async()=>{
  let now=entry("a","approved");
  const o=await outbox([other],{search:"?application=a",on:{"GET /health":()=>answer(200,{sending:true}),"GET /outbox/a":()=>answer(200,{...now,review:review()})}});
  for(const [next,shown] of [[now,/Approved, not sent/],[entry("a","sent"),/It was sent through the employer's form/]]){
    now=next;
    await o.page.pass(5000);
    assert.match(await o.page.run(),shown);
  }
});

test("one followed by itself is asked for again after a read that failed",async()=>{
  // Ready when it was opened, and approved elsewhere by the time it was read by itself.
  let now=entry("a","ready"),reads=0;
  const o=await outbox([other],{search:"?application=a",on:{"GET /outbox/a":()=>{
    if(reads++)now=reads===2?entry("a","sending"):now;
    return now?answer(200,{...now,review:review()}):down()}}});
  assert.ok(reads>=2);
  now=null;await o.page.pass(5000);await o.page.run();
  now=entry("a","sent");
  assert.ok(await o.page.pass(5000)>0,"it is no longer followed");
  assert.match(await o.page.run(),/It was sent through the employer's form/);
  assert.equal(await o.page.pass(60000),0,"it ended");
});

test("what comes of a slow action names its application once another is open",async()=>{
  for(const [status,told] of [[200,/Engineer, Example Works: Removed from the queue\./],[409,/Engineer, Example Works: Too late\./]]){
    let done;const o=await outbox([entry("a","ready"),entry("b","ready",{job:other.job})],{on:{"POST /outbox/a/cancel":()=>new Promise(resolve=>{done=()=>resolve(answer(status,status===200?entry("a","cancelled"):{error:"Too late."}))})}});
    await o.open("a");await o.press("Remove");await o.open("b");
    done();await settle();const text=await o.page.run();
    assert.match(text,told);
    assert.match(text,/Analyst +[\s\S]*Sample Bank/);
  }
  // A CV chosen for one does not bring it back over the other.
  let done;const o=await outbox([entry("a","ready"),entry("b","ready",{job:other.job})],{on:{"GET /cv":()=>answer(200,[cv]),"POST /outbox/a/cv":()=>new Promise(resolve=>{done=()=>resolve(answer(200,entry("a","ready",{version:2})))})}});
  await o.open("a");await o.tab("cv");await o.press("Choose CV");await o.press("Use this CV");await o.open("b");
  done();await settle();await o.page.run();
  assert.equal(o.page.location.search,"?application=b&section=cv");
});

test("a link opens its application, section and filter",async()=>{
  const o=await outbox([entry("a","ready"),other],{search:"?status=sent&application=a&section=letter"});
  assert.deepEqual(rows(o),["b"]);
  assert.deepEqual(o.shown(),["letter"]);
  assert.match(o.text(),/Engineer +Example Works/);
  assert.equal(o.page.moved.at(-1),"/page?status=sent&application=a&section=letter");
  // One further back than the list goes is read by itself.
  const old=await outbox([other],{search:"?application=a&section=nonsense",on:{"GET /outbox/a":()=>answer(200,entry("a","ready"))}});
  assert.deepEqual(old.shown(),["job"]);
});

test("a link that leads nowhere says so, and one not followed yet is kept",async()=>{
  const gone=await outbox([other],{search:"?application=zz"});
  assert.match(gone.text(),/The application in this link could not be opened: Not found\./);
  assert.deepEqual(gone.shown(),[]);
  const down=await outbox([],{search:"?application=a",on:{"GET /outbox":()=>answer(500,{error:"Unavailable."})}});
  assert.match(down.text(),/Unavailable\./);
  assert.doesNotMatch(down.text(),/Nothing queued/);
  assert.deepEqual(down.page.moved,[]);
});

const correction=extra=>({id:"x-1",target:"answer",field:"why",label:why.label,before:"",text:"I use its tools.",basis:"I wrote this myself.",proposed_by:"user",status:"pending",version:1,created_at:"2026-01-01T00:00:00Z",...extra});
const withHistory={...job,application_history:{mode:"warn",lookback:"all",blocked:false,entries:[{id:"h-1",employer:"Example Works",title:"Engineer",requisition:"",applied_at:"2025-05-01",outcome_at:"",status:"applied",source:"jobpilot",evidence_kind:"",evidence_ref:"",
  relation:"same_role",title_changed:false,in_window:true,date_unknown:false,cv:{document_id:"c-0",filename:"earlier.md",state:"available"}}]}};

test("until it is known what holds it back, an application can only be removed",async()=>{
  const now=entry("a","ready",{job:withHistory,cv:{...cv,approved:false},answers:[why],corrections:[correction({}),correction({id:"x-2",target:"cover_letter",field:"",label:"",status:"accepted"})]});
  const actions=["Approve CV","Choose CV","Use this CV","Prepare with my approved answers","Use this wording: Why this company?","Decline: Why this company?","Stop using it: Cover letter"];
  let tell;const o=await outbox([now],{on:{"GET /outbox/a":()=>new Promise(resolve=>{tell=()=>resolve(down())})}});
  await o.open("a");
  const held=when=>{for(const label of actions)assert.ok(o.button(label)?.props.disabled,`${label} ${when}`);assert.ok(!o.button("Remove").props.disabled,when)};
  held("while it is read");
  tell();await settle();await o.page.run();
  held("when it could not be read");
  o.server.on={"GET /cv":()=>answer(200,[cv])};await o.press("Try again");
  for(const label of actions)assert.ok(!o.button(label).props.disabled,label);
  // The list of CVs to choose from, opened before, offers nothing either.
  await o.press("Choose CV");
  o.server.on={"GET /outbox/a":down,"POST /cv/c-1/approve":down};await o.press("Approve CV");
  assert.ok(o.page.find(n=>n.type==="select"&&n.props.value==="c-1").props.disabled);
  assert.ok(o.page.find(n=>n.type==="button"&&n.props.className?.includes("btn-primary")&&n.props.children==="Use this CV").props.disabled);
  const p=await outbox([asking],{on:{"POST /answers":()=>answer(201,{id:"b-1"}),"PATCH /answers/b-1":()=>answer(200,{id:"b-1"})}});
  await p.open("a");await p.press("Write an answer: Why this company?");await p.type(area,"I use its tools.");await p.press("Save to my answers");
  p.server.on["GET /outbox/a"]=down;await p.press("Approve this answer: Why this company?");
  assert.ok(p.button("Prepare again").props.disabled);
});

test("one approved in another tab is followed until it ended",async()=>{
  for(const [first,ended,shown] of [["approved",entry("a","sent"),/It was sent through the employer's form/],["sending",entry("a","failed",{error:"The form asks for a CAPTCHA."}),/Back with you: JobPilot has stopped sending this one/]]){
    const o=await outbox([entry("a","ready"),other]);
    assert.equal(await o.page.pass(60000),0,"nothing is on its way yet");
    o.server.on={"GET /outbox/a":()=>answer(200,{...entry("a",first),review:review()})};
    await o.open("a");
    o.server.list=[entry("a","sending"),other];await o.page.pass(5000);
    assert.match(await o.page.run(),/Being sent to the employer's form now\./);
    o.server.on={};o.server.list=[ended,other];await o.page.pass(5000);
    assert.match(await o.page.run(),shown);
    assert.equal(await o.page.pass(60000),0,"it ended");
  }
  // What is opened meanwhile stays, and is not followed in its place.
  const o=await outbox([entry("a","ready"),other],{on:{"GET /outbox/a":()=>answer(200,{...entry("a","sending"),review:review()})}});
  await o.open("a");await o.open("b");
  assert.equal(await o.page.pass(60000),0);
  assert.equal(o.page.location.search,"?application=b&section=job");
});

test("wording proposed for a question is not decided under another one of the same name",async()=>{
  const now={...asking,version:2,answers:[question("why","Why now?")],corrections:[correction({label:"Why now?"})]};
  const o=await outbox([asking],{on:{"POST /outbox/a/corrections":s=>{s.list=[now];return answer(409,{error:"This application changed since you read it.",code:"outbox_changed"})}}});
  await o.open("a");await o.press("Write an answer: Why this company?");await o.type(area,"I use its tools.");
  await o.press("Propose for this application");
  assert.equal(o.page.find(area).props.value,"I use its tools.");
  assert.ok(o.button("Use this wording: Why now?")&&o.button("Decline: Why now?"));
  assert.equal(o.button("Use this wording: Why this company?"),undefined);
  assert.equal(o.text().match(/Proposed wording, not used yet/g).length,1);
});

test("a job rejected, closed, or applied to before takes no other CV and no approval",async()=>{
  const said="You already applied to this same posting, so JobPilot does not apply again.";
  const corrections=[correction({}),correction({id:"x-2",target:"cover_letter",field:"",label:"",status:"accepted"})];
  const cases=[[{},{rejected:true}],[{job:{...withHistory,closed_at:"2026-01-01T00:00:00Z"}},{}],[{},{application_status:"applied"}],[{earlier_application:said},{}]];
  for(const [extra,more] of cases){
    const now=entry("a","needs_review",{cv:{...cv,approved:false},blockers:["The CV is a draft."],answers:[why],corrections,job:withHistory,...extra});
    const o=await outbox([entry("a","ready",{job:withHistory})],{on:{"GET /outbox/a":()=>answer(200,{...now,review:review(more)}),"GET /cv":()=>answer(200,[cv])}});
    await o.open("a");await o.tab("cv");
    const which=JSON.stringify([extra,more]);
    assert.match(o.text(),/Preview previous CV/,which);
    assert.match(o.text(),/Proposed wording, not used yet.*You accepted this wording|You accepted this wording.*Proposed wording, not used yet/,which);
    for(const label of ["Choose CV","Use this CV","Approve CV","Write an answer: Why this company?","Prepare with my approved answers","Use this wording: Why this company?","Decline: Why this company?","Stop using it: Cover letter"])assert.equal(o.button(label),undefined,`${label} ${which}`);
    assert.ok(o.button("Approve").props.disabled&&!o.button("Remove").props.disabled,which);
    assert.match(o.text(),/Next: +remove it/);
    assert.equal(o.text().includes(said),!!extra.earlier_application);
  }
  // One handed back asks for nothing either.
  const o=await outbox([entry("a","failed",{earlier_application:said,error:"Stopped."})]);
  assert.match(await o.open("a"),/Next: +nothing\./);
  assert.equal(o.button("I applied"),undefined);
});

test("an account that could not be read is not taken for a confirmed one",async()=>{
  let tell;
  for(const [me,told] of [[down,true],[()=>new Promise(resolve=>{tell=()=>resolve(answer(200,{email_verified:true}))}),false]]){
    const o=await outbox([entry("a","ready",{answers:[question("why","Why?",{required:false})]})],{on:{"GET /me":me}});
    await o.open("a");
    assert.ok(o.button("Approve").props.disabled&&o.button("Prepare with my approved answers").props.disabled);
    assert.equal(/Your account could not be read, so nothing can be prepared or approved/.test(o.text()),told);
    if(told)continue;
    tell();await settle();await o.page.run();
    assert.ok(!o.button("Approve").props.disabled&&!o.button("Prepare with my approved answers").props.disabled);
  }
});

test("wording is proposed only once it is known that the question may take one",async()=>{
  const o=await outbox([asking],{on:{"GET /outbox/a":down}});
  await o.open("a");await o.press("Write an answer: Why this company?");
  assert.equal(o.button("Propose for this application"),undefined);
  assert.match(o.text(),/Whether other wording may be proposed here is not known yet\./);
  o.server.on={};await o.press("Try again");
  assert.ok(o.button("Propose for this application"));
});

test("what was typed stays with its question when the form asks another one by the same name",async()=>{
  const refusal="This application changed since you read it.";
  for(const next of [question("why","Why now?"),{...why,type:"select",options:["Here","There"]},{...why,type:"file",source:"upload"}]){
    const now={...asking,version:2,answers:[next]};
    const o=await outbox([asking],{on:{"POST /outbox/a/corrections":s=>{s.list=[now];return answer(409,{error:refusal,code:"outbox_changed"})}}});
    await o.open("a");await o.press("Write an answer: Why this company?");await o.type(area,"I use its tools.");
    await o.press("Propose for this application");
    assert.equal(o.page.find(area)?.props.value,"I use its tools.");
    assert.ok(o.text().includes(refusal));
    assert.match(o.text(),/no longer takes an answer to this question here/);
    assert.equal(o.button("Propose for this application"),undefined);
    // The other question starts empty.
    assert.equal(!!o.button(`Write an answer: ${next.label}`),next.type!=="file");
  }
});

test("nothing of another account is read into the page, before or while it is asked for",async()=>{
  const theirs={...cv,id:"c-9",filename:"theirs.md"};
  const o=await outbox([entry("a","ready")],{on:{"GET /cv":()=>answer(200,[theirs])}});
  await o.open("a");await o.tab("cv");
  o.page.kept.jobpilot_token="another";
  const sent=o.page.sent.length;
  await o.press("Choose CV");
  assert.equal(o.page.sent.length,sent);
  assert.match(o.text(),/no longer signed in here/);
  // While the CVs, or what happened to it, are on their way.
  for(const slow of ["GET /cv","GET /applications/ap-a/timeline?limit=50"]){
    let tell;const p=await outbox([entry("a","ready")],{on:{[slow]:()=>new Promise(resolve=>{tell=()=>resolve(answer(200,slow==="GET /cv"?[theirs]:{events:[{id:"e-1",kind:"approved",summary:"Theirs",actor:"user",certainty:"recorded",occurred_at:read,recorded_at:read}],total:1}))})}});
    await p.open("a");await p.tab("cv");
    if(slow==="GET /cv")await p.press("Choose CV");
    p.page.kept.jobpilot_token="another";
    tell();await settle();const text=await p.page.run();
    assert.doesNotMatch(text,/theirs\.md|Theirs/,slow);
    assert.match(text,/no longer signed in here/,slow);
  }
});

test("a slow Back does not take the place of what was opened since",async()=>{
  let tell;const o=await outbox([other],{search:"?application=a",on:{"GET /outbox/a":()=>answer(200,{...entry("a","ready"),review:review()})}});
  await o.open("b");
  o.server.on={"GET /outbox/a":()=>new Promise(resolve=>{tell=()=>resolve(answer(200,entry("a","ready")))})};
  await o.page.back();
  await o.open("b");tell();await settle();await o.page.run();
  assert.equal(new URLSearchParams(o.page.location.search).get("application"),"b");
  assert.match(await o.page.run(),/Analyst +[\s\S]*Sample Bank/);
});

test("what comes of a slow action names an application the list does not hold",async()=>{
  let done;const o=await outbox([other],{search:"?application=a",on:{"GET /outbox/a":()=>answer(200,{...entry("a","ready"),review:review()}),
    "POST /outbox/a/cancel":()=>new Promise(resolve=>{done=()=>resolve(answer(409,{error:"Too late."}))})}});
  await o.press("Remove");await o.open("b");
  done();await settle();
  assert.match(await o.page.run(),/Engineer, Example Works: Too late\./);
});
