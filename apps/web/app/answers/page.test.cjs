const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer}=require("../mount.cjs");

const entry=(extra)=>({id:"a-1",question_key:"other",question_text:"Why this company?",answer:"The product.",role_family:"backend",scope:"job",job_id:"j-1",technologies:[],source:"human",approved:true,usage_count:0,...extra});
const job={id:"j-1",slug:"engineer-example",title:"Engineer",company:"Example Ltd"};
async function bank(...items){
  const page=mount("app/answers/page.tsx",request=>answer(200,request.startsWith("GET /answers")?items:{admin:true,agent_tokens:"write",email_verified:true}));
  const text=(await page.run()).replace(/\s+/g," ");
  return {text,links:()=>{const found=new Set();page.find(n=>{if(n.props?.href?.startsWith?.("/jobs/"))found.add(n);return false});return [...found].map(n=>[n.props.href,[n.props.children].flat().join("")])}};
}

test("a job-only answer names its job and links to it",async()=>{
  for(const approved of [true,false]){
    const p=await bank(entry({job,approved}));
    assert.match(p.text,/only for Engineer at Example Ltd · you wrote this/);
    assert.deepEqual(p.links(),[["/jobs/engineer-example","Engineer at Example Ltd"]]);
    assert.doesNotMatch(p.text,/no longer exists/);
  }
  assert.deepEqual((await bank(entry({job:{...job,slug:""}}))).links()[0][0],"/jobs/j-1");
  const two=await bank(entry({job}),entry({id:"a-2",job_id:"j-2",job:{id:"j-2",slug:"analyst-sample",title:"Analyst",company:"Sample Ltd"}}));
  assert.deepEqual(two.links(),[["/jobs/engineer-example","Engineer at Example Ltd"],["/jobs/analyst-sample","Analyst at Sample Ltd"]]);
});

test("one whose job is gone says so, without a link",async()=>{
  const p=await bank(entry({job_id:undefined}));
  assert.match(p.text,/for one job that no longer exists, so it is not used/);
  assert.deepEqual(p.links(),[]);
});

test("a job that cannot be named is not called gone",async()=>{
  const p=await bank(entry({}));
  assert.match(p.text,/this job only · you wrote this/);
  assert.doesNotMatch(p.text,/no longer exists/);
  assert.deepEqual(p.links(),[]);
});

test("answers for more than one job name none",async()=>{
  const p=await bank(entry({id:"a-1",scope:"role_family"}),entry({id:"a-2",scope:"global",job_id:undefined}),entry({id:"a-3",scope:"role_family",role_family:"general",job_id:undefined}));
  assert.match(p.text,/backend roles · you wrote this/);
  assert.match(p.text,/every job · you wrote this/);
  assert.match(p.text,/any role · you wrote this/);
  assert.doesNotMatch(p.text,/no longer exists/);
  assert.deepEqual(p.links(),[]);
});
