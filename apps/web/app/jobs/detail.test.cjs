const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer}=require("../mount.cjs");

const evaluation={score:80,rejected:false,rejection_reasons:[],warnings:[],reasons:[],matched_skills:[],missing_skills:[],red_flags:[],breakdown:{}};
const shown=async(more,match={})=>mount("app/jobs/[id]/page.tsx",request=>request.startsWith("GET /jobs/")
  ?answer(200,{job:{id:"x-1",title:"Backend Engineer",company:"Example Works",location:"",remote_type:"",description:"Build services."},match:{...evaluation,...match},match_id:"m-1",...more})
  :answer(200,{admin:true,agent_tokens:"write",email_verified:true})).run();
const why="You already applied to this job, so JobPilot does not apply again.";

test("a job already applied to says so and cannot be prepared",async()=>{
  const page=await shown({earlier_application:why});
  assert.match(page,new RegExp(`Not applying again\\.\\s+${why}`));
  assert.doesNotMatch(page,/Prepare application|Preparing an application/);
  assert.match(page,/Create application record/);
});

test("a job not applied to can be prepared",async()=>{
  const page=await shown({});
  assert.match(page,/Prepare application/);
  assert.doesNotMatch(page,/Not applying again/);
});

test("a rejected job says why it is rejected, not that it was applied to",async()=>{
  const page=await shown({earlier_application:why},{rejected:true,rejection_reasons:["Salary below the minimum."]});
  assert.match(page,/Salary below the minimum\./);
  assert.doesNotMatch(page,/Not applying again/);
});
