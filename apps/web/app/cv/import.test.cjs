const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer}=require("../mount.cjs");

const cv={id:"x-1",kind:"base",filename:"example.md",format:"md",size_bytes:2048,approved:false,parsed:{warnings:[],education:["An invented degree"]}};
const role=(title,more={})=>({title,company:"Example Works",company_domain:"",start_date:"2020",end_date:"",current:true,description:"",...more});
const items=[
  {key:"field:phone",kind:"field",name:"phone",status:"new",after:"555-0100"},
  {key:"field:email",kind:"field",name:"email",status:"change",before:"old@example.test",after:"new@example.test"},
  {key:"field:name",kind:"field",name:"name",status:"same",before:"Alex Example",after:"Alex Example"},
  {key:"experience:0",kind:"experience",name:"Engineer",status:"new",after:role("Engineer",{description:"• Built an invented service."})},
  {key:"experience:1",kind:"experience",name:"Developer",status:"similar",before:role("Developer",{start_date:"2015"}),after:role("Developer",{start_date:"Mar 2015",company:""})},
  {key:"skill:0",kind:"skill",name:"Go",status:"change",before:{name:"Go",level:"",years:3},after:{name:"Go",level:"",years:5}},
  {key:"skill:1",kind:"skill",name:"Rust",status:"new",after:{name:"Rust",level:"",years:0}},
];
const result={imported_fields:["phone"],added_experiences:1,updated_experiences:0,added_skills:0,updated_skills:1,excluded_employers:["Example Works"]};

const second={...cv,id:"x-2",filename:"second.md"};
async function opened({review=()=>answer(200,{fingerprint:"seen",items}),save=()=>answer(200,result),other=()=>answer(200,{fingerprint:"other",items:[{...items[0],after:"555-0200"}]})}={}){
  const posted=[],reviews=[];
  const page=mount("app/cv/page.tsx",(request,body)=>{
    if(request==="GET /cv/x-1/import"){reviews.push(request);return review(reviews.length)}
    if(request==="POST /cv/x-1/import"){posted.push(JSON.parse(body));return save(posted.length)}
    if(request==="GET /cv/x-2/import")return other();
    return answer(200,request==="GET /cv"?[cv,second]:request==="GET /cv/x-1"?cv:request==="GET /cv/x-2"?second:{admin:true,agent_tokens:"write",email_verified:true});
  });
  const button=name=>page.find(n=>n.type==="button"&&[n.props.children].flat().join("").includes(name));
  const shown=async()=>(await page.run()).replace(/\s+/g," ");
  await shown();page.find(n=>n.type==="button"&&n.key==="x-1").props.onClick();await shown();
  button("Import into profile").props.onClick();
  const text=await shown();
  const box=item=>page.find(n=>n.type==="li"&&n.key===item)&&(()=>{let hit;(function walk(n){if(hit||!n||typeof n!=="object")return;if(Array.isArray(n))return n.forEach(walk);if(n.type==="input")hit=n;else{walk(n.shown);walk(n.props?.children)}})(page.find(n=>n.type==="li"&&n.key===item));return hit})();
  return {page,posted,reviews,button,shown,text,box};
}

test("the review shows each item and its mark before anything is written",async()=>{
  const p=await opened();
  assert.deepEqual(p.posted,[]);
  for(const says of ["Phone : 555-0100 new","Email : new@example.test changes your entry Now: old@example.test","Already in your profile: Name","Engineer at Example Works · 2020 – present • Built an invented service. new",
    "Developer , employer not found · Mar 2015 – present likely a duplicate Similar to: Developer at Example Works · 2015 – present","Go , 5 years changes your entry Now: Go , 3 years","Rust new","no place for education"])
    assert.ok(p.text.includes(says),`${says}\n${p.text}`);
  assert.deepEqual(items.map(x=>p.box(x.key)?.props.checked),[true,false,undefined,true,false,false,true]);
  assert.match(p.text,/Employers of the roles you add are excluded/);
});

