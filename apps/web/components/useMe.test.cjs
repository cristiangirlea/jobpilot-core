const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");
const {mount,answer,settle}=require("../app/mount.cjs");

const waiting={admin:false,roles:true,agent_tokens:"off",email:"admin@example.test",email_verified:false,verification_required:true};
const verified={...waiting,admin:true,agent_tokens:"write",email_verified:true};
const banner=/Verify your email address to run discovery/;
const asks=page=>page.sent.filter(r=>r==="GET /me").length;
const others=page=>page.sent.filter(r=>!/^GET \/(me|notifications\?limit=1)$/.test(r));

// serve answers GET /me with what who() returns now, and everything else with an empty list.
const serve=who=>request=>request==="GET /me"?who():answer(200,request==="GET /notifications?limit=1"?{open:0,items:[]}:[]);
const settings="app/settings/page.tsx";

test("an address verified in another tab shows on return: no banner, and the admin's controls",async()=>{
  let me=waiting;
  const page=mount(settings,request=>request!=="GET /invites"?serve(()=>answer(200,me))(request):me.admin?answer(200,[]):answer(403,{error:"Only an admin of this server can manage invites."}));
  let shown=await page.run();
  assert.match(shown,banner);
  for(const absent of [/Discovery/,/Generation mode/,/Create token/,/Invites/])assert.doesNotMatch(shown,absent);
  me=verified;
  assert.match(await page.run(),banner,"nothing tells the page before it has the focus again");
  page.fire("focus");await settle();shown=await page.run();
  assert.doesNotMatch(shown,banner);
  for(const present of [/Discovery/,/Generation mode/,/Create token/,/Invites/])assert.match(shown,present);
  assert.equal(page.sent.filter(r=>r==="GET /invites").length,1,"not asked for as a member");
});

test("returning asks once for the whole page and loads nothing else again",async()=>{
  const page=mount("app/discovery/page.tsx",serve(()=>answer(200,verified)));
  await page.run();
  const loaded=others(page);
  assert.equal(asks(page),1);
  assert.ok(loaded.length>1);
  page.fire("focus");await settle();await page.run();
  assert.equal(asks(page),2);
  assert.deepEqual(others(page),loaded);
  page.leave();page.fire("focus");await settle();
  assert.equal(asks(page),2,"a page that was left asks no more");
});

test("an account that cannot be read on return stays as it was, and a failed one recovers",async()=>{
  for(const failed of [answer(500,{error:"No."}),answer(200)]){
    let now=answer(200,verified);
    const page=mount(settings,serve(()=>now));
    await page.run();
    now=failed;page.fire("focus");await settle();
    assert.match(await page.run(),/Generation mode/);

    for(const recover of [async page=>{page.fire("focus");await settle();return page.run()},page=>page.follow("app/discovery/page.tsx")]){
      now=failed;
      const broken=mount("app/discovery/page.tsx",serve(()=>now));
      assert.match(await broken.run(),/Could not check what this account may use/);
      now=answer(200,verified);
      assert.doesNotMatch(await recover(broken),/Could not check what this account may use/);
    }
  }
});

test("only the newest answer counts, whichever arrives last",async()=>{
  for(const failed of [false,true]){
    const held=[];
    const page=mount(settings,serve(()=>new Promise(resolve=>held.push(resolve))));
    await page.run();
    page.fire("focus");page.fire("focus");
    held[2](answer(200,verified));await settle();
    held[1](answer(200,waiting));await settle();
    held[0](failed?answer(500,{error:"No."}):answer(200,waiting));await settle();
    const shown=await page.run();
    assert.equal(held.length,3);
    assert.doesNotMatch(shown,banner);
    assert.match(shown,/Generation mode/);
    assert.match(await page.follow(settings),/Generation mode/);
    assert.equal(held.length,3,"the next page uses the newest answer too");
  }
});

