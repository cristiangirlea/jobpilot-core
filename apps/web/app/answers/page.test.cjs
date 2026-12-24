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

const wait=300;
const listed={job:{id:"j-7",slug:"analyst-sample",title:"Analyst",company:"Sample Ltd"}};
// picking opens the page over a job search that answers find(query), and keeps what is saved.
function picking(items,find,options){
  const saved=[];
  const page=mount("app/answers/page.tsx",(request,body)=>{
    if(request.startsWith("GET /answers"))return answer(200,items);
    if(request.startsWith("GET /jobs?")){const jobs=find(new URLSearchParams(request.split("?")[1]));return jobs.ok===undefined?{...answer(200,jobs),headers:{get:name=>name==="X-Total-Count"?String(jobs.total??jobs.length):null}}:jobs}
    if(request==="GET /jobs/analyst-sample")return answer(200,listed);
    if(/^(POST|PATCH) \/answers/.test(request)){saved.push([request,JSON.parse(body)]);return answer(200,items[0]||{})}
    return answer(200,{admin:true,agent_tokens:"write",email_verified:true})},options);
  const button=text=>page.find(n=>n.type==="button"&&[n.props.children].flat(3).join("")===text);
  return {page,saved,button,
    async shown(){const text=await page.run();await page.pass(wait);return (await page.run()||text).replace(/\s+/g," ")},
    async choose(scope){page.find(n=>n.type==="select").props.onChange({target:{value:scope}});return this.shown()},
    async press(text){await button(text).props.onClick();return this.shown()}};
}
const unattached=entry({scope:"role_family",role_family:"general",job_id:undefined,approved:false});

test("an answer without a job is approved for one job picked from the user's own",async()=>{
  const asked=[];
  const p=picking([unattached],query=>{asked.push(Object.fromEntries(query));return [listed]});
  await p.shown();
  assert.equal(asked.length,0,"nothing is searched before one job is wanted");
  await p.choose("job");
  assert.deepEqual(asked,[{open:"true",state:"accepted",fields:"summary",limit:"20"}]);
  assert.equal(p.button("Approve").props.disabled,true,"no job picked yet");
  p.page.find(n=>n.props?.["aria-label"]==="Find a job").props.onChange({target:{value:" analyst "}});
  await p.shown();
  assert.equal(asked.at(-1).q,"analyst");
  assert.match(await p.press("Analyst at Sample Ltd"),/Only for Analyst at Sample Ltd/);
  assert.equal(p.button("Approve").props.disabled,false);
  assert.match(await p.press("Approve"),/reused for this question on Analyst at Sample Ltd only\./);
  assert.deepEqual(p.saved,[["PATCH /answers/a-1",{answer:"The product.",approved:true,scope:"job",job_id:"j-7"}]]);
});

test("a picked job is sent only with the one-job scope",async()=>{
  const p=picking([unattached],()=>[listed]);
  await p.shown();await p.choose("job");await p.press("Analyst at Sample Ltd");await p.choose("global");await p.press("Approve");
  assert.deepEqual(p.saved[0][1],{answer:"The product.",approved:true,scope:"global"});
});

test("an answer that has its job keeps it without a search",async()=>{
  let searches=0;
  const p=picking([entry({job,approved:false})],()=>{searches++;return []});
  await p.shown();await p.press("Approve");assert.equal(searches,0);
  assert.deepEqual(p.saved[0][1],{answer:"The product.",approved:true,scope:"job"});
});

test("a job search that finds nothing, too much or fails says so",async()=>{
  const none=picking([unattached],()=>[]);
  await none.shown();assert.match(await none.choose("job"),/No open job of yours has that word\./);
  const many=picking([unattached],()=>Object.assign([listed],{total:41}));
  await many.shown();assert.match(await many.choose("job"),/The first 1 of 41 \. Add a word to find others, or show more/);
  const failed=picking([unattached],()=>answer(500,{error:"The jobs could not be read."}));
  await failed.shown();assert.match(await failed.choose("job"),/The jobs could not be read\./);
  assert.equal(failed.button("Approve").props.disabled,true);
});

