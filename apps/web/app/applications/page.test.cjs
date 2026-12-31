const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer}=require("../mount.cjs");

const record=(id,status,title,company)=>({id,status,updated_at:"2026-01-01T00:00:00Z",job:{title,company}});
const items=[record("1","draft","Engineer","Example Works"),record("2","applied","Analyst","Sample Bank"),record("3","applied","Engineer","Sample Bank")];
const imported={id:"h-1",employer:"Imported Employer",title:"Engineer",status:"applied",applied_at:"2025-05-01",source:"sheet",evidence_kind:"note",evidence_ref:"row 4"};
const open=async(list,search="")=>{
  const page=mount("app/applications/page.tsx",request=>request==="GET /applications"?list:/^GET \/application-history/.test(request)?answer(200,{items:[imported],next:""}):answer(200,{admin:true}),{search});
  let text=await page.run();
  const button=label=>page.find(n=>n.type==="button"&&[].concat(n.props.children).join("")===label);
  return {page,button,text:()=>text,rows:()=>items.map(x=>x.id).filter(id=>page.find(n=>n.key===id&&n.props?.href)),
    press:async label=>{button(label).props.onClick();text=await page.run()},
    search:async value=>{page.find(n=>n.type==="input").props.onChange({target:{value}});text=await page.run()}};
};

test("applications are searched and narrowed, each status counted by itself",async()=>{
  const p=await open(answer(200,items));
  assert.deepEqual(p.rows(),["1","2","3"]);
  assert.ok(p.button("all (3)")&&p.button("draft (1)")&&p.button("applied (2)"),"the imported one is not counted");
  await p.press("applied (2)");await p.search("ENGINEER");
  assert.deepEqual(p.rows(),["3"]);
  assert.equal(p.page.moved.at(-1),"/page?q=ENGINEER&status=applied");
  await p.search("nobody");
  assert.match(p.text(),/No application matches\./);
  await p.press("Show all");
  assert.deepEqual(p.rows(),["1","2","3"]);
  assert.equal(p.page.moved.at(-1),"/page");
});

test("a link shows the list it was made from",async()=>{
  const p=await open(answer(200,items),"?q=sample&status=applied");
  assert.equal((await open(answer(200,items),"?status=toString")).page.moved.at(-1),"/page","a status there is none of");
  assert.deepEqual(p.rows(),["2","3"]);
  assert.equal(p.page.moved.at(-1),"/page?q=sample&status=applied");
});

test("no applications are claimed only once the list was read",async()=>{
  const failed=await open(answer(500,{error:"Unavailable."}));
  assert.match(failed.text(),/Unavailable\./);
  assert.doesNotMatch(failed.text(),/No applications yet/);
  const waiting=await open(new Promise(()=>{}));
  assert.match(waiting.text(),/Loading applications…/);
  assert.doesNotMatch(waiting.text(),/No applications yet/);
  assert.match((await open(answer(200,[]))).text(),/No applications yet/);
});
