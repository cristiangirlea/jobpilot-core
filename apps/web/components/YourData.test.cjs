const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer,settle}=require("../app/mount.cjs");

const member={admin:false,roles:true,agent_tokens:"off",email:"Member@example.test",email_verified:true,verification_required:false};
const file={ok:true,status:200,headers:{get:name=>name==="Content-Type"?"application/json":null},blob:async()=>"the file"};

// Settings over an API that answers the two account routes with respond.
// asked runs when the page asks for its account, before this section is shown.
async function settings(respond,me=member,asked=()=>{}){
  const saved=[],revoked=[];
  const page=mount("app/settings/page.tsx",(request,body)=>request==="GET /me"?(asked(page),me?answer(200,me):answer(500,{error:"No account."})):/ \/account(\/export)?$/.test(request)?respond(request,body):answer(404,{error:"Not here."}),
    {globals:{URL:{createObjectURL:blob=>`blob:${blob}`,revokeObjectURL:url=>revoked.push(url)}},createElement:()=>{const link={click:()=>saved.push([link.href,link.download])};return link}});
  let shown=await page.run();
  const button=label=>page.find(n=>n.type==="button"&&n.props.children===label);
  return {page,saved,revoked,button,first:shown,sent:()=>page.sent.filter(r=>/ \/account(\/export)?$/.test(r)),
    async type(email){page.find(n=>n.props?.type==="email").props.onChange({target:{value:email}});return page.run()},
    async click(label,times=1){const {onClick}=button(label).props;for(let i=0;i<times;i++)onClick();await settle();return page.run()}};
}

test("downloading saves the whole answer as a file, once for a double click",async()=>{
  const view=await settings(()=>file);
  await view.click("Download my data",2);
  assert.deepEqual(view.sent(),["GET /account/export"]);
  assert.deepEqual(view.saved,[["blob:the file","jobpilot-data.json"]]);
  assert.deepEqual(view.revoked,["blob:the file"]);
  await view.click("Download my data");
  assert.equal(view.saved.length,2,"it can be downloaded again");
});

test("a download that failed, was cut off or is no data says so and saves nothing",async()=>{
  for(const [response,expected] of [
    [answer(429,{error:"A download is already running."}),"A download is already running."],
    [answer(500,{}),"Download failed (500)"],
    [answer(200),"Unexpected server response"],
    [{...file,blob:async()=>{throw new TypeError("network error")}},"The download was cut off, so nothing was saved. Try again."],
  ]){
    const view=await settings(()=>response),shown=await view.click("Download my data");
    assert.ok(shown.includes(expected),`${expected}: ${shown}`);
    assert.deepEqual(view.saved,[]);
    assert.ok(!view.button("Download my data").props.disabled,"it can be tried again");
  }
});

test("the account is deleted only once its email is typed, with one request",async()=>{
  const bodies=[],view=await settings((_request,body)=>{bodies.push(body);return answer(204)});
  assert.match(view.first,/This cannot be undone\./);
  for(const typed of ["","member@example.tes","other@example.test"]){
    await view.type(typed);
    assert.ok(view.button("Delete my account").props.disabled,typed);
    await view.click("Delete my account");
  }
  assert.deepEqual(view.sent(),[]);
  await view.type(" member@EXAMPLE.test ");
  assert.ok(!view.button("Delete my account").props.disabled);
  await view.click("Delete my account",2);
  assert.deepEqual(view.sent(),["DELETE /account"]);
  assert.deepEqual(bodies.map(x=>JSON.parse(x)),[{email:" member@EXAMPLE.test "}]);
  assert.equal(view.page.kept.jobpilot_token,undefined);
  assert.deepEqual(view.page.moved,["/login"]);
});

test("a refused deletion keeps the session, says why and can be tried again",async()=>{
  let refuse=true;
  const view=await settings(()=>refuse?answer(503,{error:"Your account is busy."}):answer(204));
  await view.type("member@example.test");
  assert.match(await view.click("Delete my account"),/Your account is busy\./);
  assert.equal(view.page.kept.jobpilot_token,"session");
  assert.deepEqual(view.page.moved,[]);
  refuse=false;
  await view.click("Delete my account");
  assert.deepEqual(view.page.moved,["/login"]);
});

test("a deletion leaves alone a session another tab signed in with meanwhile",async()=>{
  let view;
  view=await settings(()=>{view.page.kept.jobpilot_token="someone else's";return answer(204)});
  await view.type("member@example.test");
  await view.click("Delete my account");
  assert.deepEqual(view.sent(),["DELETE /account"]);
  assert.equal(view.page.kept.jobpilot_token,"someone else's");
  assert.deepEqual(view.page.moved,["/login"]);
});

test("a page left open for one account does nothing to the one another tab signed in as",async()=>{
  const refused=/signed in as someone else, or signed out, in another tab/;
  for(const now of ["someone else's",undefined]){
    const view=await settings(()=>file);
    await view.type("member@example.test");
    if(now)view.page.kept.jobpilot_token=now;else delete view.page.kept.jobpilot_token;
    assert.match(await view.click("Download my data"),refused);
    assert.match(await view.click("Delete my account"),refused);
    assert.deepEqual([view.sent(),view.saved,view.page.moved],[[],[],[]]);
    assert.equal(view.page.kept.jobpilot_token,now);
  }
});

test("a download that ends after another tab changed the account is not saved",async()=>{
  let view;
  view=await settings(()=>({...file,blob:async()=>{view.page.kept.jobpilot_token="someone else's";return "the file"}}));
  assert.match(await view.click("Download my data"),/signed in as someone else/);
  assert.deepEqual([view.sent(),view.saved],[["GET /account/export"],[]]);
});

test("a page whose account changed before this section was shown does nothing either",async()=>{
  const view=await settings(()=>file,member,page=>{page.kept.jobpilot_token="someone else's"});
  assert.match(await view.click("Download my data"),/signed in as someone else/);
  assert.deepEqual([view.sent(),view.saved],[[],[]]);
});

test("only an admin is told that discovery sources and invites go too",async()=>{
  assert.doesNotMatch((await settings(()=>file)).first,/discovery sources and schedule/);
  assert.match((await settings(()=>file,{...member,admin:true})).first,/Your discovery sources and schedule, and the invites you created, go too\./);
});

test("an account that could not be read cannot be deleted by leaving the email empty",async()=>{
  const view=await settings(()=>answer(204),null);
  assert.match(view.first,/could not be read, so it cannot be deleted/);
  assert.ok(view.button("Delete my account").props.disabled);
  await view.click("Delete my account");
  assert.deepEqual(view.sent(),[]);
});

test("Settings, login and sign-up lead to the privacy page",async()=>{
  for(const file of ["app/settings/page.tsx","app/login/page.tsx","app/register/page.tsx"]){
    const page=mount(file,request=>request==="GET /me"?answer(200,member):answer(404,{error:"Not here."}));
    await page.run();
    assert.ok(page.find(n=>n.props?.href==="/privacy"),file);
  }
});

test("the CV page asks to leave special-category data out, with and without CVs",async()=>{
  for(const list of [[],[{id:"x-1",kind:"base",filename:"example.md",format:"md",size_bytes:2048,approved:false}]]){
    const page=mount("app/cv/page.tsx",request=>answer(200,request==="GET /cv"?list:member));
    assert.match(await page.run(),/leave out special-category data, such as health or religion, and your photo and birth date/);
  }
});
