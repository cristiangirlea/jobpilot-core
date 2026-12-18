const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");

// text renders the frame for a signed-in account and returns what it says.
function text(me){
  const code=ts.transpileModule(fs.readFileSync(`${__dirname}/Shell.tsx`,"utf8"),{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS,esModuleInterop:true}}).outputText;
  const exports={},element=(type,props)=>({type,props});
  vm.runInNewContext(code,{exports,require(name){
    if(name==="react/jsx-runtime")return {jsx:element,jsxs:element};
    if(name==="react")return {useEffect(){},useState:initial=>[initial===false?true:initial,()=>{}]};
    if(name==="next/link")return {__esModule:true,default:"a"};
    if(name==="next/navigation")return {usePathname:()=>"/outbox",useRouter:()=>({})};
    if(name==="./useMe")return {useMe:()=>me};
    if(name==="@/lib/api")return {api(){},token:()=>"session"};
    return require(name);
  }});
  const words=node=>Array.isArray(node)?node.map(words).join(""):node&&typeof node==="object"?words(node.props.children):typeof node==="string"?node:"";
  return words(exports.Shell({children:"the page"}));
}
const me=over=>({admin:false,roles:true,agent_tokens:"write",email:"member@example.test",email_verified:false,verification_required:true,...over});

test("an unverified account is told that approving waits for its address",()=>{
  const said=text(me());
  assert.match(said,/Verify your email address to .*approve applications/);
  assert.match(said,/member@example\.test/);
  assert.match(said,/the page/);
});

test("nothing is asked of a verified account, or where no email is sent",()=>{
  for(const account of [me({email_verified:true}),me({verification_required:false}),null])assert.doesNotMatch(text(account),/Verify your email/);
});
