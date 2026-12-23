const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer,settle}=require("../mount.cjs");

const cv=(id,extra)=>({id,kind:"base",label:"",filename:`${id}.pdf`,format:"pdf",size_bytes:2048,approved:false,parsed:{warnings:[],summary:`Summary of ${id}.`},...extra});
const words=node=>node===null||node===undefined||typeof node==="boolean"?"":typeof node!=="object"?String(node):Array.isArray(node)?node.map(words).join(""):words(node.props?.children);
// The CV list over a fake API that holds what is stored; reply answers a DELETE.
async function list(stored,{reply=()=>answer(204),confirm}={}){
  const asked=[];let rows=stored;
  const page=mount("app/cv/page.tsx",request=>{
    const [method,path]=request.split(" "),id=path.split("/")[2];
    if(method==="DELETE")return Promise.resolve(reply(id)).then(done=>{if(done.ok)rows=rows.filter(row=>row.id!==id);return done});
    if(path==="/cv")return answer(200,rows);
    if(path.startsWith("/cv/"))return answer(200,rows.find(row=>row.id===id));
    return answer(200,{admin:true,agent_tokens:"write",email_verified:true});
  },{confirm:text=>{asked.push(text);return confirm?confirm():true}});
  await page.run();
  const button=match=>page.find(n=>n.type==="button"&&match(n));
  return {asked,page,
    open:id=>button(n=>n.key===id),
    remove:name=>button(n=>n.props["aria-label"]===`Delete ${name}`),
    shown:async()=>(await page.run()).replace(/\s+/g," "),
    deletes:()=>page.sent.filter(request=>request.startsWith("DELETE"))};
}

test("every row has its own Open and Delete, named after its CV and not nested",async()=>{
  const p=await list([cv("a"),cv("b",{label:"Backend",kind:"tailored"})]);
  for(const [id,name] of [["a","a.pdf"],["b","Backend (b.pdf)"]]){
    assert.ok(words(p.open(id)).startsWith(`Open ${id==="b"?"Backend":name}`));
    const remove=p.remove(name);
    assert.equal(words(remove),"Delete");
    for(const control of [p.open(id),remove]){
      assert.equal(control.type,"button");
      assert.ok(!control.props.disabled&&control.props.tabIndex===undefined);
      (function nested(n){if(Array.isArray(n))return n.forEach(nested);if(!n||typeof n!=="object")return;assert.notEqual(n.type,"button");nested(n.props?.children)})(control.props.children);
    }
  }
});

test("Delete asks about that CV, removes it and opens nothing",async()=>{
  const p=await list([cv("a"),cv("b",{label:"Backend"})]);
  await p.remove("Backend (b.pdf)").props.onClick();
  const shown=await p.shown();
  assert.deepEqual(p.asked,["Delete Backend (b.pdf)? This cannot be undone."]);
  assert.deepEqual(p.deletes(),["DELETE /cv/b"]);
  assert.equal(p.page.sent.filter(request=>request==="GET /cv").length,2);
  assert.ok(!p.page.sent.some(request=>request==="GET /cv/b"));
  assert.match(shown,/Deleted Backend \(b\.pdf\)\./);
  assert.ok(p.open("a")&&!p.open("b"));
  assert.doesNotMatch(shown,/Summary of/);
});

test("cancelling the question sends nothing",async()=>{
  const p=await list([cv("a")],{confirm:()=>false});
  const before=p.page.sent.length;
  await p.remove("a.pdf").props.onClick();await p.shown();
  assert.equal(p.asked.length,1);
  assert.equal(p.page.sent.length,before);
  assert.ok(p.open("a")&&!p.remove("a.pdf").props.disabled);
});

test("a CV that could not be deleted stays, with the reason, and can be tried again",async()=>{
  let broken=true;
  const p=await list([cv("a")],{reply:()=>broken?answer(500,{error:"Internal server error"}):answer(204)});
  p.open("a").props.onClick();await p.shown();
  await p.remove("a.pdf").props.onClick();
  const shown=await p.shown();
  assert.match(shown,/Internal server error/);
  assert.doesNotMatch(shown,/Deleted/);
  assert.match(shown,/Summary of a\./);
  assert.ok(p.open("a")&&!p.remove("a.pdf").props.disabled);
  broken=false;
  await p.remove("a.pdf").props.onClick();
  assert.doesNotMatch(await p.shown(),/Internal server error/);
  assert.equal(p.deletes().length,2);
  assert.ok(!p.open("a"));
});

test("the open CV closes only when it is the one deleted",async()=>{
  for(const [deleted,stays] of [["b",true],["a",false]]){
    const p=await list([cv("a"),cv("b")]);
    p.open("a").props.onClick();await p.shown();
    await p.remove(`${deleted}.pdf`).props.onClick();
    assert.equal(/Summary of a\./.test(await p.shown()),stays,deleted);
  }
});

test("the Delete of the open CV still asks, deletes it and closes it",async()=>{
  for(const agreed of [false,true]){
    const p=await list([cv("a"),cv("b",{label:"Backend"})],{confirm:()=>agreed});
    p.open("b").props.onClick();await p.shown();
    await p.page.find(n=>n.type==="button"&&n.props.children==="Delete"&&!n.props["aria-label"]).props.onClick();
    const shown=await p.shown();
    assert.deepEqual(p.asked,["Delete Backend (b.pdf)? This cannot be undone."]);
    assert.deepEqual(p.deletes(),agreed?["DELETE /cv/b"]:[]);
    assert.equal(/Summary of b\./.test(shown),!agreed);
  }
});

