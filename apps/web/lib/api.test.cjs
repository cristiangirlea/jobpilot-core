const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");

// The API client over real responses.
function client(respond){
  const exports={};
  vm.runInNewContext(ts.transpileModule(fs.readFileSync(`${__dirname}/api.ts`,"utf8"),{compilerOptions:{module:ts.ModuleKind.CommonJS}}).outputText,
    {exports,process:{env:{}},Headers,Error,fetch:async()=>respond()});
  return exports;
}
const page="<!doctype html><title>Sign in to the network</title>";
const unreadable={message:"Unexpected server response"};

test("a successful answer that is not JSON is an error, not data",async()=>{
  for(const [status,body] of [[200,page],[201,page],[200,""],[200,'{"items":['],[202,"ok"]]){
    await assert.rejects(client(()=>new Response(body,{status})).api("/jobs"),unreadable,`${status} ${body}`);
    await assert.rejects(client(()=>new Response(body,{status})).apiPage("/jobs"),unreadable,`${status} ${body}`);
  }
});

test("an answer without content is null, and an empty page",async()=>{
  const {api,apiPage}=client(()=>new Response(null,{status:204}));
  assert.equal(await api("/skills/1",{method:"DELETE"}),null);
  const list=await apiPage("/jobs");
  assert.deepEqual([list.items.length,list.total],[0,0]);
});

test("readable answers are returned as they are, one with an error field too",async()=>{
  for(const body of [[],{},null,0,{error:"Unexpected server response"}])
    assert.deepEqual(await client(()=>Response.json(body)).api("/any"),body);
});

test("a failed request keeps its message and code",async()=>{
  const failing=(body,status)=>client(()=>typeof body==="string"?new Response(body,{status}):Response.json(body,{status})).api("/any");
  await assert.rejects(failing({error:"Not saved.",code:"not_rescored"},409),{message:"Not saved.",code:"not_rescored"});
  await assert.rejects(failing({},500),{message:"Request failed (500)"});
  await assert.rejects(failing(null,500),{message:"Request failed (500)"});
  await assert.rejects(failing(page,502),unreadable);
});

test("a refused session is ended, unless another one has taken its place",async()=>{
  for(const [now,left,moved] of [["first",undefined,"/login"],["second","second",""],[undefined,undefined,""]]){
    const exports={},kept={jobpilot_token:"first"},window={location:{href:""},dispatchEvent(){}};
    const localStorage={getItem:key=>kept[key]??null,removeItem:key=>{delete kept[key]}};
    vm.runInNewContext(ts.transpileModule(fs.readFileSync(`${__dirname}/api.ts`,"utf8"),{compilerOptions:{module:ts.ModuleKind.CommonJS}}).outputText,
      {exports,process:{env:{}},Headers,Error,window,localStorage,fetch:async(_url,{headers})=>{
        assert.equal(headers.get("Authorization"),"Bearer first");
        if(now)kept.jobpilot_token=now;else delete kept.jobpilot_token;
        return Response.json({error:"unauthorized"},{status:401});
      }});
    await assert.rejects(exports.api("/me"),{message:"Session expired"});
    assert.deepEqual([kept.jobpilot_token,window.location.href],[left,moved],`now ${now}`);
  }
});
