const {test}=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const ts=require("typescript");
const {renderToStaticMarkup}=require("react-dom/server");

function load(){
 const source=fs.readFileSync(`${__dirname}/JobRequirements.tsx`,"utf8");
 const code=ts.transpileModule(source,{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS}}).outputText;
 const exports={};
 vm.runInNewContext(code,{exports,require});
 return exports;
}
const mount=extraction=>renderToStaticMarkup(load().JobRequirements({extraction}));
const extraction={
 required:[{skills:["Go","Rust"],quote:"Go or Rust in production"}],
 nice_to_have:null,
 stack:[{skills:["PostgreSQL"],quote:"We run PostgreSQL"}],
 seniority:{level:"senior",quote:"Senior Backend Engineer"},
 min_years:5,
 constraints:[{kind:"work_authorization",value:"EU",hard:true,quote:"Must hold an EU work permit"},{kind:"travel",value:"",hard:false,quote:"Some travel"}],
};

test("a job scored by the rules shows no requirements",()=>{
 assert.equal(mount(undefined),"");
});
test("entries, experience and conditions show with their quotes",()=>{
 const html=mount(extraction);
 for(const text of ["What the posting asks for","Required","Go or Rust","Go or Rust in production","Team stack","We run PostgreSQL","senior","Senior Backend Engineer","5 years","Work authorization","required","Must hold an EU work permit","travel","preferred","Some travel"])assert.ok(html.includes(text),text);
 assert.doesNotMatch(html,/Bonus/);
});
test("an unspecified level and no years leave the experience block out",()=>{
 const html=mount({...extraction,seniority:{level:"unspecified",quote:null},min_years:null});
 assert.doesNotMatch(html,/Experience/);
});
test("the employer's text is escaped, never markup",()=>{
 const html=mount({...extraction,required:[{skills:["<b>Go</b>"],quote:"<script>alert(1)</script>"}]});
 assert.doesNotMatch(html,/<script>|<b>Go/);
 assert.match(html,/&lt;script&gt;/);
});