test("while one is being deleted the row says so and no second request goes out",async()=>{
  let finish;const p=await list([cv("a"),cv("b")],{reply:()=>new Promise(resolve=>{finish=()=>resolve(answer(204))})});
  const first=p.remove("a.pdf");first.props.onClick();first.props.onClick();
  await p.shown();
  const pending=p.page.find(n=>n.props?.["aria-label"]==="Deleting a.pdf");
  assert.equal(words(pending),"Deleting…");
  assert.equal(words(p.remove("b.pdf")),"Delete");
  assert.ok(pending.props.disabled&&p.remove("b.pdf").props.disabled);
  assert.ok(p.open("a"),"the row stays until the API has answered");
  // Another CV opened meanwhile stays open.
  p.open("b").props.onClick();await p.shown();finish();await settle();
  const shown=await p.shown();
  assert.deepEqual(p.deletes(),["DELETE /cv/a"]);
  assert.equal(p.asked.length,1);
  assert.ok(!p.open("a")&&!p.remove("b.pdf").props.disabled);
  assert.match(shown,/Summary of b\./);
});

test("a deleted CV is gone even when the list cannot be read again",async()=>{
  let gone=false;
  const page=mount("app/cv/page.tsx",request=>{
    if(request==="DELETE /cv/a"){gone=true;return answer(204)}
    if(request==="GET /cv")return gone?answer(500,{error:"Internal server error"}):answer(200,[cv("a"),cv("b")]);
    return answer(200,{admin:true,agent_tokens:"write",email_verified:true});
  });
  await page.run();
  await page.find(n=>n.type==="button"&&n.props["aria-label"]==="Delete a.pdf").props.onClick();
  const shown=await page.run();
  assert.match(shown,/Internal server error/);
  assert.ok(!page.find(n=>n.key==="a")&&page.find(n=>n.key==="b"));
});

test("the last listed CV deleted leaves another open one on the page",async()=>{
  // Uploaded just now, and the list could not be read since.
  let rows=[cv("a")],broken=false;
  const page=mount("app/cv/page.tsx",request=>{
    if(request==="POST /cv"){broken=true;return answer(200,cv("b"))}
    if(request==="DELETE /cv/a")return answer(204);
    if(request==="GET /cv")return broken?answer(500,{error:"Internal server error"}):answer(200,rows);
    if(request==="GET /cv/b")return answer(200,cv("b"));
    return answer(200,{admin:true,agent_tokens:"write",email_verified:true});
  });
  await page.run();
  await page.find(n=>n.props?.type==="file").props.onChange({target:{files:[new Blob(["text"])]}});await settle();await page.run();
  await page.find(n=>n.type==="button"&&n.props["aria-label"]==="Delete a.pdf").props.onClick();
  const shown=await page.run();
  assert.match(shown,/Internal server error/);
  assert.match(shown,/Summary of b\./);
  assert.doesNotMatch(shown,/No CV yet/);
});

test("a link in capitals opens the listed CV without asking for it by its id",async()=>{
  const id="0a1b2c3d-0000-4000-8000-00000000000a";
  const page=mount("app/cv/page.tsx",request=>request==="GET /cv"?answer(200,[cv(id)]):request===`GET /cv/${id}`?answer(200,cv(id)):answer(200,{admin:true,agent_tokens:"write",email_verified:true}),{search:`?open=${id.toUpperCase()}`});
  const shown=await page.run();
  assert.match(shown,/Summary of/);
  assert.ok(!page.sent.includes(`GET /cv/${id.toUpperCase()}`));
});

test("a linked CV deleted before its answer arrives stays closed",async()=>{
  const id="0a1b2c3d-0000-4000-8000-00000000000a";
  for(const removed of [id,"b"]){
    // The linked one is past the end of the list until another is deleted.
    let rows=[cv("a"),cv("b")],reply;
    const page=mount("app/cv/page.tsx",request=>{
      if(request==="GET /cv")return answer(200,rows);
      if(request.startsWith("DELETE /cv/")){const left=rows.filter(row=>row.id!==request.split("/")[2]);rows=left.length===1?[...left,cv(id)]:left;return answer(204)}
      if(request===`GET /cv/${id}`)return reply?answer(200,cv(id)):new Promise(resolve=>{reply=()=>resolve(answer(200,cv(id)))});
      return answer(200,{admin:true,agent_tokens:"write",email_verified:true});
    },{search:`?open=${id}`});
    const remove=name=>page.find(n=>n.type==="button"&&n.props["aria-label"]===`Delete ${name}.pdf`).props.onClick();
    await page.run();
    await remove("a");await page.run();
    if(removed===id){rows.push(cv("c"));await remove(id)}
    await page.run();reply();await settle();
    const shown=await page.run();
    assert.equal(/Summary of 0a1b/.test(shown),removed!==id,removed);
    assert.doesNotMatch(shown,/no longer exists/);
  }
});
