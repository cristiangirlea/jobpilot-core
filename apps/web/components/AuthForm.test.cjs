const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const vm=require("node:vm");
const ts=require("typescript");
const React=require("react");
const {renderToStaticMarkup}=require("react-dom/server");

// Mounts a component file on a small hook runtime: state survives renders,
// effects run when asked (twice, as React's Strict Mode does in development),
// and the router, storage, history and API client are recorded stand-ins.
function mount(file,{answers={},hash="",search=""}={}){
  const seen={stored:[],pushed:[],calls:[],urls:[]};
  const states=[];let index=0;let effects=[];
  const react={
    useState(initial){const k=index++;if(!(k in states))states[k]=initial;return [states[k],value=>{states[k]=typeof value==="function"?value(states[k]):value}]},
    useEffect(run){effects.push(run)},
    useRef(initial){return {current:initial}},
  };
  const window={location:{hash,pathname:"/register/confirm",search}};
  const source=fs.readFileSync(path.join(__dirname,file),"utf8");
  const code=ts.transpileModule(source,{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
  const exports={};
  vm.runInNewContext(code,{exports,window,URLSearchParams,Error,
    history:{replaceState:(_state,_title,url)=>{seen.urls.push(url);window.location.hash=""}},
    localStorage:{setItem:(key,value)=>seen.stored.push([key,value])},
    require(name){
      if(name==="react")return react;
      if(name==="next/navigation")return {useRouter:()=>({push:to=>seen.pushed.push(to),replace:to=>seen.pushed.push(to)})};
      if(name==="next/link")return {default:({children})=>React.createElement("a",null,children)};
      if(name==="@/lib/api")return {API:"",api:(p,init)=>{seen.calls.push([p,init&&init.body?JSON.parse(init.body):undefined]);const a=Array.isArray(answers[p])?answers[p].shift():answers[p];return a instanceof Error?Promise.reject(a):Promise.resolve(a)}};
      if(name==="./UI"||name==="@/components/UI")return {
        ErrorMessage:({message})=>message?React.createElement("p",{role:"alert"},message):null,
        Field:({label,children})=>React.createElement("label",null,label,children)};
      return require(name);
    }});
  const component=Object.values(exports).find(x=>typeof x==="function");
  let tree;
  const view={seen,
    render(props){index=0;effects=[];tree=component(props);return renderToStaticMarkup(tree)},
    async settle(){for(const run of effects){const cleanup=run();if(typeof cleanup==="function")cleanup();run()}await new Promise(resolve=>setImmediate(resolve))},
    find(type){
      const search=node=>{
        if(!node||typeof node!=="object")return null;
        if(Array.isArray(node)){for(const child of node){const hit=search(child);if(hit)return hit}return null}
        if(node.type===type)return node;
        return search(node.props&&node.props.children);
      };
      return search(tree);
    },
    async submit(){await view.find("form").props.onSubmit({preventDefault(){}});await new Promise(resolve=>setImmediate(resolve))},
  };
  return view;
}

const password=/type="password"/;

test("a server that sends email takes no password on the form and shows what to do next",async()=>{
  const view=mount("AuthForm.tsx",{answers:{"/auth/registration":{mode:"open",confirm_by_email:true},"/auth/register":{status:"Check your inbox: we are emailing that address what to do next."}}});
  view.render({mode:"register"});await view.settle();
  assert.doesNotMatch(view.render({mode:"register"}),password);
  await view.submit();
  const html=view.render({mode:"register"});
  assert.match(html,/Check your inbox: we are emailing that address what to do next\./);
  assert.deepEqual(view.seen.calls.at(-1),["/auth/register",{email:"",invite:""}]);
  assert.deepEqual(view.seen.stored,[]);
  assert.deepEqual(view.seen.pushed,[]);
});

test("a server without email takes the password on the form and signs in",async()=>{
  const view=mount("AuthForm.tsx",{answers:{"/auth/registration":{mode:"open",confirm_by_email:false},"/auth/register":{token:"session"}}});
  view.render({mode:"register"});await view.settle();
  assert.match(view.render({mode:"register"}),password);
  await view.submit();
  assert.deepEqual(view.seen.calls.at(-1),["/auth/register",{email:"",password:"",invite:""}]);
  assert.deepEqual(view.seen.stored,[["jobpilot_token","session"]]);
  assert.deepEqual(view.seen.pushed,["/profile/setup"]);
});

test("until the server says how sign-up works, the form asks for no password and cannot be sent",()=>{
  const view=mount("AuthForm.tsx",{answers:{"/auth/registration":{mode:"open",confirm_by_email:false}}});
  const html=view.render({mode:"register"});
  assert.doesNotMatch(html,password);
  assert.doesNotMatch(html,/Invite code/);
  assert.match(html,/Checking how sign-up works here/);
  assert.match(html,/<button class="btn w-full" disabled="">/);
});

test("a failed settings request says so and keeps sign-up waiting",async()=>{
  const view=mount("AuthForm.tsx",{answers:{"/auth/registration":new Error("offline")}});
  view.render({mode:"register"});await view.settle();
  const html=view.render({mode:"register"});
  assert.match(html,/Could not read how sign-up works on this server\. Reload the page to try again\./);
  assert.match(html,/<button class="btn w-full" disabled="">/);
});

test("an unreadable settings answer keeps sign-up waiting, and an older API without the flag gets the password form",async()=>{
  const broken=mount("AuthForm.tsx",{answers:{"/auth/registration":{error:"Unexpected server response"}}});
  broken.render({mode:"register"});await broken.settle();
  let html=broken.render({mode:"register"});
  assert.match(html,/Could not read how sign-up works on this server/);
  assert.doesNotMatch(html,password);
  await broken.submit();
  assert.deepEqual(broken.seen.calls.map(c=>c[0]),["/auth/registration","/auth/registration"],"nothing is sent while sign-up waits");
  const older=mount("AuthForm.tsx",{answers:{"/auth/registration":{mode:"invite"}}});
  older.render({mode:"register"});await older.settle();
  html=older.render({mode:"register"});
  assert.match(html,password);
  assert.match(html,/Invite code/);
});

test("an answer for an effect already cleaned up is ignored, as when Strict Mode runs it twice",async()=>{
  const view=mount("AuthForm.tsx",{answers:{"/auth/registration":[new Error("offline"),{mode:"open",confirm_by_email:true}]}});
  view.render({mode:"register"});await view.settle();
  const html=view.render({mode:"register"});
  assert.doesNotMatch(html,/Could not read how sign-up works/);
  assert.doesNotMatch(html,password);
  assert.doesNotMatch(html,/disabled=""/);
});

test("the sign-in form always asks for the password",()=>{
  const view=mount("AuthForm.tsx",{answers:{"/auth/providers":{google:false}}});
  assert.match(view.render({mode:"login"}),password);
});

test("a Google sign-in sent back for too many attempts says so",async()=>{
  const view=mount("AuthForm.tsx",{search:"?error=google_rate_limited",answers:{"/auth/providers":{google:true}}});
  view.render({mode:"login"});await view.settle();
  assert.match(view.render({mode:"login"}),/Too many Google sign-in attempts from this network\./);
});

test("the sign-up link page takes the token out of the address and creates the account with the chosen password",async()=>{
  const view=mount("../app/register/confirm/page.tsx",{hash:"#token=abc",answers:{"/auth/register/confirm":{status:"Your account is ready."}}});
  view.render();await view.settle();
  let html=view.render();
  assert.deepEqual(view.seen.urls,["/register/confirm"],"the token leaves the address bar");
  assert.match(html,password);
  assert.doesNotMatch(html,/has no token/,"the effect running twice keeps the token");
  view.find("input").props.onChange({target:{value:"chosen-password"}});
  view.render();
  await view.submit();
  html=view.render();
  assert.deepEqual(view.seen.calls,[["/auth/register/confirm",{token:"abc",password:"chosen-password"}]]);
  assert.match(html,/Your account is ready\./);
  assert.doesNotMatch(html,password);
});

test("a refused attempt on the link page shows why and can be tried again",async()=>{
  const view=mount("../app/register/confirm/page.tsx",{hash:"#token=abc",answers:{"/auth/register/confirm":new Error("Choose a password of at least 8 characters.")}});
  view.render();await view.settle();view.render();
  await view.submit();
  const html=view.render();
  assert.match(html,/Choose a password of at least 8 characters\./);
  assert.match(html,password,"the token is kept for another try");
});

test("the sign-up link page without a token says so and calls nothing",async()=>{
  const view=mount("../app/register/confirm/page.tsx");
  view.render();await view.settle();
  const html=view.render();
  assert.match(html,/This link has no token/);
  assert.doesNotMatch(html,password);
  assert.deepEqual(view.seen.calls,[]);
});