test("a first answer that comes late undoes nothing where React runs effects twice",async()=>{
  for(const late of [answer(200,waiting),answer(500,{error:"No."})]){
    const held=[];
    const page=mount(settings,serve(()=>new Promise(resolve=>held.push(resolve))),{strict:true});
    await page.run();
    assert.equal(held.length,1);
    page.fire("focus");
    held[1](answer(200,verified));assert.match(await page.run(),/Generation mode/);
    held[0](late);
    const shown=await page.run();
    assert.match(shown,/Generation mode/);
    assert.doesNotMatch(shown,banner);
  }
});

test("an admin whose first reading failed, or never came, gets the invites on return",async()=>{
  for(const first of [answer(500,{error:"No."}),new Promise(()=>{})]){
    let me=first,admin=false;
    const page=mount(settings,request=>request!=="GET /invites"?serve(()=>me)(request):admin?answer(200,[]):answer(403,{error:"Only an admin of this server can manage invites."}));
    assert.doesNotMatch(await page.run(),/Invites/);
    me=answer(200,verified);admin=true;page.fire("focus");await settle();
    assert.match(await page.run(),/Invites/);
  }
});

test("the invites shown are the newest answer, and an old failure is gone with it",async()=>{
  const invite=note=>({id:note,note,code_prefix:"x",created_at:"2026-01-01T00:00:00Z",expires_at:"2099-01-01T00:00:00Z"});
  for(const [first,gone] of [[answer(200,[invite("Older list")]),/Older list/],[answer(500,{error:"Older failure."}),/Older failure/]])
    for(const late of [true,false]){
      let me=answer(500,{error:"No."});const held=[];
      const page=mount(settings,request=>request==="GET /invites"?new Promise(resolve=>held.push(resolve)):serve(()=>me)(request));
      await page.run();
      if(!late){held[0](first);assert.match(await page.run(),gone)}
      me=answer(200,verified);page.fire("focus");await page.run();
      assert.equal(held.length,2);
      held[1](answer(200,[invite("Newer list")]));assert.match(await page.run(),/Newer list/);
      if(late)held[0](first);
      const shown=await page.run();
      assert.match(shown,/Newer list/);
      assert.doesNotMatch(shown,gone);
    }
});

test("the invites being read says nothing about one that could not be made",async()=>{
  let me=answer(500,{error:"No."});
  const page=mount(settings,request=>request==="POST /invites"?answer(400,{error:"Not made."}):serve(()=>me)(request));
  await page.run();
  page.find(n=>n.type==="button"&&n.props.children==="Create invite").props.onClick();await settle();
  me=answer(200,verified);page.fire("focus");
  assert.match(await page.run(),/Not made\./);
});

test("an invite link just created survives the account being read at last",async()=>{
  let me=answer(500,{error:"No."});
  const code="jpi_example",page=mount(settings,request=>
    request==="GET /me"?me:request==="POST /invites"?answer(200,{code,invite:{}}):answer(200,request==="GET /notifications?limit=1"?{open:0}:[]));
  await page.run();
  page.find(n=>n.type==="button"&&n.props.children==="Create invite").props.onClick();await settle();
  assert.match(await page.run(),/invite=jpi_example/);
  me=answer(200,verified);page.fire("focus");await settle();
  const shown=await page.run();
  assert.match(shown,/Generation mode/);
  assert.match(shown,/invite=jpi_example/);
});

test("a first answer that comes after someone else signed in, or out, asks for nothing",async()=>{
  for(const now of ["another session",undefined])
    for(const late of [answer(200,{...waiting,email_verified:true}),answer(200,waiting),answer(200,verified),answer(500,{error:"No."})]){
      let arrive;
      const page=mount(settings,serve(()=>new Promise(resolve=>{arrive=()=>resolve(late)})));
      await page.run();
      const sent=page.sent.length;
      if(now)page.kept.jobpilot_token=now;else delete page.kept.jobpilot_token;
      arrive();
      assert.doesNotMatch(await page.run(),/Agent tokens|Invites|Generation mode/);
      assert.deepEqual(page.sent.slice(sent),[]);
    }
});

test("a first answer that fails after someone else signed in, or out, is not theirs to see",async()=>{
  for(const now of ["session","another session",undefined]){
    let arrive;
    const page=mount("app/discovery/page.tsx",serve(()=>new Promise(resolve=>{arrive=()=>resolve(answer(500,{error:"No."}))})));
    await page.run();
    if(now)page.kept.jobpilot_token=now;else delete page.kept.jobpilot_token;
    arrive();
    assert.equal(/Could not check what this account may use/.test(await page.run()),now==="session",`now ${now}`);
  }
});

