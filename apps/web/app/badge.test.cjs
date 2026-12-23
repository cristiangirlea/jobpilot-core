const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer,settle}=require("./mount.cjs");

const count=page=>{const badge=page.find(n=>n.props?.["aria-label"]?.endsWith(" waiting"));return badge?badge.props.children:0};
const press=(page,label)=>page.find(n=>n.type==="button"&&n.props.children===label).props.onClick();
const counted=page=>page.sent.filter(r=>r==="GET /notifications?limit=1").length;
const me={admin:true,agent_tokens:"write",email_verified:true};
const draft={id:"a-1",question_text:"Why here?",answer:"I like the work.",approved:false,scope:"role_family",source:"ai"};
const cv={id:"c-1",kind:"base",filename:"example.md",format:"md",size_bytes:2048,approved:false,parsed:{warnings:[]}};
const entry={id:"o-1",job_id:"j-1",job_title:"Engineer",company:"Example",status:"ready",version:1,channel:"ats_form",answers:[],blockers:[],notices:[]};
const fixtures={"GET /answers?status=pending":[draft],"GET /cv":[cv],"GET /cv/c-1":cv,"GET /outbox":[entry],"GET /health":{}};

// open shows a page of an account with waiting items, one fewer or more once change is answered with a success.
async function open(file,change,result,by=-1,document=cv){
  let waiting=3;const lists={...fixtures,"GET /cv":[document],"GET /cv/c-1":document};
  const page=mount(file,request=>{
    if(request===change){if(result.ok)waiting+=by;return result}
    if(request==="GET /notifications?limit=1")return answer(200,{open:waiting,items:[]});
    return request==="GET /me"?answer(200,me):answer(200,lists[request]??[])},{search:file.includes("/cv/")?"?open=c-1":""});
  await page.run();
  assert.equal(count(page),3);
  return page;
}
const upload=page=>page.find(n=>n.props?.type==="file").props.onChange({target:{files:[new Blob(["text"])]}});
const changes=[
  ["an answer approved","app/answers/page.tsx","PATCH /answers/a-1",page=>press(page,"Approve"),answer(200,{...draft,approved:true})],
  ["an answer deleted","app/answers/page.tsx","DELETE /answers/a-1",page=>press(page,"Delete"),answer(204)],
  ["a CV approved","app/cv/page.tsx","POST /cv/c-1/approve",page=>press(page,"Approve for sending"),answer(200,{...cv,approved:true})],
  ["a CV's approval withdrawn","app/cv/page.tsx","POST /cv/c-1/approve",page=>press(page,"Withdraw approval"),answer(200,cv),1,{...cv,approved:true}],
  ["a CV deleted","app/cv/page.tsx","DELETE /cv/c-1",page=>press(page,"Delete"),answer(204)],
  ["the open CV deleted","app/cv/page.tsx","DELETE /cv/c-1",page=>page.find(n=>n.type==="button"&&n.props.children==="Delete"&&!n.props["aria-label"]).props.onClick(),answer(204)],
  ["a CV uploaded","app/cv/page.tsx","POST /cv",upload,answer(200,{...cv,id:"c-2"}),1],
  ["an application removed","app/outbox/page.tsx","POST /outbox/o-1/cancel",async page=>{
    page.find(n=>n.type==="button"&&n.key==="o-1").props.onClick();await page.run();await press(page,"Remove")},answer(200,{...entry,status:"cancelled"})],
];

test("the badge counts again after a change on the same page",async()=>{
  for(const [name,file,change,make,result,by=-1,document] of changes){
    const page=await open(file,change,result,by,document),before=counted(page);
    await make(page);await settle();await page.run();
    assert.ok(page.sent.includes(change),name);
    assert.deepEqual([count(page),counted(page)],[3+by,before+1],name);
  }
});

test("a change that fails leaves the badge alone",async()=>{
  for(const [name,file,change,make,,,document] of changes)for(const [failed,says] of [[answer(409,{error:"Not possible now."}),/Not possible now\./],[answer(200),/Unexpected server response/]]){
    const page=await open(file,change,failed,0,document),before=counted(page);
    await make(page);await settle();const shown=await page.run();
    assert.ok(page.sent.includes(change),name);
    assert.match(shown,says,name);
    assert.deepEqual([count(page),counted(page)],[3,before],name);
  }
});

test("returning to the window counts again, and reading a page alone does not",async()=>{
  let waiting=2;
  const page=mount("app/answers/page.tsx",request=>request.startsWith("GET /notifications")?answer(200,{open:waiting,items:[]}):answer(200,request==="GET /me"?me:[]));
  await page.run();
  assert.deepEqual([count(page),counted(page)],[2,1]);
  waiting=0;page.fire("focus");await settle();await page.run();
  assert.deepEqual([count(page),counted(page)],[0,2]);
});

test("an older count that answers late, or one that fails, does not replace the newest",async()=>{
  const held=[];
  const page=mount("app/answers/page.tsx",request=>request.startsWith("GET /notifications")?new Promise(resolve=>held.push(resolve)):answer(200,request==="GET /me"?me:[]));
  await page.run();page.fire("focus");
  assert.equal(held.length,2);
  held[1](answer(200,{open:1,items:[]}));await settle();
  held[0](answer(200,{open:5,items:[]}));await settle();await page.run();
  assert.equal(count(page),1);
  page.fire("focus");held[2](answer(500,{error:"No."}));await settle();await page.run();
  assert.equal(count(page),1);
});

test("the badge never shows the count of someone who signed in from another tab",async()=>{
  const held=[];
  const page=mount("app/answers/page.tsx",request=>request.startsWith("GET /notifications")?new Promise(resolve=>held.push(resolve)):answer(200,request==="GET /me"?me:[]));
  await page.run();held[0](answer(200,{open:2,items:[]}));await settle();
  page.fire("focus");page.kept.jobpilot_token="another session";
  held[1](answer(200,{open:7,items:[]}));await settle();
  page.fire("focus");page.fire("jobpilot:changed");await settle();await page.run();
  assert.deepEqual([held.length,count(page)],[2,2]);
});

test("a page that was left counts no more",async()=>{
  const page=mount("app/answers/page.tsx",request=>answer(200,request==="GET /me"?me:request.startsWith("GET /notifications")?{open:1,items:[]}:[]));
  await page.run();const before=counted(page);
  page.leave();page.fire("focus");page.fire("jobpilot:changed");await settle();
  assert.equal(counted(page),before);
  let arrive;const late=mount("app/answers/page.tsx",request=>request.startsWith("GET /notifications")?new Promise(resolve=>{arrive=resolve}):answer(200,request==="GET /me"?me:[]));
  await late.run();late.leave();arrive(answer(200,{open:4,items:[]}));await settle();await late.run();
  assert.equal(count(late),0);
});
