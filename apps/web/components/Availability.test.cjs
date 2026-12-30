const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer}=require("../app/mount.cjs");

const me={admin:true,agent_tokens:"write",email_verified:true};
const evaluation={score:80,rejected:false,rejection_reasons:[],warnings:[],reasons:[],matched_skills:[],missing_skills:[],red_flags:[],breakdown:{}};
const base={id:"j-1",slug:"engineer-example",title:"Engineer",company:"Example Works",location:"Lisbon",remote_type:"remote",source_name:"Example feed",description:"Build services.",apply_url:"https://jobs.example.test/1"};
const at="2026-12-02T10:00:00Z",before="2026-11-20T10:00:00Z";
const day=x=>new Date(x).toLocaleDateString(),moment=x=>new Date(x).toLocaleString(undefined,{dateStyle:"medium",timeStyle:"short"});
const flat=text=>text.replace(/\s+/g," ");

const outbox={id:"o-1",job_id:"j-1",application_id:"a-1",status:"ready",version:1,channel:"manual",ats_provider:"",cv_document_id:"",cover_letter:"Hello.",cover_letter_source:"template",answers:[],blockers:[],notices:[]};
const application={id:"a-1",job_id:"j-1",status:"applied",notes:"",created_at:at,updated_at:at};
const pages={
  job:(job,more={})=>mount("app/jobs/[id]/page.tsx",request=>answer(200,request.startsWith("GET /jobs/")?{job,match:evaluation,match_id:"m-1",...more}:me)),
  list:job=>mount("app/jobs/page.tsx",request=>answer(200,request.startsWith("GET /jobs")?[{job,match:evaluation}]:me)),
  applications:job=>mount("app/applications/page.tsx",request=>answer(200,request==="GET /applications"?[{...application,job}]:request.startsWith("GET /application-history")?{items:[],next:""}:me)),
  application:job=>mount("app/applications/[id]/page.tsx",request=>answer(200,request==="GET /applications/a-1"?{application:{...application,job},documents:{answers:{}},follow_ups:[],blocked:false,block_reasons:[]}:me),{params:{id:"a-1"}}),
  outbox:job=>mount("app/outbox/page.tsx",request=>answer(200,request==="GET /outbox"?[{...outbox,job}]:{})),
};

for(const [name,open] of Object.entries(pages)){
  test(`${name}: the latest check is told apart from the last one that got an answer`,async()=>{
    const show=async change=>flat(await open({...base,...change}).run());
    assert.ok((await show({last_checked_at:at,verified_at:at})).includes(`Available when checked on ${day(at)}`));
    const failed=await show({last_checked_at:at,verified_at:before,check_problem:"the site refuses automated checks"});
    assert.ok(failed.includes(`Unable to verify on ${moment(at)}, last seen available on ${day(before)}`),failed);
    assert.ok((await show({last_checked_at:at})).includes(`Checked on ${moment(at)}, before results were kept`));
    assert.doesNotMatch(failed,/No longer|Available when checked/);
    assert.doesNotMatch(await show({}),/Unable to verify|Available when checked|No longer/);
  });

  test(`${name}: a closed posting is called what its source can say`,async()=>{
    const closed={closed_at:at,closed_reason:"its link now returns 404 Not Found",last_checked_at:at,verified_at:at};
    assert.match(await open({...base,...closed}).run(),/No longer available/i);
    assert.match(await open({...base,...closed,check_problem:"the site asks to sign in"}).run(),name==="job"?/without an answer: the site asks to sign in/:/, unable to verify on/);
    const listing=await open({...base,...closed,closed_by_listing:true}).run();
    assert.match(listing,/No longer listed/i);assert.doesNotMatch(listing,/No longer available/i);
  });
}

const href=page=>{const hrefs=[];page.find(n=>{if(n.type==="a"&&n.props.href)hrefs.push(n.props);return false});return hrefs.filter(x=>!x.href.startsWith("/"))};

test("a closed job's page keeps its address as a record, and says why and when it closed",async()=>{
  const page=pages.job({...base,closed_at:at,closed_reason:"its link now returns 410 Gone",last_checked_at:at,verified_at:at,employer_url:"https://careers.example.test/7"});
  const text=flat(await page.run());
  for(const part of [`Closed on ${moment(at)}`,"its link now returns 410 Gone",`Last checked on ${moment(at)}`])assert.ok(text.includes(part),part);
  assert.match(text,/Original posting, for reference:\s+(https:\/\/)?careers\.example\.test/);
  const [link]=href(page);
  assert.equal(link.href,"https://careers.example.test/7");
  assert.equal(link.rel,"noopener noreferrer");
  assert.equal(page.find(n=>n.props?.jobId),undefined);
  assert.doesNotMatch(text,/Prepare application/);
});

