const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer,settle}=require("../mount.cjs");

const job={id:"j-1",title:"Engineer",company:"Example",apply_url:"https://jobs.example.test/1"};
const entry=(id,status,extra)=>({id,job_id:"j-1",status,channel:"ats_form",ats_provider:"greenhouse",cover_letter:`Letter of ${id}.`,cover_letter_source:"template",answers:[],blockers:[],notices:[],needs_review:0,version:1,job,...extra});
const me={admin:true,agent_tokens:"write",email_verified:true};
const review={application_status:"ready",rejected:false,refusals:[],own_answers:[],drafts:{},may_have_arrived:false};
const handedBack="The form asks for a CAPTCHA, which JobPilot does not solve.";

// The page over a server whose outbox the test changes.
async function outbox(list,{health={sending:true},post,hidden=false}={}){
  const server={list,health,failing:false,held:null};
  const page=mount("app/outbox/page.tsx",async request=>{
    if(request==="GET /health")return server.health?answer(200,server.health):answer(500,{error:"down"});
    if(request==="GET /outbox"){const now=server.failing?answer(500,{error:"down"}):answer(200,[...server.list]);if(server.held)await server.held;return now}
    if(request.startsWith("POST /outbox/")){const done=await post(server);server.last=await done.json();return done}
    // One application by itself, as the server has it: what an action left, unless the list says more.
    const one=/^GET \/outbox\/(.+)$/.exec(request)?.[1];
    if(one){const now=!server.failing&&server.list.find(e=>e.id===one)||server.last;return now?.id===one?answer(200,{...now,review}):answer(404,{error:"Not found."})}
    return answer(200,request==="GET /me"?me:[]);
  });
  if(hidden)page.show(false);
  await page.run();
  const reads=()=>page.sent.filter(request=>request==="GET /outbox").length;
  const press=async match=>{const button=page.find(n=>n.type==="button"&&match(n));assert.ok(button&&!button.props.disabled,"it cannot be pressed");button.props.onClick();await settle();return page.run()};
  return {page,server,reads,press,open:id=>press(n=>n.key===id),click:label=>press(n=>n.props.children===label),
    later:async()=>{await page.pass(5000);return page.run()}};
}

