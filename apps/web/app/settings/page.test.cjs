const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");
const {renderToStaticMarkup}=require("react-dom/server");

// Page files may export only what Next allows, so the test exports the
// helpers it needs from its own copy of the source.
function page({react={useState:initial=>[initial,()=>{}],useEffect:()=>{}},lib={}}={}){
  const source=fs.readFileSync(`${__dirname}/page.tsx`,"utf8")+"\nexport {Safety,SafetyBoundaries,healthSending};";
  const code=ts.transpileModule(source,{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
  const exports={};
  vm.runInNewContext(code,{exports,process,require(name){
    if(name==="react")return react;
    if(name==="@/lib/api")return {api:()=>Promise.reject(new Error("no api")),...lib};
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
function mount(component,lib){
  const slots=[],effects=[];let slot=0,mounted=false;
  const exports=page({lib,react:{
    useState(initial){const i=slot++;if(!(i in slots))slots[i]=initial;return [slots[i],v=>{slots[i]=v}]},
    useEffect(effect){if(!mounted)effects.push(effect)},
  }});
  const render=()=>{slot=0;return renderToStaticMarkup(exports[component]())};
  const first=render();mounted=true;effects.forEach(effect=>effect());
  return {first,render};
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
