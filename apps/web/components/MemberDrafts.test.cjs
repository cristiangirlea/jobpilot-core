const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");

function load(){
  const code=ts.transpileModule(fs.readFileSync(`${__dirname}/MemberDrafts.tsx`,"utf8"),{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
  const exports={};
  vm.runInNewContext(code,{exports,require(name){
    if(name==="react/jsx-runtime")return {jsx:(type,props)=>({type,props}),jsxs:(type,props)=>({type,props})};
    return require(name);
  }});
  return exports;
}
const {memberDraftsText,MemberDraftsNote}=load();
const me=(over)=>({admin:false,roles:true,agent_tokens:"write",email:"member@example.test",email_verified:true,verification_required:false,...over});

test("a member is told drafts come from the templates and how to bring an assistant",()=>{
  const text=memberDraftsText(me());
  assert.match(text,/written from your profile with fixed templates/);
  assert.match(text,/kept for its admin/);
  assert.match(text,/MCP server with an agent token from Settings/);
  assert.equal(MemberDraftsNote({me:me()}).props.children,text);
});

test("a member without agent tokens is told to ask the admin for them",()=>{
  const text=memberDraftsText(me({agent_tokens:"off"}));
  assert.match(text,/MCP server/);
  assert.match(text,/ask this server's admin to allow them/);
  assert.doesNotMatch(text,/from Settings/);
});

test("a member with read-only tokens is pointed to Settings like one with write tokens",()=>{
  assert.equal(memberDraftsText(me({agent_tokens:"read"})),memberDraftsText(me()));
});

test("admins, servers without roles and an unknown account see nothing",()=>{
  for(const who of [me({admin:true}),me({roles:false,admin:true}),null,undefined]){
    assert.equal(memberDraftsText(who),"");
    assert.equal(MemberDraftsNote({me:who}),null);
  }
});