test("a closed posting still says when a check last got an answer",async()=>{
  const reported={closed_at:at,closed_reason:"two people reported it is no longer available",last_checked_at:at,check_problem:"the site refuses automated checks",verified_at:before};
  for(const [name,open] of Object.entries(pages)){
    const text=flat(await open({...base,...reported}).run());
    assert.ok(text.includes(name==="job"?`The last check that got an answer was on ${moment(before)}.`:`last check with an answer on ${day(before)}`),`${name}: ${text}`);
    assert.doesNotMatch(flat(await open({...base,...reported,check_problem:"",verified_at:at}).run()),/check (with|that got) an answer/,name);
  }
  // The day itself, not only what the page's own formatting makes of it.
  const zone=process.env.TZ;process.env.TZ="UTC";
  try{
    const text=await pages.job({...base,last_checked_at:at,verified_at:"2026-07-09T12:00:00Z",check_problem:"the site asks to sign in"}).run();
    const [,seen]=text.match(/last seen available on ([\d./\s-]+)/);
    assert.deepEqual(seen.match(/\d+/g).map(Number).sort((a,b)=>a-b),[7,9,2026]);
  }finally{if(zone===undefined)delete process.env.TZ;else process.env.TZ=zone}
});

test("preparing an application for a posting that turns out closed shows it closed",async()=>{
  for(const again of [true,false]){
    let closed=false;
    const page=mount("app/jobs/[id]/page.tsx",request=>{
      if(request.startsWith("POST")){closed=true;return answer(409,{error:"This posting is closed."})}
      if(!request.startsWith("GET /jobs/"))return answer(200,me);
      if(closed&&!again)return answer(500,{error:"Unavailable."});
      return answer(200,{job:{...base,last_checked_at:at,verified_at:at,...(closed?{closed_at:at,closed_reason:"its link now returns 404 Not Found"}:{})},match:evaluation,match_id:"m-1"});
    });
    assert.match(await page.run(),/Available when checked/);
    page.find(n=>n.type==="button"&&n.props.children==="Prepare application").props.onClick();
    await new Promise(resolve=>setTimeout(resolve,50));
    const text=flat(await page.run());
    assert.match(text,/This posting is closed\./);
    assert.doesNotMatch(text,/Available when checked|Prepare application/);
    if(again)assert.match(text,/No longer available/);
    else{assert.match(text,/could not be read again/);assert.equal(page.find(n=>n.props?.jobId),undefined)}
  }
});

test("a page that could not be read again shows nothing that may be out of date, until it is",async()=>{
  for(const [button,reported] of [["Prepare application",false],["Report it as no longer available",false],["Undo",true]]){
    let down=false,sent=false;
    const page=mount("app/jobs/[id]/page.tsx",request=>{
      if(!request.startsWith("GET")){down=sent=true;return request.includes("compose")?answer(409,{error:"This posting is closed.",code:"job_closed"}):answer(200,{closed:false})}
      if(!request.startsWith("GET /jobs/"))return answer(200,me);
      return down?answer(500,{error:"Unavailable."}):answer(200,{job:{...base,last_checked_at:at,verified_at:at},match:evaluation,match_id:"m-1",reported,other_listings:[{id:"x-2",title:"Engineer",company:"Example Works"}]});
    });
    assert.match(await page.run(),/more than once/,button);
    const press=async name=>{page.find(n=>n.type==="button"&&n.props.children===name).props.onClick();await new Promise(resolve=>setTimeout(resolve,50));return flat(await page.run())};
    const old=await press(button);
    assert.ok(sent,button);assert.match(old,/could not be read again/,button);
    assert.doesNotMatch(old,/Available when checked|Prepare application|Report it as|You reported|more than once/,button);
    down=false;
    const read=await press("Try again");
    assert.doesNotMatch(read,/could not be read again/,button);
    assert.match(read,/more than once/,button);
    assert.match(read,/Available when checked/,button);assert.match(read,/Prepare application/,button);
    assert.doesNotMatch(read,/This posting is closed/,button);
  }
});

// A page whose readings after the first are answered by hand, in any order.
async function readings(refusal){
  const params={id:"engineer-example"},waiting=[];let held=false;
  const shown=change=>answer(200,{job:{...base,last_checked_at:at,verified_at:at,...change},match:evaluation,match_id:"m-1"});
  const page=mount("app/jobs/[id]/page.tsx",request=>{
    if(!request.startsWith("GET"))return answer(409,refusal);
    if(!request.startsWith("GET /jobs/"))return answer(200,me);
    return held?new Promise(resolve=>waiting.push(resolve)):shown({});
  },{params});
  await page.run();held=true;
  const settle=()=>new Promise(resolve=>setTimeout(resolve,50)),button=name=>page.find(n=>n.type==="button"&&n.props.children===name);
  return {page,params,waiting,shown,button,
    async press(name){button(name).props.onClick();await settle();return flat(await page.run())},
    async answer(at,with_){waiting[at](with_);await settle();return flat(await page.run())}};
}
const unavailable=()=>answer(500,{error:"Unavailable."});

