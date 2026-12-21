const {test}=require("node:test");
const assert=require("node:assert/strict");
const {spawnSync}=require("node:child_process");
const fs=require("node:fs");
const path=require("node:path");
const {ESLint}=require("eslint");

const eslint=new ESLint({cwd:__dirname});
// found lints text as if it were the named file and returns what was reported.
async function found(filePath,code){
  const [result]=await eslint.lintText(code,{filePath});
  assert.ok(result,`${filePath} is not linted`);
  return result.messages.map(m=>({rule:m.ruleId,error:m.severity===2,fatal:!!m.fatal}));
}
const rules=messages=>messages.map(m=>m.rule);

test("a hook called under a condition in a page is an error",async()=>{
  const messages=await found("app/example/page.tsx",'"use client";\nimport {useState} from "react";\nexport default function Page({on}:{on:boolean}){if(on){useState(0)}return <p>text</p>}\n');
  assert.deepEqual(messages,[{rule:"react-hooks/rules-of-hooks",error:true,fatal:false}]);
});

test("an apostrophe in text is allowed and a stray > is not",async()=>{
  const page=text=>`export default function Page(){return <p>${text}</p>}\n`;
  assert.deepEqual(rules(await found("app/example/page.tsx",page("the employer's form"))),[]);
  assert.deepEqual(await found("app/example/page.tsx",page("a > b")),[{rule:null,error:true,fatal:true}]);
});

test("a test file may load modules with require, and a page may not",async()=>{
  const code='const fs=require("node:fs");\nfs.existsSync(".");\n';
  assert.deepEqual(rules(await found("app/example/page.test.cjs",code)),[]);
  assert.deepEqual(rules(await found("lib/example.ts",code)),["@typescript-eslint/no-require-imports"]);
});

test("an unused variable is reported, and a key left out before a rest is not",async()=>{
  assert.deepEqual(rules(await found("app/example/page.test.cjs","const unused=1;\n")),["@typescript-eslint/no-unused-vars"]);
  assert.deepEqual(rules(await found("app/example/page.test.cjs","const {version,...rest}={version:1,name:''};\nmodule.exports=rest;\n")),[]);
});

test("a file that cannot be read as code fails",async()=>{
  const messages=await found("app/example/page.tsx","export default function Page({\n");
  assert.equal(messages.length,1);
  assert.equal(messages[0].fatal,true);
});

test("every source file of the app is linted",async()=>{
  const sources=[];
  (function walk(dir){
    for(const entry of fs.readdirSync(path.join(__dirname,dir),{withFileTypes:true})){
      const file=dir?`${dir}/${entry.name}`:entry.name;
      if(entry.isDirectory()){if(!["node_modules",".next","out","build"].includes(entry.name))walk(file)}
      else if(/\.(ts|tsx|js|mjs|cjs)$/.test(entry.name)&&file!=="next-env.d.ts")sources.push(file);
    }
  })("");
  for(const known of ["lib/api.ts","app/cv/page.tsx","app/cv/page.test.cjs","eslint.config.mjs"])assert.ok(sources.includes(known),known);
  const linted=new Set((await eslint.lintFiles(["."])).map(result=>path.relative(__dirname,result.filePath).split(path.sep).join("/")));
  assert.deepEqual(sources.filter(file=>!linted.has(file)),[]);
});

// The script itself, pointed at one file from standard input instead of the whole app.
function lintScript(code){
  const args=require("./package.json").scripts.lint.split(" ");
  assert.equal(args[0],"eslint");
  assert.ok(args.includes("."),"the lint script covers the whole app");
  const rest=args.slice(1).flatMap(a=>a==="."?["--stdin","--stdin-filename","app/example/page.test.cjs"]:[a]);
  const pkg=require.resolve("eslint/package.json");
  return spawnSync(process.execPath,[path.join(path.dirname(pkg),require(pkg).bin.eslint),...rest],{cwd:__dirname,input:code,encoding:"utf8"});
}

test("the lint script passes clean code and fails on a warning",()=>{
  const clean=lintScript("module.exports=1;\n");
  assert.equal(clean.status,0,clean.stdout+clean.stderr);
  const warned=lintScript("const unused=1;\n");
  assert.equal(warned.status,1,warned.stdout+warned.stderr);
  assert.match(warned.stdout,/no-unused-vars/);
  assert.match(warned.stdout,/0 errors, 1 warning/);
});