test("a link from a job's page opens a new answer for that job",async()=>{
  let searches=0;
  const p=picking([],()=>{searches++;return []},{search:"?job=analyst-sample"});
  assert.match(await p.shown(),/Add an answer .*Only for Analyst at Sample Ltd/);
  assert.deepEqual(p.page.moved,["/page"]);
  p.page.find(n=>n.props?.placeholder==="Why do you want to work here?").props.onChange({target:{value:"Why us?"}});
  p.page.find(n=>n.type==="textarea").props.onChange({target:{value:"The product."}});
  await p.shown();await p.press("Save and approve");
  assert.equal(searches,0);
  assert.deepEqual(p.saved,[["POST /answers",{question_text:"Why us?",answer:"The product.",approved:true,scope:"job",job_id:"j-7"}]]);
});

test("no answer is added before the job the link names is known",async()=>{
  let release;const held=new Promise(resolve=>{release=()=>resolve(answer(200,listed))});
  const page=mount("app/answers/page.tsx",request=>request.startsWith("GET /answers")?answer(200,[]):request==="GET /jobs/analyst-sample"?held:answer(200,{admin:true}),{search:"?job=analyst-sample"});
  const add=()=>page.find(n=>n.type==="button"&&n.props.children==="Add an answer");
  await page.run();assert.equal(add().props.disabled,true);
  release();assert.match((await page.run()).replace(/\s+/g," "),/Only for Analyst at Sample Ltd/);
  assert.equal(add().props.disabled,false);
});

test("a link to a job that cannot be read says so and leaves the page usable",async()=>{
  const page=mount("app/answers/page.tsx",request=>request.startsWith("GET /answers")?answer(200,[]):request.startsWith("GET /jobs/")?answer(404,{error:"Not found."}):answer(200,{admin:true}),{search:"?job=gone"});
  assert.match(await page.run(),/Not found\./);
  assert.equal(page.find(n=>n.type==="button"&&n.props.children==="Add an answer").props.disabled,false);
});

test("a job past the first page can be picked, and other words start again",async()=>{
  const all=Array.from({length:21},(_,i)=>({job:{id:`j-${i+1}`,slug:"",title:"Engineer",company:`Company ${i+1}`}}));
  const asked=[];
  const p=picking([{...unattached,approved:true}],query=>{const from=Number(query.get("offset")||0);asked.push([query.get("q"),from]);return Object.assign(all.slice(from,from+20),{total:21})});
  await p.shown();await p.press("All");
  await p.press("Edit");
  assert.doesNotMatch(await p.choose("job"),/Company 21/);
  const shown=await p.press("show more");
  assert.match(shown,/Company 1 .*Company 21/);assert.doesNotMatch(shown,/show more/);
  p.page.find(n=>n.props?.["aria-label"]==="Find a job").props.onChange({target:{value:"engineer"}});await p.shown();
  assert.deepEqual(asked,[[null,0],[null,20],["engineer",0]]);
  await p.press("show more");await p.press("Engineer at Company 21");
  assert.match(await p.press("Change"),/Find a job|show more/);
  await p.press("show more");await p.press("Engineer at Company 21");await p.press("Save only");
  assert.deepEqual(p.saved[0][1],{answer:"The product.",approved:false,scope:"job",job_id:"j-21"});
});

test("cancelling an edit drops the picked job",async()=>{
  const p=picking([unattached],()=>[listed]);
  await p.shown();await p.press("Edit");await p.choose("job");await p.press("Analyst at Sample Ltd");await p.press("Cancel");await p.press("Approve");
  assert.deepEqual(p.saved[0][1],{answer:"The product.",approved:true,scope:"role_family"});
});

test("a slower answer to older words does not replace the newer one",async()=>{
  const waiting=[];const other={job:{...listed.job,id:"j-8",title:"Tester"}};
  const p=picking([unattached],query=>query.get("q")?[listed]:Object.assign(new Promise(resolve=>waiting.push(()=>resolve({...answer(200,[other]),headers:{get:()=>"1"}}))),{ok:true}));
  await p.shown();await p.choose("job");
  p.page.find(n=>n.props?.["aria-label"]==="Find a job").props.onChange({target:{value:"analyst"}});await p.shown();
  waiting.forEach(run=>run());
  const text=await p.shown();
  assert.match(text,/Analyst at Sample Ltd/);assert.doesNotMatch(text,/Tester/);
});