test("reading a job's page again keeps an error that is not about its closing",async()=>{
  const p=await readings({error:"You already applied to this job."});
  await p.press("Prepare application");
  assert.match(await p.answer(0,unavailable()),/could not be read again/);
  await p.press("Try again");
  const text=await p.answer(1,p.shown({}));
  assert.doesNotMatch(text,/could not be read again/);assert.match(text,/You already applied to this job\./);
});

test("an older retry that ends first leaves the page busy with the newer one",async()=>{
  const p=await readings({error:"Not now."});
  await p.press("Prepare application");await p.answer(0,unavailable());
  const again=p.button("Try again").props.onClick;again();again();await p.page.run();
  assert.equal(p.waiting.length,3);
  await p.answer(1,unavailable());
  assert.ok(p.button("Try again").props.disabled);
  assert.match(await p.answer(2,p.shown({})),/Prepare application/);
  assert.ok(!p.button("Prepare application").props.disabled);
});

test("a first reading that ends after an action's own does not bring the older page back",async()=>{
  const p=await readings({error:"This posting has closed.",code:"job_closed"});
  // The address became the job's slug, so the page is read once more.
  p.params.id="j-1";await p.page.run();
  assert.equal(p.waiting.length,1);
  await p.press("Prepare application");
  assert.match(await p.answer(1,p.shown({closed_at:at,closed_reason:"its link now returns 404 Not Found"})),/No longer available/);
  const text=await p.answer(0,p.shown({}));
  assert.match(text,/No longer available/);assert.doesNotMatch(text,/Prepare application|Available when checked/);
});

test("of two readings of a job's page the later one asked for stands",async()=>{
  const settle=()=>new Promise(resolve=>setTimeout(resolve,50)),closed={closed_at:at,closed_reason:"its link now returns 404 Not Found"};
  let waiting=null;
  const shown=change=>answer(200,{job:{...base,last_checked_at:at,verified_at:at,...change},match:evaluation,match_id:"m-1"});
  const page=mount("app/jobs/[id]/page.tsx",request=>{
    if(!request.startsWith("GET"))return answer(409,{error:"Not now."});
    if(!request.startsWith("GET /jobs/"))return answer(200,me);
    return waiting?new Promise(resolve=>waiting.push(resolve)):shown({});
  });
  await page.run();
  const button=name=>page.find(n=>n.type==="button"&&n.props.children===name);
  const prepare=button("Prepare application").props.onClick;
  waiting=[];prepare();await settle();waiting[0](answer(500,{error:"Unavailable."}));await settle();await page.run();
  const again=button("Try again").props.onClick;
  // Pressed twice before the page could disable it.
  waiting=[];again();again();await settle();
  assert.equal(waiting.length,2);
  await page.run();assert.ok(button("Try again").props.disabled);
  waiting[1](shown(closed));await settle();waiting[0](shown({}));await settle();
  const text=flat(await page.run());
  assert.match(text,/No longer available/);assert.doesNotMatch(text,/Prepare application|Available when checked/);
  assert.ok(!page.find(n=>n.props?.disabled));
});

test("a posting closed by reports says that its link gave no answer",async()=>{
  const text=flat(await pages.job({...base,closed_at:at,closed_reason:"two people reported it is no longer available",last_checked_at:at,check_problem:"the site refuses automated checks"}).run());
  assert.ok(text.includes(`Last checked on ${moment(at)}, without an answer: the site refuses automated checks.`),text);
});

test("an address that is no web page, or withheld, is not linked",async()=>{
  for(const apply_url of ["javascript:alert(1)","data:text/html,x",""]){
    const page=pages.job({...base,apply_url,closed_at:at});
    assert.doesNotMatch(await page.run(),/Original posting/);
    assert.deepEqual(href(page),[]);
  }
});

test("a job's page says why it could not be verified and lists earlier closings",async()=>{
  const seen=flat(await pages.job({...base,last_checked_at:at,verified_at:before,check_problem:"the site asks to sign in"}).run());
  assert.match(seen,/last seen available on [^.]*\S+\s?\. The latest: the site asks to sign in/);
  assert.match(await pages.job({...base,last_checked_at:at,check_problem:"the site asks to sign in"}).run(),/No check has got an answer yet/);
  const again=flat(await pages.job(base,{earlier_closures:[{closed_at:before,reason:"its link now returns 404 Not Found",reopened_at:at}]}).run());
  assert.match(again,/Closed before and opened again/);
  assert.match(again,/its link now returns 404 Not Found/);
});