test("only the ticked items are sent, and the notice says what was written",async()=>{
  const p=await opened();
  p.box("skill:1").props.onChange({target:{checked:false}});await p.shown();
  p.box("skill:0").props.onChange({target:{checked:true}});await p.shown();
  p.button("Import 3 selected").props.onClick();
  const text=await p.shown();
  assert.deepEqual(p.posted,[{fingerprint:"seen",items:["field:phone","experience:0","skill:0"]}]);
  assert.match(text,/Imported into your profile: wrote 1 field, added 1 role, changed 1 skill\. 1 employer is now excluded from matches\./);
  assert.doesNotMatch(text,/Only what you tick/);
});

test("a group is ticked and unticked at once, and nothing ticked cannot be imported",async()=>{
  const p=await opened();
  for(const kind of [0,1,2]){
    const all=()=>{const found=[];(function walk(n){if(!n||typeof n!=="object")return;if(Array.isArray(n))return n.forEach(walk);if(n.type==="button"&&/ick all/.test([n.props.children].flat()[0]))found.push(n);walk(n.shown);walk(n.props?.children)})(p.page.find(n=>n.type==="section"));return found[kind]};
    all().props.onClick();await p.shown();
    assert.equal([all().props.children].flat()[0],"Untick all");
    all().props.onClick();await p.shown();
  }
  assert.equal(p.button("Import 0 selected").props.disabled,true);
  assert.doesNotMatch(await p.shown(),/Employers of the roles you add/);
});

test("a refused import keeps the choice and offers a new review",async()=>{
  const p=await opened({save:()=>answer(409,{error:"Your profile or this CV changed since you opened this review. Open it again."})});
  p.button("Import 3 selected").props.onClick();
  assert.match(await p.shown(),/changed since you opened this review/);
  assert.ok(p.button("Import 3 selected"));
  p.button("Open the review again").props.onClick();
  assert.doesNotMatch(await p.shown(),/changed since you opened/);
  assert.equal(p.reviews.length,2);
});

test("a review that cannot be read says so and can be asked for again; an empty one says that",async()=>{
  const p=await opened({review:n=>n===1?answer(500,{error:"The review failed."}):answer(200,{fingerprint:"seen",items:[]})});
  assert.match(p.text,/The review failed\./);
  p.button("Open the review again").props.onClick();
  assert.match(await p.shown(),/Nothing was read from this CV/);
  assert.equal(p.button("Import 0 selected").props.disabled,true);
});

test("a slow answer for one CV leaves the review of another alone",async()=>{
  for(const slow of ["review","save"]){
    let finish;const late=new Promise(resolve=>{finish=()=>resolve(answer(200,slow==="review"?{fingerprint:"seen",items}:result))});
    const p=await opened({[slow]:()=>late});
    if(slow==="save"){p.button("Import 3 selected").props.onClick();await p.shown()}
    p.page.find(n=>n.type==="button"&&n.key==="x-2").props.onClick();await p.shown();
    p.button("Import into profile").props.onClick();await p.shown();
    p.box("field:phone").props.onChange({target:{checked:false}});await p.shown();
    finish();
    const text=await p.shown();
    assert.match(text,/555-0200/,slow);
    assert.doesNotMatch(text,/555-0100/,slow);
    assert.equal(p.box("field:phone").props.checked,false,slow);
    assert.equal(/Imported into your profile/.test(text),slow==="save");
  }
});

test("two clicks import once, and cancelling writes nothing",async()=>{
  const p=await opened();
  const save=p.button("Import 3 selected").props.onClick;save();save();await p.shown();
  assert.equal(p.posted.length,1);
  const other=await opened();
  other.button("Cancel").props.onClick();
  assert.doesNotMatch(await other.shown(),/Only what you tick/);
  assert.deepEqual(other.posted,[]);
});
