const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const vm=require("node:vm");
const ts=require("typescript");

const root=path.join(__dirname,"..");
const message="Unexpected server response";
const settle=async()=>{for(let i=0;i<30;i++)await new Promise(setImmediate)};
const answer=(status,body)=>({ok:status<400,status,headers:{get:()=>null},json:async()=>{if(body===undefined)throw new SyntaxError("not JSON");return body}});
const proxyPage=()=>answer(200);

// Runs a page with its real components and API client on a small hook runtime,
// over a fake fetch, until its effects have settled.
function mount(file,respond,{search="",hash="",params={id:"x-1"}}={}){
  const modules=new Map(),slots=new Map(),stack=[],sent=[],moved=[];let effects=[],tree;
  const hook=make=>{const c=stack.at(-1),k=`${c.key}#${c.n++}`;if(!slots.has(k))slots.set(k,make());return [slots.get(k),k]};
  const same=(a,b)=>a&&b&&a.length===b.length&&a.every((x,i)=>Object.is(x,b[i]));
  const useMemo=(make,deps)=>{const [s]=hook(()=>({}));if(!("value" in s)||!same(s.deps,deps)){s.value=make();s.deps=deps}return s.value};
  const react={useMemo,useCallback:(f,deps)=>useMemo(()=>f,deps),forwardRef:render=>props=>render(props,null),
    useState(initial){const [v,k]=hook(()=>typeof initial==="function"?initial():initial);return [v,x=>slots.set(k,typeof x==="function"?x(slots.get(k)):x)]},
    useRef:initial=>hook(()=>({current:initial}))[0],useId:()=>hook(()=>`id-${slots.size}`)[0],
    useEffect(run,deps){const [s]=hook(()=>({}));if(!s.ran||!same(s.deps,deps)){s.ran=true;s.deps=deps;effects.push(()=>{s.clean?.();const c=run();s.clean=typeof c==="function"?c:null})}}};
  const location={pathname:"/page",search,hash,href:""},history={replaceState:(_state,_title,to)=>moved.push(to)};
  const kept={jobpilot_token:"session"},element=(type,props,key)=>({type,props,key});
  const globals={process:{env:{}},Error,Headers,FormData,URLSearchParams,location,history,window:{location,history,addEventListener(){},removeEventListener(){}},
    localStorage:{getItem:k=>kept[k]??null,setItem:(k,v)=>{kept[k]=v},removeItem:k=>{delete kept[k]}},setTimeout:()=>0,clearTimeout(){},
    fetch:async(url,options={})=>{const request=`${options.method||"GET"} ${url.replace(/^.*\/api/,"")}`;sent.push(request);return respond(request)}};
  const router={push:to=>moved.push(to),replace:to=>moved.push(to)};
  function load(source){
    if(modules.has(source))return modules.get(source);
    const exports={};modules.set(source,exports);
    vm.runInNewContext(ts.transpileModule(fs.readFileSync(source,"utf8"),{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText,{...globals,exports,require(name){
      if(name==="react")return react;
      if(name==="react/jsx-runtime")return {jsx:element,jsxs:element,Fragment:"fragment"};
      if(name==="next/navigation")return {useRouter:()=>router,usePathname:()=>"/page",useParams:()=>params,redirect:to=>{moved.push(to);return null}};
      if(name==="next/link")return {default:({children})=>children};
      const base=name.startsWith("@/")?path.join(root,name.slice(2)):path.resolve(path.dirname(source),name);
      return load([".tsx",".ts"].map(e=>base+e).find(f=>fs.existsSync(f)));
    }});
    return exports;
  }
  // Expands components in place and returns the text of the page.
  function text(node,key){
    if(node===null||node===undefined||typeof node==="boolean")return "";
    if(typeof node!=="object")return String(node);
    if(Array.isArray(node))return node.map((x,i)=>text(x,`${key}/${x?.key??i}`)).join(" ");
    if(typeof node.type!=="function")return text(node.props?.children,`${key}/${node.type}`);
    const own=`${key}/${node.type.name}${node.key??""}`;stack.push({key:own,n:0});
    try{node.shown=node.type(node.props)}finally{stack.pop()}
    return text(node.shown,own);
  }
  const Page=load(path.join(root,file)).default;
  const render=()=>{effects=[];tree=element(Page,{});return text(tree,"")};
  return {sent,moved,kept,location,leave:()=>slots.forEach(s=>s?.clean?.()),
    async run(){for(let i=0;i<5;i++){render();for(const effect of effects)effect();await settle()}return render()},
    find(match){let hit;(function walk(n){if(hit||!n||typeof n!=="object")return;if(Array.isArray(n))return n.forEach(walk);
      if(match(n))return void(hit=n);walk(n.shown);walk(n.props?.children)})(tree);return hit}};
}

const pages=[];
(function walk(dir){for(const entry of fs.readdirSync(path.join(root,dir),{withFileTypes:true})){
  if(entry.isDirectory())walk(`${dir}/${entry.name}`);else if(entry.name==="page.tsx")pages.push(`${dir}/${entry.name}`);
}})("app");
const admin={admin:true,agent_tokens:"write",email_verified:true};
const own=request=>!/^GET \/(me|notifications\?limit=1)$/.test(request);
// What these ask for is an extra: without it the form is there and works.
const extras={"app/login/page.tsx":"GET /auth/providers"};
// Pages with nothing to load, and those that need an address to load for.
const idle=["app/jobs/import/page.tsx","app/page.tsx","app/profile/page.tsx","app/register/confirm/page.tsx","app/reset-password/page.tsx"];
const address={"app/login/google/page.tsx":{search:"?code=c"},"app/verify-email/page.tsx":{hash:"#token=t"}};

test("every page that loads data says when an answer cannot be read",async()=>{
  let loading=0;
  for(const file of pages){
    const page=mount(file,request=>request==="GET /me"?answer(200,admin):proxyPage(),address[file]);
    const shown=await page.run();
    const asked=[...new Set(page.sent.filter(own))];
    assert.equal(asked.length===0,idle.includes(file),`${file} asked for ${asked}`);
    if(!asked.length)continue;
    loading++;
    if(extras[file]){assert.deepEqual(asked,[extras[file]],file);assert.doesNotMatch(shown,/undefined/,file);continue}
    assert.match(shown,new RegExp(`${message}|Could not read how sign-up works`),`${file} asked for ${asked}`);
  }
  assert.ok(loading>=20,`only ${loading} pages asked for data`);
});

test("no page breaks when even the account cannot be read",async()=>{
  for(const file of pages)assert.doesNotMatch(await mount(file,proxyPage).run(),/undefined/,file);
});

test("a Google sign-in that cannot be read signs nobody in",async()=>{
  const page=mount("app/login/google/page.tsx",proxyPage,{search:"?code=c"});
  assert.match(await page.run(),new RegExp(message));
  assert.deepEqual(page.moved,["/login/google"]);
  assert.equal(page.kept.jobpilot_token,"session");
});

const cv={id:"x-1",kind:"base",filename:"example.md",format:"md",size_bytes:2048,approved:false};

test("an opened CV whose details cannot be read says so instead of loading for ever",async()=>{
  for(const details of [proxyPage(),answer(500,{error:message})]){
    const page=mount("app/cv/page.tsx",request=>request==="GET /cv"?answer(200,[cv]):request==="GET /cv/x-1"?details:answer(200,admin),{search:"?open=x-1"});
    const shown=await page.run();
    assert.deepEqual(page.moved,["/page"]);
    assert.match(shown,/example\.md/);
    assert.match(shown,new RegExp(message));
    assert.doesNotMatch(shown,/Loading…/);
  }
});

test("a link to a CV is used up, or says the CV is gone, only when the list was read",async()=>{
  for(const [list,expected] of [[proxyPage(),message],[answer(500,{error:message}),message],[answer(200,[]),"That CV no longer exists."]]){
    const page=mount("app/cv/page.tsx",request=>request==="GET /cv"?list:answer(200,admin),{search:"?open=x-1"});
    const shown=await page.run();
    assert.deepEqual(page.moved,expected===message?[]:["/page"]);
    assert.deepEqual([message,"That CV no longer exists."].filter(x=>shown.includes(x)),[expected]);
  }
});

const unlisted="7d3c1a52-9b0e-4c1f-8a64-2f5b9c0d1e3a",asked=`GET /cv/${unlisted}`;
const linkedCV={...cv,id:unlisted,parsed:{warnings:[],summary:"Read in full."}},listed={...cv,id:"x-9",filename:"listed.md",parsed:{warnings:[],summary:"The one picked."}};
// linking opens the page from a link to a CV that its list leaves out.
const linking=(details,id=unlisted)=>mount("app/cv/page.tsx",request=>request==="GET /cv"?answer(200,[listed]):request==="GET /cv/x-9"?answer(200,listed):request.startsWith("GET /cv/")?details():answer(200,admin),{search:`?open=${id}`});

test("a link opens a CV that the list leaves out, read once",async()=>{
  let reads=0;
  const page=linking(()=>reads++?answer(503,{error:"Busy."}):answer(200,linkedCV));
  const shown=await page.run();
  assert.match(shown,/example\.md/);
  assert.match(shown,/Read in full\./);
  assert.match(shown,/Approve for sending/);
  assert.doesNotMatch(shown,/Busy|Loading/);
  assert.deepEqual([page.moved,page.sent.filter(r=>r===asked).length],[["/page"],1]);
  page.find(n=>n.type==="button"&&n.key==="x-9").props.onClick();
  assert.match(await page.run(),/The one picked\./);
});

test("a link to a CV that is gone, or to none, says so and is used up",async()=>{
  for(const [id,reads] of [[unlisted,1],["not-an-id",0],["..",0],[`${unlisted}/file`,0],[`../${unlisted}`,0],[unlisted.replaceAll("-","x"),0]]){
    const page=linking(()=>answer(404,{error:"Record not found."}),id);
    assert.match(await page.run(),/That CV no longer exists\./,id);
    assert.deepEqual([page.moved,page.sent.filter(r=>/^GET \/cv\//.test(r)).length],[["/page"],reads],id);
  }
});

test("a link to a CV that could not be asked for says why and is kept for a reload",async()=>{
  for(const [details,expected] of [[proxyPage(),message],[answer(404),message],[answer(500,{error:"Something went wrong."}),"Something went wrong."]]){
    const page=linking(()=>details),shown=await page.run();
    assert.ok(shown.includes(expected),shown);
    assert.doesNotMatch(shown,/no longer exists/);
    assert.deepEqual(page.moved,[]);
  }
});

test("a linked CV that answers late leaves the one picked since alone",async()=>{
  for(const late of [answer(200,linkedCV),answer(404,{error:"Record not found."}),answer(500,{error:"Something went wrong."})]){
    let arrive;const held=new Promise(resolve=>{arrive=()=>resolve(late)});
    const page=linking(()=>held);
    await page.run();
    page.find(n=>n.type==="button"&&n.key==="x-9").props.onClick();
    await page.run();arrive();await settle();
    const shown=await page.run();
    assert.match(shown,/The one picked\./);
    assert.doesNotMatch(shown,/example\.md|no longer exists|Something went wrong/);
  }
});

test("a linked CV that answers after the user left does not use up the next link",async()=>{
  const another=page=>{page.location.href="/cv?open=x-9";page.location.search="?open=x-9"};
  for(const pending of ["GET /cv",asked])for(const leave of [page=>page.leave(),another]){
    let arrive;const held=new Promise(resolve=>{arrive=resolve});
    const page=mount("app/cv/page.tsx",async request=>{if(request===pending)await held;return answer(200,request==="GET /cv"?[listed]:request===asked?linkedCV:admin)},{search:`?open=${unlisted}`});
    await page.run();leave(page);arrive();await settle();
    assert.deepEqual([page.moved,page.sent.includes(asked)],[[],pending===asked]);
  }
});

test("a linked CV uploaded again shows its new parse",async()=>{
  const again={...linkedCV,parsed:{warnings:[],summary:"Read anew."}};
  for(const between of [true,false]){
    let stored=linkedCV;
    const page=mount("app/cv/page.tsx",request=>{
      if(request==="POST /cv"){stored=again;return answer(200,again)}
      return answer(200,request==="GET /cv"?[listed]:request===asked?stored:request==="GET /cv/x-9"?listed:admin)},{search:`?open=${unlisted}`});
    assert.match(await page.run(),/Read in full\./);
    if(between){page.find(n=>n.type==="button"&&n.key==="x-9").props.onClick();await page.run()}
    page.find(n=>n.props?.type==="file").props.onChange({target:{files:[new Blob(["text"])]}});await settle();
    const shown=await page.run();
    assert.match(shown,/Read anew\./);
    assert.doesNotMatch(shown,/Read in full\./);
  }
});

test("a project that could not be removed says so and stays",async()=>{
  const project={id:"p-1",name:"Example project",description:"",url:"",skills:[]};
  for(const [removed,expected] of [[proxyPage(),message],[answer(404,{error:"Project not found."}),"Project not found."],[answer(204),null]]){
    let list=[project];
    const page=mount("app/profile/projects/page.tsx",request=>{
      if(request==="DELETE /projects/p-1"){if(!expected)list=[];return removed}
      return request==="GET /projects"?answer(200,list):answer(200,admin)});
    await page.run();
    await page.find(n=>n.type==="button"&&n.props.children==="Remove").props.onClick();await settle();
    const shown=await page.run();
    assert.equal(shown.includes("Example project"),!!expected);
    for(const text of [message,"Project not found."])assert.equal(shown.includes(text),text===expected,`${text}: ${expected}`);
  }
});

test("a CV that failed to load leaves no error on the next one opened",async()=>{
  for(const late of [false,true]){
    let fail;const pending=new Promise(resolve=>{fail=()=>resolve(answer(500,{error:"First CV failed."}))});if(!late)fail();
    const next={...cv,id:"x-2",filename:"next.md",parsed:{warnings:[],summary:"Read in full."}};
    const page=mount("app/cv/page.tsx",request=>request==="GET /cv"?answer(200,[cv,next]):request==="GET /cv/x-1"?pending:request==="GET /cv/x-2"?answer(200,next):answer(200,admin),{search:"?open=x-1"});
    assert.equal((await page.run()).includes("First CV failed."),!late);
    page.find(n=>n.type==="button"&&n.key==="x-2").props.onClick();
    await page.run();fail();await settle();
    const shown=await page.run();
    assert.match(shown,/Read in full\./);
    assert.doesNotMatch(shown,/First CV failed\./);
  }
});

test("a CV upload whose answer cannot be read is not reported as read",async()=>{
  for(const [uploaded,expected] of [[proxyPage(),message],[answer(502),message],[answer(413,{error:"The file is too large."}),"The file is too large."],[answer(500,{}),"Upload failed (500)"]]){
    const page=mount("app/cv/page.tsx",request=>request==="POST /cv"?uploaded:request==="GET /cv"?answer(200,[]):answer(200,admin));
    await page.run();
    page.find(n=>n.props?.type==="file").props.onChange({target:{files:[new Blob(["text"])]}});await settle();
    const shown=await page.run();
    assert.ok(shown.includes(expected),`${expected}: ${shown.slice(-300)}`);
    assert.doesNotMatch(shown,/Read undefined/);
  }
});
