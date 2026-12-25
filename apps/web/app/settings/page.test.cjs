const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");
const {renderToStaticMarkup}=require("react-dom/server");

// Page files may export only what Next allows, so the test exports the
// helpers it needs from its own copy of the source.
function page({react={useState:initial=>[initial,()=>{}],useEffect:()=>{}},lib={},modules={},confirm}={}){
  const source=fs.readFileSync(`${__dirname}/page.tsx`,"utf8")+"\nexport {Tokens,Safety,SafetyBoundaries,healthSending,GenerationMode,GenerationModeCard};";
  const code=ts.transpileModule(source,{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
  const exports={};
  vm.runInNewContext(code,{exports,process,URLSearchParams,confirm,URL,window:{location:{origin:"https://jobs.example.test",search:""}},require(name){
    if(name in modules)return modules[name];
    if(name==="react")return react;
    if(name==="@/lib/api")return {API:"http://localhost:8080/api",LOCAL_SERVER:"http://localhost:8080",api:()=>Promise.reject(new Error("no api")),token:()=>"session",...lib};
    if(name==="next/navigation"||name.startsWith("@/"))return new Proxy({},{get:()=>()=>null});
    return require(name);
  }});
  return exports;
}

function safety(sending){return renderToStaticMarkup(page().SafetyBoundaries({sending}))}

const approval=/approve/;
const limits=/No browser automation, no CAPTCHA bypass, and no LinkedIn or Indeed submission\./;

test("a server that sends says approved applications go to the employer's form",()=>{
  const html=safety(true);
  assert.match(html,/sends applications you approve in the outbox to the employer&#x27;s own form where JobPilot can fill it in; any other application comes back to you to send yourself\./);
  assert.match(html,/Nothing is sent without your approval\./);
  assert.match(html,approval);
  assert.match(html,limits);
  assert.doesNotMatch(html,/does not send/);
});

test("a server that does not send says sending is off",()=>{
  const html=safety(false);
  assert.match(html,/This server does not send applications\./);
  assert.match(html,/Sending is off unless the server enables it/);
  assert.match(html,approval);
  assert.match(html,limits);
});

test("while sending is unknown the text claims neither way",()=>{
  for(const sending of [null,undefined]){
    const html=safety(sending);
    assert.match(html,/Applications are sent only after you approve them in the outbox, and only when this server has sending enabled\./);
    assert.match(html,approval);
    assert.match(html,limits);
    assert.doesNotMatch(html,/does not send/);
    assert.doesNotMatch(html,/This server sends/);
    assert.doesNotMatch(html,/Sending is off/);
  }
});

test("only a boolean sending flag from health is believed",async()=>{
  const {healthSending}=page();
  assert.equal(await healthSending(Promise.resolve({sending:true})),true);
  assert.equal(await healthSending(Promise.resolve({sending:false})),false);
  assert.equal(await healthSending(Promise.reject(new Error("offline"))),null);
  for(const h of [{},{sending:"true"},{sending:1},{sending:null},null,"ok"])
    assert.equal(await healthSending(Promise.resolve(h)),null,JSON.stringify(h));
});

// mount runs a hook component the way React would for this test: state kept
// in slots across renders, effects run once after the first render.
function mount(component,lib,modules,props,confirm){
  const slots=[],effects=[];let slot=0,mounted=false;
  const exports=page({lib,modules,confirm,react:{
    useState(initial){const i=slot++;if(!(i in slots))slots[i]=initial;return [slots[i],v=>{slots[i]=v}]},
    useEffect(effect){if(!mounted)effects.push(effect)},
    useRef(current){const i=slot++;return slots[i]??={current}},
  }});
  let tree;const render=()=>{slot=0;tree=exports[component](props);return renderToStaticMarkup(tree)};
  const first=render();mounted=true;effects.forEach(effect=>effect());
  const search=(node,match)=>Array.isArray(node)?node.map(child=>search(child,match)).find(Boolean):node?.props&&(match(node)?node:search(node.props.children,match));
  const find=match=>search(tree,match);
  const click=label=>{const button=find(n=>n.type==="button"&&n.props.children===label);assert.ok(!button.props.disabled,`${label} can be clicked`);button.props.onClick()};
  return {first,render,find,click};
}

function deferred(){let resolve,reject;const promise=new Promise((a,b)=>{resolve=a;reject=b});return {promise,resolve,reject}}
const settle=()=>new Promise(resolve=>setImmediate(resolve));
const neutral=/only when this server has sending enabled\./;

test("Safety is neutral until health answers, then follows its sending flag",async()=>{
  const cases=[
    [d=>d.resolve({sending:true}),/This server sends applications you approve/],
    [d=>d.resolve({sending:false}),/This server does not send applications\./],
    [d=>d.reject(new Error("offline")),neutral],
    [d=>d.resolve({sending:"yes"}),neutral],
    [d=>d.resolve(null),neutral],
  ];
  for(const [answer,want] of cases){
    const health=deferred();const paths=[];
    const view=mount("Safety",{api:path=>{paths.push(path);return health.promise}});
    assert.deepEqual(paths,["/health"]);
    assert.match(view.first,neutral);
    assert.doesNotMatch(view.first,/does not send/);
    await settle();
    assert.match(view.render(),neutral,"still neutral while health is pending");
    answer(health);await settle();
    const html=view.render();
    assert.match(html,want,String(answer));
    if(want===neutral){assert.doesNotMatch(html,/does not send/);assert.doesNotMatch(html,/This server sends/)}
  }
});

function card(ai){return renderToStaticMarkup(page().GenerationModeCard({ai}))}

test("Generation mode says what writes the drafts",()=>{
  const on=card({enabled:true,provider:"cli/model-a",backup:"ollama/model-b"});
  assert.match(on,/Drafts are written by cli\/model-a, with ollama\/model-b as the backup/);
  assert.match(on,/templates write them when the provider fails or a call budget runs out/);
  assert.doesNotMatch(on,/OFFLINE-SAFE|Deterministic templates are active/);
  assert.doesNotMatch(card({enabled:true,provider:"cli/model-a",backup:""}),/backup/);
  const off=card({enabled:false,provider:"disabled",backup:""});
  assert.match(off,/Deterministic templates are active/);
  assert.match(off,/OFFLINE-SAFE/);
  assert.match(card(undefined),/Checking the AI provider/);
  assert.match(card(null),/Could not read the AI provider&#x27;s status/);
  for(const ai of [undefined,null])assert.doesNotMatch(card(ai),/OFFLINE-SAFE|Deterministic templates are active|Drafts are written by/);
});

test("Generation mode reads the AI status",async()=>{
  const paths=[];
  const view=mount("GenerationMode",{api:path=>{paths.push(path);return Promise.resolve({enabled:true,provider:"cli/model-a",backup:""})}});
  assert.deepEqual(paths,["/ai/status"]);
  assert.match(view.first,/Checking the AI provider/);
  await settle();
  assert.match(view.render(),/Drafts are written by cli\/model-a/);
});

test("a new token is shown once to copy, with a connector template no shell runs as it is",async()=>{
  const token="jpat_example",copied=[],asked=[];
  const ui=new Proxy({CopyButton:({text})=>{copied.push(text);return null}},{get:(known,name)=>known[name]||(()=>null)});
  const view=mount("Tokens",{api:(path,options)=>{if(options)asked.push([path,options.method,JSON.parse(options.body)]);return Promise.resolve(options?{token,agent_token:{}}:[])}},{"@/components/UI":ui},{policy:"write"});
  await settle();
  assert.doesNotMatch(view.render(),/claude mcp add/);
  view.find(n=>n.type==="input").props.onChange({target:{value:"Example"}});view.render();
  view.click("Create token");await settle();
  assert.deepEqual(asked,[["/tokens","POST",{name:"Example",scopes:["read"],expires_in_days:0}]]);
  copied.length=0;
  const text=view.render().replace(/<[^>]*>/g,"").replaceAll("&lt;","<").replaceAll("&gt;",">");
  assert.deepEqual(copied,[token]);
  assert.equal(text.split(token).length,2,"the token stands alone, outside the template");
  // Ending in a placeholder's ">" makes the line a syntax error in sh, PowerShell and cmd.
  assert.equal(view.render().match(/<code[^>]*>(claude mcp add.*?)<\/code>/)[1].replace(/<[^>]*>/g,""),
    "claude mcp add --scope user jobpilot -e JOBPILOT_TOKEN=&lt;token&gt; -- &lt;path to jobpilot-mcp&gt;");
  assert.equal(text.split("claude mcp add").length,2);
  assert.match(text,/first connector/);
  assert.match(text,/already registered, replace the token in it/);
  assert.match(text,/JOBPILOT_TOKEN_FILE/);
  view.render();view.click("Done");
  assert.ok(!view.render().includes(token));
});

const template=async API=>{
  const view=mount("Tokens",{API,api:(path,options)=>Promise.resolve(options?{token:"jpat_example",agent_token:{}}:[])},{"@/components/UI":new Proxy({},{get:()=>()=>null})},{policy:"write"});
  await settle();
  view.find(n=>n.type==="input").props.onChange({target:{value:"Example"}});view.render();
  view.click("Create token");await settle();
  return view.render().replace(/<[^>]*>/g,"");
};

test("the connector template names this server's address unless it is the connector's own default",async()=>{
  for(const [API,want] of [
    ["http://localhost:8080/api",""],["http://localhost:8080/api/",""],["http://localhost:8080",""],
    ["/api","https://jobs.example.test"],
    ["https://api.example.test/api","https://api.example.test"],
    ["https://jobs.example.test:8443/pilot/api","https://jobs.example.test:8443/pilot"],
    ["https://jobs.example.test/team/api/api","https://jobs.example.test/team/api/api"],
  ]){
    const text=await template(API);
    assert.ok(text.includes(`-e JOBPILOT_TOKEN=&lt;token&gt;${want&&` -e JOBPILOT_API_URL=${want}`} -- &lt;path to jobpilot-mcp&gt;`),`${API}: ${text}`);
    assert.equal(text.includes(`address, ${want}, in JOBPILOT_API_URL`),want!=="",API);
  }
});

test("an address a shell could read as more than text stays out of the command",async()=>{
  for(const path of ["research&development","a$HOME","it's","a;b","a(b)","a%20b","a`b"]){
    const text=await template(`https://jobs.example.test/${path}/api`);
    const command=text.slice(text.indexOf("claude mcp add"),text.indexOf("jobpilot-mcp&gt;"));
    assert.match(command,/ -e JOBPILOT_API_URL=&lt;this server(&#x27;|')s address&gt; -- /,path);
    assert.ok(!command.includes("jobs.example.test"),path);
    assert.match(text,/address, https:\/\/jobs\.example\.test\/.+, in JOBPILOT_API_URL/,path);
  }
});

test("the web app's default address is the connector's",()=>{
  const exports={};
  vm.runInNewContext(ts.transpileModule(fs.readFileSync(`${__dirname}/../../lib/api.ts`,"utf8"),{compilerOptions:{module:ts.ModuleKind.CommonJS}}).outputText,{exports,process:{env:{}}});
  assert.equal(exports.API,`${exports.LOCAL_SERVER}/api`);
  assert.match(fs.readFileSync(`${__dirname}/../../../mcp/main.go`,"utf8"),new RegExp(`^\\s*BaseURL:\\s+env\\("JOBPILOT_API_URL", "${exports.LOCAL_SERVER}"\\),$`,"m"));
});

const ui=new Proxy({ErrorMessage:({message})=>message,Field:({label,children})=>[label,children]},{get:(known,name)=>known[name]||(()=>null)});
const old={id:"t-1",name:"Old laptop",token_prefix:"abcd",scopes:["read"]};
// The token section of a member while the policy is off, over a list that shrinks as tokens are revoked.
async function tokensOff(list,{agree=true,revoke=()=>{}}={}){
  const sent=[],asked=[];
  const view=mount("Tokens",{api:async(path,options)=>{
    sent.push(`${options?.method||"GET"} ${path}`);
    if(options){revoke();list=list.filter(t=>path!==`/tokens/${t.id}`);return null}
    if(list instanceof Error)throw list;
    return list;
  }},{"@/components/UI":ui},{policy:"off"},question=>{asked.push(question);return agree});
  assert.equal(view.first,"","nothing shows before the list is read");
  await settle();
  return {...view,sent,asked};
}

test("with agent tokens turned off a member still sees and revokes the ones made before",async()=>{
  const view=await tokensOff([old,{...old,id:"t-2",name:"Old script"},{...old,id:"t-3",name:"Gone",revoked_at:"2026-01-02T00:00:00Z"}]);
  let html=view.render();
  assert.match(html,/turned off for your account on this server/);
  for(const shown of [/Old laptop/,/Old script/,/jpat_abcd/])assert.match(html,shown);
  for(const absent of [/Gone/,/Create token/,/<input/,/<select/,/A token can be revoked at any time/])assert.doesNotMatch(html,absent);
  view.click("Revoke");await settle();html=view.render();
  assert.match(view.asked[0],/Revoke "Old laptop"\? It stays unusable even if agent tokens are turned on again/);
  assert.doesNotMatch(html,/Old laptop/);
  assert.match(html,/Old script/);
  view.click("Revoke");await settle();
  assert.equal(view.render(),"","the section goes with the last token");
  assert.deepEqual(view.sent,["GET /tokens","DELETE /tokens/t-1","GET /tokens","DELETE /tokens/t-2","GET /tokens"]);
});

test("with agent tokens turned off and none left to revoke the section is hidden",async()=>{
  for(const list of [[],[{...old,revoked_at:"2026-01-02T00:00:00Z"}]])assert.equal((await tokensOff(list)).render(),"");
});

test("with agent tokens turned off a list that failed, or a token not revoked, is not hidden",async()=>{
  const unread=(await tokensOff(new Error("Unexpected server response"))).render();
  assert.match(unread,/Unexpected server response/);
  assert.doesNotMatch(unread,/Create token|No active tokens/);
  const refused=await tokensOff([old],{revoke:()=>{throw new Error("Token not found.")}});
  refused.render();refused.click("Revoke");await settle();
  assert.match(refused.render(),/Token not found\..*Old laptop/s);
  const kept=await tokensOff([old],{agree:false});
  kept.render();kept.click("Revoke");await settle();
  assert.match(kept.render(),/Old laptop/);
  assert.deepEqual(kept.sent,["GET /tokens"]);
});

test("while agent tokens are allowed the form stays, with and without tokens",async()=>{
  for(const [policy,access] of [["read",false],["write",true]])for(const list of [[],[old]]){
    const view=mount("Tokens",{api:async()=>list},{"@/components/UI":ui},{policy});await settle();
    const html=view.render();
    assert.match(html,/Create token/);
    assert.equal(html.includes("Read and write"),access,policy);
    assert.equal(html.includes("No active tokens."),!list.length);
    assert.equal(html.includes("Old laptop"),!!list.length);
    assert.doesNotMatch(html,/turned off/);
  }
});

test("Settings shows the token section to every account whose rights are known",()=>{
  const wide={admin:false,roles:true,email:"member@example.test",email_verified:true,verification_required:false};
  const sections=me=>{
    const found=[];
    const tree=page({modules:{"@/components/useMe":{useMe:()=>me}}}).default();
    (function walk(n){if(Array.isArray(n))return n.forEach(walk);if(!n?.props)return;if(n.type?.name==="Tokens")found.push(n.props.policy);walk(n.props.children)})(tree);
    return found;
  };
  for(const policy of ["off","read","write"])assert.deepEqual(sections({...wide,agent_tokens:policy}),[policy]);
  assert.deepEqual(sections(null),[]);
});

function memberDrafts(){
  const code=ts.transpileModule(fs.readFileSync(`${__dirname}/../../components/MemberDrafts.tsx`,"utf8"),{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
  const exports={};
  vm.runInNewContext(code,{exports,require});
  return exports;
}

test("a member's settings say where their drafts come from; an admin's do not",()=>{
  const me={admin:false,roles:true,agent_tokens:"off",email:"member@example.test",email_verified:true,verification_required:false};
  const render=who=>mount("default",{api:()=>Promise.reject(new Error("no api"))},{
    "@/components/useMe":{useMe:()=>who},
    "@/components/MemberDrafts":memberDrafts(),
    "@/components/Shell":{Shell:({children})=>children},
  }).first;
  const member=render(me);
  assert.match(member,/<h2 class="font-semibold">Drafts<\/h2>/);
  assert.match(member,/written from your profile with fixed templates/);
  assert.match(member,/ask this server&#x27;s admin to allow them/);
  assert.doesNotMatch(member,/Generation mode/);
  const admin=render({...me,admin:true});
  assert.doesNotMatch(admin,/>Drafts</);
  assert.match(admin,/Generation mode/);
});