test("answers whose job is gone search only when another job is wanted",async()=>{
  let searches=0;
  const p=picking([entry({job_id:undefined,approved:false}),entry({id:"a-2",job_id:undefined,approved:false})],()=>{searches++;return [listed]});
  await p.shown();assert.equal(searches,0);assert.equal(p.button("Approve").props.disabled,true);
  await p.press("Choose another job");assert.equal(searches,1);
  await p.press("Analyst at Sample Ltd");await p.press("Approve");
  assert.deepEqual(p.saved,[["PATCH /answers/a-1",{answer:"The product.",approved:true,scope:"job",job_id:"j-7"}]]);
});

const many=n=>Array.from({length:n},(_,i)=>({job:{id:`j-${i+1}`,slug:"",title:"Engineer",company:`Company ${i+1}`}}));
const paged=(all,query)=>{const from=Number(query.get("offset")||0);return Object.assign(all.slice(from,from+20),{total:all.length})};
// held keeps a page back until it is let go.
const held=jobs=>{let go,fail;const wait=new Promise(resolve=>{go=()=>resolve({...answer(200,[...jobs]),headers:{get:()=>String(jobs.total)}});fail=error=>resolve(answer(500,{error}))});return {wait:Object.assign(wait,{ok:true}),go:()=>go(),fail:error=>fail(error)}};

test("one page is asked for at a time, so none is skipped",async()=>{
  const all=many(41),asked=[];let slow;
  const p=picking([unattached],query=>{const page=paged(all,query);asked.push(query.get("offset"));if(asked.length!==2)return page;slow=held(page);return slow.wait});
  await p.shown();await p.choose("job");
  const first=p.button("show more").props.onClick();await p.shown();
  assert.equal(p.button("show more").props.disabled,true);
  slow.go();await first;await p.shown();
  const text=await p.press("show more");
  assert.deepEqual(asked,[null,"20","40"]);
  for(const n of [1,21,40,41])assert.match(text,new RegExp(`Company ${n}( |$)`));
});

test("a page of older words is not added to newer ones",async()=>{
  let slow;
  const p=picking([unattached],query=>{if(query.get("q"))return [listed];const page=paged(many(41),query);if(!query.get("offset"))return page;slow=held(page);return slow.wait});
  await p.shown();await p.choose("job");
  const older=p.button("show more").props.onClick();await p.shown();
  p.page.find(n=>n.props?.["aria-label"]==="Find a job").props.onChange({target:{value:"analyst"}});
  assert.doesNotMatch(await p.page.run(),/Company|show more/,"the older list is gone while the new one is on its way");
  await p.shown();slow.go();await older;
  const text=await p.shown();
  assert.match(text,/Analyst at Sample Ltd/);assert.doesNotMatch(text,/Company/);
});

test("a page that fails keeps the list and can be asked for again",async()=>{
  let tries=0;
  const p=picking([unattached],query=>query.get("offset")&&++tries===1?answer(500,{error:"The jobs could not be read."}):paged(many(21),query));
  await p.shown();await p.choose("job");
  const failed=await p.press("show more");
  assert.match(failed,/The jobs could not be read\./);assert.match(failed,/Company 20/);
  const text=await p.press("show more");
  assert.match(text,/Company 21/);assert.doesNotMatch(text,/could not be read/);
});

test("an older search's page holds back nothing of a newer one",async()=>{
  const pages=[];
  const p=picking([unattached],query=>{const page=paged(many(41),query);if(!query.get("offset"))return page;pages.push(held(page));return pages.at(-1).wait});
  await p.shown();await p.choose("job");
  const older=p.button("show more").props.onClick();await p.shown();
  p.page.find(n=>n.props?.["aria-label"]==="Find a job").props.onChange({target:{value:"engineer"}});
  await p.shown();
  assert.equal(p.button("show more").props.disabled,false);
  const newer=p.button("show more").props.onClick();await p.shown();
  pages[0].fail("The older page failed.");await older;
  assert.doesNotMatch(await p.shown(),/older page failed/);
  assert.equal(p.button("show more").props.disabled,true);
  pages[1].go();await newer;
  const text=await p.shown();
  assert.match(text,/Company 40/);assert.doesNotMatch(text,/Company 41/);
  assert.equal(p.button("show more").props.disabled,false);
});
