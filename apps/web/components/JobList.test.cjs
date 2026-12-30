const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");
const {createElement}=require("react");
const {renderToStaticMarkup}=require("react-dom/server");

function load(){
 const source=fs.readFileSync(`${__dirname}/JobList.tsx`,"utf8");
 const code=ts.transpileModule(source,{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
 const exports={};
 vm.runInNewContext(code,{exports,URLSearchParams,require(name){
  if(name==="next/link")return {default:props=>createElement("a",props)};
  if(name==="@/lib/api")return {apiPage:async()=>({items:[],total:0}),jobHref:job=>`/jobs/${job.id}`};
  if(name==="./UI")return {Empty:()=>null,ErrorMessage:()=>null,Score:()=>null};
  if(name==="./ApplicationHistory")return {historyChip:()=>""};
  if(name==="./Availability")return {availability:()=>"",closedName:()=>""};
  return require(name);
 }});
 return exports;
}
const query=path=>new URLSearchParams(path.split("?")[1]);

test("the applied control sets applied in the list query, and All leaves it out",()=>{
 const {listPath}=load();
 assert.equal(query(listPath(false,"",false,0)).has("applied"),false);
 assert.equal(query(listPath(false,"",false,0,"")).has("applied"),false);
 assert.equal(query(listPath(false,"",false,0,"only")).get("applied"),"only");
 const hidden=listPath(true,"Go",true,50,"hide");
 assert.ok(hidden.startsWith("/matches?"));
 const q=query(hidden);
 for(const [key,value] of Object.entries({applied:"hide",q:"Go",state:"accepted",min_score:"70",offset:"50",open:"true",fields:"summary"}))assert.equal(q.get(key),value,key);
});
test("the control offers All, Not applied and Applied, and marks the one in use",()=>{
 const {AppliedFilter,appliedViews}=load();
 assert.equal(JSON.stringify(appliedViews.map(view=>[view.value,view.label])),JSON.stringify([["","All"],["hide","Not applied"],["only","Applied"]]));
 for(const view of appliedViews){
  const html=renderToStaticMarkup(createElement(AppliedFilter,{value:view.value,onChange(){}}));
  assert.equal((html.match(/aria-pressed="true"/g)||[]).length,1);
  assert.match(html,new RegExp(`aria-pressed="true" class="btn">${view.label}<`));
 }
 const chosen=[];
 const tree=AppliedFilter({value:"",onChange:value=>chosen.push(value)});
 for(const button of tree.props.children)button.props.onClick();
 assert.deepEqual(chosen,["","hide","only"]);
});
test("a job applied to here says so, and only then",()=>{
 const {AppliedChip}=load();
 const chip=job=>renderToStaticMarkup(createElement(AppliedChip,{job}));
 assert.match(chip({applied_here:true}),/>You applied<\/span>/);
 assert.equal(chip({applied_here:false}),"");
 assert.equal(chip({}),"");
});
