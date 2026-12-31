const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");
const {renderToStaticMarkup}=require("react-dom/server");

function show(changes){
  const exports={};
  vm.runInNewContext(ts.transpileModule(fs.readFileSync(`${__dirname}/CVChanges.tsx`,"utf8"),{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText,{exports,require});
  return renderToStaticMarkup(exports.CVChanges({changes:{base:{kind:"profile"},proposed:{kind:"cv",filename:"new.pdf"},sections:[],blockers:[],warnings:[],stale:[],...changes}}));
}
const section=(status,...lines)=>({sections:[{title:"Summary",status,lines}]});

test("both documents are named by their version",()=>{
  const html=show({base:{kind:"cv",id:"b",filename:"base.pdf",fingerprint:"0123456789ab"},proposed:{kind:"cv",id:"p",label:"Engineer — Example",filename:"new.pdf",fingerprint:"fedcba987654"}});
  assert.match(html,/Compared with<\/dt><dd>base\.pdf, version 01234567<span[^>]*>Document b</);
  assert.match(html,/This CV<\/dt><dd>Engineer — Example, version fedcba98<span[^>]*>Document p</);
  assert.match(show({}),/your profile \(no CV is stored\)<\/dd>/);
});

test("an unchanged section says so and keeps its text folded away",()=>{
  const html=show(section("unchanged",{kind:"kept",text:"I build services.",evidence:[{source:"cv",text:"I build services."}]}));
  assert.match(html,/Unchanged<.*<details>.*I build services\./);
  assert.doesNotMatch(html,/Based on|<ins|<del/);
});

test("rephrased, new, moved and dropped lines look different, with their evidence",()=>{
  const line=over=>show(section("changed",{kind:"kept",text:"Now",evidence:[{source:"cv",text:"Now"}],...over}));
  assert.match(line({kind:"reworded",before:"Before",evidence:[{source:"cv",text:"Before"}]}),/Reworded<.*<ins[^>]*>Now<\/ins>.*Instead of: <del>Before<\/del>.*Based on your CV: “Before”/);
  assert.match(line({kind:"reworded",before:"Before",evidence:[{source:"profile",text:"Now"}]}),/Based on your profile: “Now”/);
  assert.match(line({kind:"reworded",evidence:[{source:"cv",text:"Engineer"},{source:"profile",text:"Go"}]}),/Based on your CV: “Engineer”.*Based on your profile: “Go”/);
  assert.match(line({kind:"added",evidence:[{source:"profile",text:"Now"}]}),/Added from your profile<.*<ins[^>]*>Now</);
  assert.match(line({kind:"moved"}),/Moved</);
  assert.match(line({kind:"dropped"}),/Left out<\/span><del>Now<\/del>/);
  const invented=line({kind:"unsupported",evidence:undefined});
  assert.match(invented,/bg-red-100[^>]*>Not in your profile or CV</);
  assert.doesNotMatch(invented,/Based on/);
});

test("warnings and stale sources are shown as text",()=>{
  const html=show({warnings:["Skills left out: <b>Go</b>."],stale:["Facts were corrected."]});
  assert.match(html,/Check before approving/);
  assert.ok(html.indexOf("Facts were corrected.")<html.indexOf("&lt;b&gt;Go"));
});
