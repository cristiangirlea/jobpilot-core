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

test("the posting's other listings are named before the first application, and not after it",async()=>{
  const other_listings=[{id:"x-2",slug:"engineer-elsewhere",title:"Engineer",company:"Example Works",source_name:"Example feed"},{id:"x-3",title:"Backend Engineer",company:"Example Works"}];
  const page=(await shown({other_listings})).replace(/\s+/g," ");
  assert.match(page,/listed more than once\. Apply through one listing only.* Engineer at Example Works \(Example feed\) Backend Engineer at Example Works/);
  assert.match(page,/Prepare application/);
  assert.doesNotMatch(await shown({other_listings,earlier_application:why}),/more than once/);
  assert.doesNotMatch(await shown({other_listings},{rejected:true}),/more than once/);
  assert.doesNotMatch(await shown({}),/more than once/);
});

test("the day of a posting is shown when it is known, and whose day it is",async()=>{
  const job={id:"x-1",title:"Engineer",company:"Example",location:"",remote_type:"",description:"",posted_at:"2026-06-18T00:00:00Z"};
  const zone=process.env.TZ;
  process.env.TZ="America/Los_Angeles";
  try{
    const day=new Date(Date.UTC(2026,5,18,12)).toLocaleDateString();
    for(const [source,says] of [[{},"Posted on"],[{source_provider:"greenhouse",source_name:"Example board"},"First posted on"],[{source_provider:"ashby",source_name:"Example board"},"Posted on"],[{source_provider:"smartrecruiters",source_name:"Example board"},"Posted on"],[{source_provider:"arbeitnow",source_name:"Arbeitnow"},"Listed by Arbeitnow on"]]){
      const page=(await shown({job:{...job,...source}})).replace(/\s+/g," ");
      assert.ok(page.includes(`${says} ${day}`),`${says} ${day}`);
    }
  }finally{if(zone===undefined)delete process.env.TZ;else process.env.TZ=zone}
  assert.doesNotMatch(await shown({}),/osted on|Listed by/);
});

test("a closed job names no other listings",async()=>{
  const job={id:"x-1",title:"Engineer",company:"Example",location:"",remote_type:"",description:"",closed_at:"2026-06-18T00:00:00Z"};
  assert.doesNotMatch(await shown({job,other_listings:[{id:"x-2",title:"Engineer",company:"Example"}]}),/more than once/);
});
