const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer}=require("../app/mount.cjs");

const job={id:"j-1",slug:"backend-engineer-example",title:"Backend Engineer",company:"Example Company",location:"Lisbon",remote_type:"hybrid",source_name:"Example Board",
  description:"The role:\n\nBuild services in Go.\n\n• Own the API\n• Review code"};
const outbox={id:"o-1",job_id:"j-1",application_id:"a-1",status:"ready",version:1,channel:"manual",ats_provider:"",cv_document_id:"",cover_letter:"Hello.",cover_letter_source:"template",answers:[],blockers:[],notices:[]};
const record={application:{id:"a-1",job_id:"j-1",status:"draft",notes:"",created_at:"2026-12-01T10:00:00Z",updated_at:"2026-12-01T10:00:00Z"},documents:{answers:{}},follow_ups:[],blocked:false,block_reasons:[]};

// Each review page showing one application for this job.
const reviews={
  async outbox(shown,change={}){
    const page=mount("app/outbox/page.tsx",request=>answer(200,request==="GET /outbox"?[{...outbox,job:shown,...change}]
      :request==="GET /outbox/o-1"?{...outbox,job:shown,...change,review:{application_status:"ready",rejected:false,refusals:[],own_answers:[],drafts:{},may_have_arrived:false}}:{}));
    await page.run();page.find(n=>n.type==="button"&&n.key==="o-1").props.onClick();
    return {page,text:await page.run()};
  },
  async record(shown,change={}){
    const page=mount("app/applications/[id]/page.tsx",request=>answer(200,request==="GET /applications/a-1"?{...record,application:{...record.application,job:shown},...change}:{}),{params:{id:"a-1"}});
    return {page,text:await page.run()};
  },
};
const section=page=>page.find(n=>n.type==="details");
const links=page=>{const hrefs=[];page.find(n=>{if(n.props?.href)hrefs.push(n.props.href);return false});return hrefs};

for(const [name,review] of Object.entries(reviews)){
  test(`${name}: the full description is there to open, and reading it asks for nothing`,async()=>{
    const {page,text}=await review(job);
    for(const part of ["Job description","The role","Build services in Go.","Own the API","Review code","Location Lisbon","Remote policy hybrid","Source Example Board","View job details"])assert.ok(text.includes(part),part);
    const details=section(page);
    assert.equal(details.props.open,undefined);
    const handlers=[];(function walk(n){if(!n||typeof n!=="object")return;if(Array.isArray(n))return n.forEach(walk);
      handlers.push(...Object.keys(n.props||{}).filter(key=>/^on[A-Z]/.test(key)));walk(n.shown);walk(n.props?.children)})(details);
    assert.deepEqual(handlers,[]);
    assert.ok(links(page).includes("/jobs/backend-engineer-example"));
    assert.deepEqual(page.sent.filter(request=>!request.startsWith("GET ")||request.includes("/jobs")),[]);
  });

  test(`${name}: markup in a posting stays text`,async()=>{
    const hostile='<img src=x onerror="alert(1)"><script>alert(2)</script>';
    const {page,text}=await review({...job,description:hostile});
    assert.ok(text.includes(hostile));
    assert.equal(page.find(n=>n.props?.dangerouslySetInnerHTML||n.type==="img"||n.type==="script"),undefined);
  });

  test(`${name}: what the posting leaves out is said`,async()=>{
    const {page,text}=await review({...job,slug:undefined,location:" ",remote_type:"",source_name:undefined,description:""});
    for(const part of ["Location not stated","Remote policy not stated","Source not stated","No description was provided."])assert.ok(text.includes(part),part);
    assert.ok(links(page).includes("/jobs/j-1"));
  });

  test(`${name}: a job that could not be read is not an empty description`,async()=>{
    const {page,text}=await review(undefined);
    assert.match(text,/The job could not be read/);
    assert.doesNotMatch(text,/No description was provided|View job details/);
    assert.equal(section(page),undefined);
  });

  test(`${name}: a closed or rejected job keeps its description and offers no apply link`,async()=>{
    const closed={...job,closed_at:"2026-12-02T10:00:00Z",closed_reason:"filled",apply_url:"https://jobs.example.test/apply"};
    // As the API sends a job rejected after the application was prepared.
    const rejected={...job,slug:undefined,apply_url:"",employer_url:""};
    for(const [shown,change] of [[closed,{}],[rejected,name==="record"?{blocked:true,block_reasons:["Excluded company"]}:{}]]){
      const {page,text}=await review(shown,change);
      assert.ok(text.includes("Build services in Go."));
      assert.deepEqual(links(page).filter(href=>/^https?:/.test(href)),[]);
      assert.equal(page.find(n=>n.props?.jobId),undefined);
      assert.ok(links(page).includes(shown===rejected?"/jobs/j-1":"/jobs/backend-engineer-example"));
    }
  });
}

for(const [name,file,asked] of [["outbox","app/outbox/page.tsx","GET /outbox"],["record","app/applications/[id]/page.tsx","GET /applications/a-1"]])
  test(`${name}: loading, a failure and nothing there are three different things`,async()=>{
    for(const [status,body] of [[500,{error:"Not available."}],...(name==="outbox"?[[200,[]]]:[])]){
      let give;const pending=new Promise(resolve=>{give=()=>resolve(answer(status,body))});
      const page=mount(file,request=>request===asked?pending:answer(200,{}),{params:{id:"a-1"}});
      const loading=await page.run();
      assert.match(loading,/Loading application/);assert.doesNotMatch(loading,/Job description|Nothing queued/);
      give();
      const after=await page.run();
      assert.doesNotMatch(after,/Loading application|Job description|No description/);
      assert.equal(after.includes("Not available."),status===500);
      assert.equal(after.includes("Nothing queued"),status===200);
    }
  });

test("outbox: showing the job lifts no blocker",async()=>{
  const approve=page=>page.find(n=>n.type==="button"&&n.props.children==="Approve").props.disabled;
  assert.equal(approve((await reviews.outbox(job)).page),false);
  const {page,text}=await reviews.outbox(job,{status:"needs_review",blockers:["Your profile has no email address."]});
  assert.ok(text.includes("Your profile has no email address.")&&text.includes("Build services in Go."));
  assert.equal(approve(page),true);
});
