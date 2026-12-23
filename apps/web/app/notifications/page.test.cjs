const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer}=require("../mount.cjs");

const item=(id,extra)=>({id,kind:"handed_back",subject_id:`o-${id}`,title:`Finish the application ${id} on the employer's site`,created_at:"2026-01-01T00:00:00Z",updated_at:"2026-01-01T00:00:00Z",
  detail:{reason:`Reason of ${id}.`,employer_url:"https://jobs.example.test/1",href:"/outbox"},...extra});
async function feed(items){
  const page=mount("app/notifications/page.tsx",request=>answer(200,request.startsWith("GET /notifications")?{open:items.length,items}:{admin:true,agent_tokens:"write",email_verified:true}));
  const text=await page.run();
  const link=()=>page.find(n=>n.type==="a"&&n.props.children==="Open the employer's form");
  return {text,link,open:()=>page.find(n=>n.props?.href==="/outbox"&&n.props.children==="Open")};
}

test("an application handed back says why, where to finish it, and leads to the outbox",async()=>{
  const f=await feed([item("a")]);
  assert.match(f.text,/Back with you/);
  assert.ok(f.text.includes("Finish the application a on the employer's site")&&f.text.includes("Reason of a."));
  assert.equal(f.link().props.href,"https://jobs.example.test/1");
  assert.equal(f.link().props.rel,"noopener noreferrer");
  assert.ok(f.open());
});

test("only a web page becomes the employer's link, and only on this kind",async()=>{
  for(const employer_url of ["javascript:alert(1)","data:text/html,x","//jobs.example.test","/jobs",undefined,7]){
    const f=await feed([item("a",{detail:{reason:"Why.",employer_url,href:"/outbox"}})]);
    assert.equal(f.link(),undefined,String(employer_url));
    assert.ok(f.open());
  }
  const other=await feed([item("a",{kind:"outbox"})]);
  assert.equal(other.link(),undefined);
  assert.doesNotMatch(other.text,/Reason of a/);
});

test("one that is resolved keeps its reason and offers nothing",async()=>{
  const f=await feed([item("a",{resolved_at:"2026-01-02T00:00:00Z"})]);
  assert.match(f.text,/Reason of a\./);
  assert.equal(f.link(),undefined);
  assert.equal(f.open(),undefined);
});