test("an approved application is followed until it is sent, and then nothing is asked for",async()=>{
  const o=await outbox([entry("a","ready"),entry("b","ready")],{post:server=>{server.list=[entry("a","approved",{version:2}),entry("b","ready")];return answer(200,server.list[0])}});
  assert.equal(await o.page.pass(60000),0,"nothing is in flight yet");
  await o.open("a");
  assert.match(await o.click("Approve"),/Approved\. It goes to the employer's form in a few minutes/);
  o.server.list=[entry("a","sending",{version:2}),entry("b","ready")];
  const during=await o.later();
  assert.match(during,/Being sent to the employer's form now\./);
  assert.doesNotMatch(during,/Remove it before then/);
  o.server.list=[entry("a","sent",{version:2,sent_at:"2026-01-01T00:00:00Z"}),entry("b","ready")];
  assert.match(await o.later(),/Sent through the employer's form +on /);
  const asked=o.page.sent.length;
  for(let i=0;i<3;i++)assert.equal(await o.page.pass(60000),0);
  o.page.show(false);o.page.show(true);await o.later();
  assert.equal(o.page.sent.length,asked);
});

test("one handed back while the page is open shows why and how to go on",async()=>{
  const o=await outbox([entry("a","approved",{application_id:"ap-1"})]);
  await o.open("a");
  o.server.list=[entry("a","failed",{application_id:"ap-1",error:handedBack})];
  const shown=await o.later();
  assert.match(shown,/Back with you: JobPilot has stopped sending this one/);
  assert.ok(shown.includes(handedBack)&&shown.includes("Open the employer's form")&&shown.includes("I applied"));
  assert.equal(await o.page.pass(60000),0);
});

test("nothing is asked for while the page is hidden, and at once when it is seen again",async()=>{
  const o=await outbox([entry("a","approved")]);
  await o.open("a");
  const before=o.reads();
  o.page.show(false);
  assert.equal(await o.page.pass(60000),0);
  o.server.list=[entry("a","sending")];
  o.page.show(true);await settle();
  assert.equal(o.reads(),before+1);
  assert.match(await o.page.run(),/Being sent to the employer's form now\./);
  assert.equal(o.page.timers.size,1);
});

test("a page hidden during a request waits until it is seen",async()=>{
  const o=await outbox([entry("a","approved")]);
  let answered;o.server.held=new Promise(resolve=>{answered=resolve});
  await o.page.pass(5000);
  const before=o.reads();
  o.page.show(false);o.page.show(true);o.page.show(false);
  assert.equal(o.reads(),before,"one request at a time");
  o.server.held=null;answered();await settle();await o.page.run();
  assert.equal(o.page.timers.size,0);
  o.page.show(true);await settle();
  assert.equal(o.reads(),before+1);
});

test("a server that does not send has nothing in flight; one that did not say is followed",async()=>{
  const off=await outbox([entry("a","approved")],{health:{sending:false}});
  assert.equal(await off.page.pass(60000),0);
  assert.equal(off.reads(),1);
  const unknown=await outbox([entry("a","approved")],{health:null});
  await unknown.later();
  assert.equal(unknown.reads(),2);
  const taken=await outbox([entry("a","sending")],{health:{sending:false}});
  await taken.later();
  assert.equal(taken.reads(),2);
});

test("an application being read for approval is not swapped for another version",async()=>{
  const o=await outbox([entry("a","ready"),entry("b","approved")]);
  await o.open("a");
  o.server.list=[entry("a","needs_review",{version:2,cover_letter:"A rebuilt letter."}),entry("b","approved")];
  const shown=await o.later();
  assert.match(shown,/NEEDS REVIEW/,"the list is current");
  assert.ok(shown.includes("Letter of a.")&&!shown.includes("A rebuilt letter."));
  assert.ok((await o.open("a")).includes("A rebuilt letter."));
});

test("an answer older than the user's action does not undo it",async()=>{
  const o=await outbox([entry("a","approved"),entry("b","sending")],{post:server=>{server.held=null;server.list=[entry("a","cancelled"),entry("b","sending")];return answer(200,server.list[0])}});
  await o.open("a");
  let answered;o.server.held=new Promise(resolve=>{answered=resolve});
  await o.page.pass(5000);
  o.page.find(n=>n.type==="button"&&n.props.children==="Remove").props.onClick();await o.page.run();
  answered();await settle();
  assert.match(await o.page.run(),/CANCELLED/);
  assert.equal(o.page.timers.size,1,"the other one is still followed");
});

test("nothing is asked for while an action is under way",async()=>{
  let done;const o=await outbox([entry("a","approved")],{post:()=>new Promise(resolve=>{done=()=>resolve(answer(200,entry("a","approved")))})});
  await o.open("a");
  o.page.find(n=>n.type==="button"&&n.props.children==="Remove").props.onClick();await o.page.run();
  assert.equal(await o.page.pass(60000),0);
  done();await settle();await o.page.run();
  assert.equal(o.page.timers.size,1);
});

test("a failed refresh keeps what is shown and tries again",async()=>{
  const o=await outbox([entry("a","approved")]);
  await o.open("a");
  o.server.failing=true;
  const shown=await o.later();
  assert.ok(shown.includes("Letter of a.")&&!shown.includes("down"));
  o.server.failing=false;o.server.list=[entry("a","sent")];
  assert.match(await o.later(),/Sent through the employer's form/);
});

test("leaving the page ends it",async()=>{
  const o=await outbox([entry("a","approved")]);
  o.page.leave();
  assert.equal(o.page.timers.size,0);
  const asked=o.page.sent.length;
  o.page.show(false);o.page.show(true);await settle();
  assert.equal(o.page.sent.length,asked);
});

test("the list is read every five seconds, not sooner, and a page opened hidden waits",async()=>{
  const o=await outbox([entry("a","approved")]);
  for(let i=0;i<3;i++){
    const before=o.reads();
    assert.equal(await o.page.pass(4999),0);
    await o.later();
    assert.equal(o.reads(),before+1);
  }
  const hidden=await outbox([entry("a","approved")],{hidden:true});
  assert.equal(hidden.page.timers.size,0);
  hidden.page.show(true);await settle();
  assert.equal(hidden.reads(),2);
});

test("two on their way are followed until both have ended",async()=>{
  const o=await outbox([entry("a","approved"),entry("b","approved")]);
  await o.open("b");
  o.server.list=[entry("a","sent"),entry("b","sending")];
  await o.later();
  o.server.list=[entry("a","sent"),entry("b","failed",{error:handedBack})];
  assert.ok((await o.later()).includes(handedBack));
  assert.equal(await o.page.pass(60000),0);
});

test("an approval is followed though the list could not be read after it",async()=>{
  const o=await outbox([entry("a","ready")],{post:server=>{server.failing=true;return answer(200,entry("a","approved"))}});
  await o.open("a");await o.click("Approve");
  o.server.failing=false;o.server.list=[entry("a","sent")];
  assert.match(await o.later(),/Sent through the employer's form/);

  const left=await outbox([entry("a","ready"),entry("b","ready")],{post:server=>{server.failing=true;return answer(200,entry("a","approved"))}});
  await left.open("a");await left.click("Approve");
  assert.match(await left.open("b"),/APPROVED/);
  left.server.failing=false;left.server.list=[entry("a","sent"),entry("b","ready")];
  assert.match(await left.later(),/SENT/);
});

test("an approval the sender acted on at once shows what became of it",async()=>{
  for(const [ended,expected] of [[entry("a","sent"),"Sent through the employer's form"],[entry("a","failed",{error:handedBack}),handedBack],[entry("a","sending"),"Being sent to the employer's form now."],
    [entry("a","needs_review",{version:2,cover_letter:"A rebuilt letter."}),"A rebuilt letter."]]){
    const o=await outbox([entry("a","ready")],{post:server=>{server.list=[ended];return answer(200,entry("a","approved"))}});
    await o.open("a");
    const shown=await o.click("Approve");
    assert.ok(shown.includes(expected),expected);
    assert.doesNotMatch(shown,/Approved\. It goes/);
    assert.equal(o.page.timers.size,ended.status==="sending"?1:0);
  }
});

test("an open application on its way that left the list is closed, not shown as approved for ever",async()=>{
  const o=await outbox([entry("a","approved"),entry("b","ready")]);
  await o.open("a");
  o.server.list=[entry("b","ready")];
  assert.ok(!(await o.later()).includes("Letter of a."));
  assert.equal(await o.page.pass(60000),0);

  // Approved, but older than those the list goes back to.
  const old=await outbox([entry("a","ready"),entry("b","ready")],{post:server=>{server.list=[entry("b","ready")];return answer(200,entry("a","approved"))}});
  await old.open("a");
  const approved=await old.click("Approve");
  assert.ok(approved.includes("Letter of a.")&&approved.includes("form in a few minutes"));
  const gone=await old.later();
  assert.ok(!gone.includes("Letter of a.")&&!gone.includes("form in a few minutes"));
});

test("one opened while another is being approved stays open",async()=>{
  for(const hold of ["post","list"]){
    let go;const wait=new Promise(resolve=>{go=resolve});
    const o=await outbox([entry("a","ready"),entry("b","ready")],{post:async server=>{
      server.list=[entry("a","sent"),entry("b","ready")];
      if(hold==="post")await wait;else server.held=wait;
      return answer(200,entry("a","approved"));
    }});
    await o.open("a");
    await o.click("Approve");
    assert.ok((await o.open("b")).includes("Letter of b."));
    go();await settle();
    const shown=await o.page.run();
    assert.ok(shown.includes("Letter of b.")&&!shown.includes("Letter of a."),hold);
    assert.match(shown,/SENT/);
    assert.doesNotMatch(shown,/form in a few minutes/);
  }
});

test("the notice of an approval ends with it, and no other one does",async()=>{
  const o=await outbox([entry("a","ready"),entry("b","approved"),entry("c","approved")],{post:server=>{
    server.list=server.list.map(e=>e.id==="a"?entry("a","approved"):e.id==="b"&&server.list[0].status==="approved"?entry("b","cancelled"):e);
    return answer(200,server.list.find(e=>e.id===(server.list[1].status==="cancelled"?"b":"a")));
  }});
  await o.open("a");await o.click("Approve");
  o.server.list=[entry("a","approved"),entry("b","approved"),entry("c","sent")];
  assert.match(await o.later(),/form in a few minutes/,"another one moved on");
  await o.open("b");
  assert.match(await o.click("Remove"),/Removed from the queue\./);
  o.server.list=[entry("a","sent"),entry("b","cancelled"),entry("c","sent")];
  assert.match(await o.later(),/Removed from the queue\./);
});

test("another tab's sign-in as someone else is neither asked for nor shown",async()=>{
  const theirs=[entry("z","sent",{cover_letter:"Their letter.",job:{...job,title:"Their job"}})];
  const before=await outbox([entry("a","approved")]);
  before.page.kept.jobpilot_token="other";before.server.list=theirs;
  const reads=before.reads();
  assert.ok(!(await before.later()).includes("Their job"));
  before.page.show(false);before.page.show(true);await settle();
  assert.equal(before.reads(),reads);

  const during=await outbox([entry("a","approved")]);
  let answered;during.server.held=new Promise(resolve=>{answered=resolve});during.server.list=theirs;
  await during.page.pass(5000);
  during.page.kept.jobpilot_token="other";answered();await settle();
  const shown=await during.page.run();
  assert.ok(shown.includes("Engineer")&&!shown.includes("Their job"));
});