test("a return whose answer comes after the next page's own reading changes nothing",async()=>{
  const held=[];
  const page=mount(settings,serve(()=>new Promise(resolve=>held.push(resolve))));
  await page.run();held[0](answer(500,{error:"No."}));await page.run();
  page.fire("focus");
  await page.follow(settings);
  held[2](answer(200,verified));assert.match(await page.run(),/Generation mode/);
  held[1](answer(200,waiting));await settle();
  assert.match(await page.run(),/Generation mode/);
  assert.match(await page.follow(settings),/Generation mode/);
  assert.equal(held.length,3);
});

test("someone who signed in from another tab does not lend this page their rights",async()=>{
  const held=[];
  const page=mount(settings,serve(()=>new Promise(resolve=>held.push(resolve))));
  await page.run();
  assert.ok(!page.sent.includes("GET /invites"),"not before it is known who asks");
  held[0](answer(200,{...waiting,email_verified:true}));await page.run();
  page.fire("focus");page.kept.jobpilot_token="another session";
  held[1](answer(200,verified));await settle();
  assert.doesNotMatch(await page.run(),/Generation mode/);
  page.fire("focus");delete page.kept.jobpilot_token;page.fire("focus");await settle();
  assert.equal(held.length,2,"nor is their account, or none, asked for");
});

test("parts of a page shown for different sessions each keep their own account",async()=>{
  const uses=[],exports={},listeners=new Set();let session="first",now={...waiting};
  const react={useState:()=>{const use={};uses.push(use);return [undefined,me=>{use.me=me}]},useEffect:run=>{uses.at(-1).leave=run()}};
  const code=ts.transpileModule(fs.readFileSync(`${__dirname}/useMe.ts`,"utf8"),{compilerOptions:{module:ts.ModuleKind.CommonJS}}).outputText;
  vm.runInNewContext(code,{exports,window:{addEventListener:(_type,run)=>listeners.add(run),removeEventListener:(_type,run)=>listeners.delete(run)},
    require:name=>name==="react"?react:{token:()=>session,api:async()=>now}});
  exports.useMe();await settle();
  session="second";now={...verified};exports.useMe();await settle();
  assert.deepEqual(uses.map(use=>use.me.admin),[false,true]);
  now={...verified,email:"second@example.test"};
  assert.equal(listeners.size,1);
  listeners.forEach(run=>run());await settle();
  assert.deepEqual(uses.map(use=>use.me.email),["admin@example.test","second@example.test"]);
  uses[0].leave();assert.equal(listeners.size,1);
  uses[1].leave();assert.equal(listeners.size,0,"the last to leave stops listening");
});

test("a failed account is not taken over by another tab's either, nor asked for once signed out",async()=>{
  for(const session of ["another session",undefined]){
    let now=answer(500,{error:"No."});
    const page=mount("app/discovery/page.tsx",serve(()=>now));
    await page.run();
    now=answer(200,verified);
    if(session)page.kept.jobpilot_token=session;else delete page.kept.jobpilot_token;
    page.fire("focus");await settle();
    assert.match(await page.run(),/Could not check what this account may use/);
    assert.equal(asks(page),1);
  }
});

test("verifying on the same page makes the next one read the account again",async()=>{
  for(const [result,expected] of [[answer(200,{status:"verified"}),2],[answer(400,{error:"This link has expired."}),1]]){
    let me=waiting;
    const page=mount(settings,request=>{
      if(request!=="POST /auth/verify-email")return serve(()=>answer(200,me))(request);
      if(result.ok)me=verified;
      return result;
    },{hash:"#token=t"});
    assert.match(await page.run(),banner);
    assert.match(await page.follow("app/verify-email/page.tsx"),result.ok?/Your email address is verified/:/This link has expired/);
    const shown=await page.follow(settings);
    assert.equal(asks(page),expected);
    assert.equal(banner.test(shown),!result.ok);
  }
});
