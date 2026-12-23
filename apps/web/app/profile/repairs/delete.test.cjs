const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer}=require("../../mount.cjs");

const snapshot={profile:{experiences:[],skills:[]},blacklist:[]};
const repair=(id,status)=>({id,status,proposed_by:"browser",created_at:"2026-01-02T03:04:05Z",source:{id:"cv-1",filename:"synthetic.txt",approved:false},source_sha256:"sha",before_fingerprint:"fp",before:snapshot,after:snapshot,changes:[],warnings:[]});
// The page over a fake API that holds the repairs, with the first one opened.
async function opened(stored,{reply=()=>answer(204),confirm=()=>true}={}){
  const asked=[];let rows=stored;
  const page=mount("app/profile/repairs/page.tsx",request=>{
    const [method,path]=request.split(" "),id=path.split("/")[3];
    if(method==="DELETE"){const done=reply();if(done.ok)rows=rows.filter(row=>row.id!==id);return done}
    if(path==="/profile/repairs")return answer(200,rows);
    if(id)return answer(200,rows.find(row=>row.id===id));
    return answer(200,path==="/cv"?[]:{admin:true,agent_tokens:"write",email_verified:true});
  },{confirm:text=>{asked.push(text);return confirm()}});
  const button=match=>page.find(n=>n.type==="button"&&match(n));
  await page.run();await button(n=>n.key===stored[0].id).props.onClick();
  const shown=async()=>(await page.run()).replace(/\s+/g," ");
  await shown();
  return {asked,shown,row:id=>button(n=>n.key===id),remove:()=>button(n=>n.props.children==="Delete this record"),deletes:()=>page.sent.filter(request=>request.startsWith("DELETE"))};
}

test("a rejected or restored repair can be deleted after a question",async()=>{
  for(const status of ["rejected","restored"]){
    const p=await opened([repair("r-1",status),repair("r-2","applied")]);
    await p.remove().props.onClick();
    const shown=await p.shown();
    assert.equal(p.asked.length,1);
    assert.match(p.asked[0],/^Delete this repair record\?.*cannot be undone\.$/);
    assert.deepEqual(p.deletes(),["DELETE /profile/repairs/r-1"]);
    assert.match(shown,/Repair record deleted\. Your profile is unchanged\./);
    assert.doesNotMatch(shown,/Source CV: synthetic/);
    assert.ok(!p.row("r-1")&&p.row("r-2"));
  }
});

test("a pending or applied repair offers no delete",async()=>{
  for(const status of ["pending","applied"])assert.equal((await opened([repair("r-1",status)])).remove(),undefined,status);
});

test("cancelling sends nothing, and a refusal keeps the record with its reason",async()=>{
  const cancelled=await opened([repair("r-1","rejected")],{confirm:()=>false});
  await cancelled.remove().props.onClick();await cancelled.shown();
  assert.deepEqual(cancelled.deletes(),[]);
  const refused=await opened([repair("r-1","rejected")],{reply:()=>answer(500,{error:"Internal server error"})});
  await refused.remove().props.onClick();
  const shown=await refused.shown();
  assert.match(shown,/Internal server error/);
  assert.doesNotMatch(shown,/record deleted/);
  assert.ok(refused.row("r-1")&&!refused.remove().props.disabled);
});

test("another record that cannot be read leaves none open to delete",async()=>{
  const page=mount("app/profile/repairs/page.tsx",request=>{
    if(request==="GET /profile/repairs")return answer(200,[repair("r-1","rejected"),repair("r-2","rejected")]);
    if(request==="GET /profile/repairs/r-1")return answer(200,repair("r-1","rejected"));
    if(request==="GET /profile/repairs/r-2")return answer(404,{error:"Profile repair not found."});
    return answer(200,request==="GET /cv"?[]:{admin:true,agent_tokens:"write",email_verified:true});
  });
  const button=match=>page.find(n=>n.type==="button"&&match(n)),remove=()=>button(n=>n.props.children==="Delete this record");
  await page.run();await button(n=>n.key==="r-1").props.onClick();await page.run();
  assert.ok(remove());
  await button(n=>n.key==="r-2").props.onClick();
  const shown=await page.run();
  assert.match(shown,/Profile repair not found\./);
  assert.doesNotMatch(shown,/synthetic\.txt/);
  assert.equal(remove(),undefined);
});

test("a deleted record is gone even when the list cannot be read again",async()=>{
  let gone=false;
  const page=mount("app/profile/repairs/page.tsx",request=>{
    if(request==="DELETE /profile/repairs/r-1"){gone=true;return answer(204)}
    if(request==="GET /profile/repairs")return gone?answer(500,{error:"Internal server error"}):answer(200,[repair("r-1","rejected"),repair("r-2","applied")]);
    if(request==="GET /profile/repairs/r-1")return answer(200,repair("r-1","rejected"));
    return answer(200,request==="GET /cv"?[]:{admin:true,agent_tokens:"write",email_verified:true});
  });
  const button=match=>page.find(n=>n.type==="button"&&match(n));
  await page.run();await button(n=>n.key==="r-1").props.onClick();await page.run();
  await button(n=>n.props.children==="Delete this record").props.onClick();
  const shown=await page.run();
  assert.match(shown,/Internal server error/);
  assert.doesNotMatch(shown,/synthetic\.txt/);
  assert.ok(!button(n=>n.key==="r-1")&&button(n=>n.key==="r-2"));
});
