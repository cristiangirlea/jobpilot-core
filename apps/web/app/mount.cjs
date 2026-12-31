const fs=require("node:fs");
const path=require("node:path");
const vm=require("node:vm");
const ts=require("typescript");

const root=path.join(__dirname,"..");
const settle=async()=>{for(let i=0;i<30;i++)await new Promise(setImmediate)};
const answer=(status,body)=>({ok:status<400,status,headers:{get:()=>null},json:async()=>{if(body===undefined)throw new SyntaxError("not JSON");return body}});

// Runs a page with its real components and API client on a small hook runtime,
// over a fake fetch, until its effects have settled. strict runs each new effect,
// its cleanup and the effect again, as React does on the development server.
function mount(file,respond,{search="",hash="",params={id:"x-1"},confirm=()=>true,strict=false,globals:more={},createElement}={}){
  const modules=new Map(),slots=new Map(),setters=new Map(),stack=[],sent=[],moved=[];let effects=[],tree;const listeners=new Set(),timers=new Map();
  const hook=make=>{const c=stack.at(-1),k=`${c.key}#${c.n++}`;if(!slots.has(k))slots.set(k,make());return [slots.get(k),k]};
  const same=(a,b)=>a&&b&&a.length===b.length&&a.every((x,i)=>Object.is(x,b[i]));
  const useMemo=(make,deps)=>{const [s]=hook(()=>({}));if(!("value" in s)||!same(s.deps,deps)){s.value=make();s.deps=deps}return s.value};
  const react={useMemo,useCallback:(f,deps)=>useMemo(()=>f,deps),forwardRef:render=>props=>render(props,null),
    useState(initial){const [v,k]=hook(()=>typeof initial==="function"?initial():initial);if(!setters.has(k))setters.set(k,x=>slots.set(k,typeof x==="function"?x(slots.get(k)):x));return [v,setters.get(k)]},
    useRef:initial=>hook(()=>({current:initial}))[0],useId:()=>hook(()=>`id-${slots.size}`)[0],
    useEffect(run,deps){const [s]=hook(()=>({}));if(!s.ran||!same(s.deps,deps)){const first=!s.ran;s.ran=true;s.deps=deps;effects.push(()=>{s.clean?.();if(strict&&first)run()?.();const c=run();s.clean=typeof c==="function"?c:null})}}};
  const location={pathname:"/page",search,hash,href:""},before=[];
  const at=to=>{moved.push(to);location.search=/\?[^#]*/.exec(to)?.[0]??""};
  const history={replaceState:(_state,_title,to)=>at(to),pushState:(_state,_title,to)=>{before.push(location.search);at(to)}};
  const kept={jobpilot_token:"session"},element=(type,props,key)=>({type,props,key});
  let timer=0;
  const listening={addEventListener:(type,run)=>listeners.add({type,run}),removeEventListener:(type,run)=>listeners.forEach(l=>l.type===type&&l.run===run&&listeners.delete(l))};
  const page={hidden:false,createElement,...listening};
  const globals={...more,confirm,process:{env:{}},Error,Headers,FormData,URLSearchParams,location,history,Event,window:{location,history,...listening,dispatchEvent:event=>fire(event.type)},
    localStorage:{getItem:k=>kept[k]??null,setItem:(k,v)=>{kept[k]=v},removeItem:k=>{delete kept[k]}},setTimeout:(run,after)=>{timers.set(++timer,{run,after});return timer},clearTimeout:id=>timers.delete(id),document:page,
    fetch:async(url,options={})=>{const request=`${options.method||"GET"} ${url.replace(/^.*\/api/,"")}`;sent.push(request);return respond(request,options.body)}};
  const fire=type=>[...listeners].forEach(l=>l.type===type&&l.run());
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
  let Page=load(path.join(root,file)).default;
  const leave=()=>slots.forEach(s=>s?.clean?.());
  const render=()=>{effects=[];tree=element(Page,{});return text(tree,"")};
  return {sent,moved,kept,location,fire,timers,leave,
    // The browser's Back, to the address before the last one pushed.
    back(){if(!before.length)throw new Error("nothing to go back to");location.search=before.pop();fire("popstate");return this.run()},
    show(seen){page.hidden=!seen;fire("visibilitychange")},
    // Lets that much time pass once: every timer due by then runs.
    async pass(ms){const due=[...timers].filter(([,t])=>t.after<=ms);for(const [id,t] of due){timers.delete(id);t.run()}await settle();return due.length},
    // Follows a link to another page: the modules stay, the components do not.
    follow(next){leave();slots.clear();Page=load(path.join(root,next)).default;return this.run()},
    async run(){for(let i=0;i<5;i++){render();for(const effect of effects)effect();await settle()}return render()},
    find(match){let hit;(function walk(n){if(hit||!n||typeof n!=="object")return;if(Array.isArray(n))return n.forEach(walk);
      if(match(n))return void(hit=n);walk(n.shown);walk(n.props?.children)})(tree);return hit}};
}

module.exports={mount,answer,settle,root};
