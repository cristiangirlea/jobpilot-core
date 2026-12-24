const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const postcss=require("postcss");
const {mount,answer}=require("./mount.cjs");

// Nothing here lays a page out: these hold the classes and rules that keep the
// pages from scrolling sideways, which were measured in a browser.

const later=new Date(Date.now()+864e5).toISOString();
const answers={
  "GET /me":{email:"a@example.test",admin:true,agent_tokens:"write",email_verified:true},
  "GET /tokens":[{id:"t-1",name:"Example",token_prefix:"abc",scopes:["read"],created_at:later}],
  "GET /invites":[{id:"i-1",note:"Example",code_prefix:"abc",created_at:later,expires_at:later}],
  "GET /account/settings":{quiet_application_days:14},"GET /ai/status":{enabled:false,provider:"",backup:""},"GET /health":{sending:false},
  "GET /discovery/sources":[{id:"s-1",provider:"greenhouse",name:"Example board",identifier:"example",search_query:"",excluded_search_query:"",active:false,version:1}],
  "GET /applications":[{id:"a-1",status:"draft",updated_at:later,job:{title:"Example role",company:"Example"}}],
  "GET /outbox":[{id:"o-1",status:"needs_review",channel:"manual",version:1,cv_document_id:"c-1",blockers:[],notices:[],form:[],job:{id:"j-1",title:"Example role",company:"Example"},
    answers:[{field:"q",label:"Example question?",answer:"Yes",source:"ai_backup",required:true,needs_review:true}],cv:{id:"c-1",kind:"base",filename:"cv.md",approved:true}}],
  "GET /cv":Array.from({length:100},(_,i)=>({id:`c-${i+1}`,kind:"base",filename:`cv-${i+1}.md`,format:"md",size_bytes:1,approved:true})),
};
const open=async file=>{const page=mount(file,request=>answer(200,answers[request]??(/GET \/discovery\/(runs|sugg)/.test(request)?[]:{items:[],total:0})));await page.run();return page};
const classes=node=>String(node?.props?.className??"").split(" ");
// Every element of the kind, with the elements around it.
function all(page,type){
  const found=[];
  page.find(root=>{(function walk(node,above){
    if(!node||typeof node!=="object")return;
    if(Array.isArray(node))return node.forEach(x=>walk(x,above));
    if(node.type===type)found.push({node,above});
    const inside=typeof node.type==="string"?[...above,node]:above;
    walk(node.shown,inside);if(!node.shown)walk(node.props?.children,inside);
  })(root,[]);return true});
  return found;
}

test("the page beside the menu shrinks to the window, and a table scrolls inside its card",async()=>{
  const page=await open("app/settings/page.tsx");
  const [main]=all(page,"main");
  assert.ok(classes(main.node).includes("min-w-0"));
  const tables=all(page,"table");
  assert.equal(tables.length,2);
  for(const {above} of tables)assert.ok(classes(above.at(-1)).includes("overflow-x-auto"));
});

const holding=(page,type,text)=>all(page,type).find(({node})=>[].concat(node.props?.children).includes(text)).above;

test("a discovery source's buttons go below its name when there is no room beside it",async()=>{
  const row=holding(await open("app/discovery/page.tsx"),"p","Example board").at(-3);
  assert.ok(classes(row).includes("flex")&&classes(row).includes("flex-wrap"));
});

test("an application's status keeps its width",async()=>{
  const page=await open("app/applications/page.tsx");
  const chip=all(page,"span").find(({node})=>node.props.children==="draft");
  assert.ok(classes(chip.node).includes("shrink-0"));
});

test("an answer and the CV chooser in the outbox take a line of their own before they get narrow",async()=>{
  const page=await open("app/outbox/page.tsx");
  page.find(n=>n.type==="button"&&n.key==="o-1").props.onClick();await page.run();
  page.find(n=>n.type==="button"&&n.props.children==="Choose CV").props.onClick();await page.run();
  assert.ok(all(page,"button").some(({node})=>node.props.children==="Show older CVs"));
  const question=all(page,"p").find(({node})=>[].concat(node.props.children)[0]==="Example question?").above;
  const chooser=all(page,"select").at(-1).above;
  for(const above of [question,chooser]){
    for(const name of ["grow","basis-48","min-w-0"])assert.ok(classes(above.at(-1)).includes(name),name);
    for(const name of ["flex","flex-wrap"])assert.ok(classes(above.at(-2)).includes(name),name);
  }
});

test("a grid item shrinks to its column, a long word breaks, and buttons and tables keep words whole",()=>{
  const css=postcss.parse(fs.readFileSync(path.join(__dirname,"globals.css"),"utf8"));
  const value=(selector,prop)=>{let found;css.walkRules(rule=>{if(rule.selectors.includes(selector))rule.walkDecls(prop,d=>{found={value:d.value,layer:rule.parent.type==="atrule"?`${rule.parent.name} ${rule.parent.params}`:""}})});return found};
  // In that layer a min-w-* class on the item still wins.
  assert.deepEqual(value(".grid > *","min-width"),{value:"0",layer:"layer components"});
  assert.equal(value("body","overflow-wrap").value,"anywhere");
  for(const kept of ["button","table",".btn",".btn-primary",".btn-secondary"])assert.equal(value(kept,"overflow-wrap").value,"break-word");
});
