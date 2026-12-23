const {test}=require("node:test");
const assert=require("node:assert/strict");
const {mount,answer}=require("../mount.cjs");

const given={operator:"Example <b>Operator</b>",contact:"privacy@example.com",retention:"Until you delete it.",backups:"Thirty days.",minimum_age:"18",
  stored:[{key:"cvs",description:"Your CVs."},{key:"answers",description:"Your answers."}],
  recipients:[{name:"Google",receives:"That you sign in here."}],other_recipients:["Example Hosting"]};
const unset={...given,operator:"",contact:"",retention:"",backups:"",minimum_age:"",other_recipients:[]};
const open=async(info,{signedIn=true}={})=>{
  const page=mount("app/privacy/page.tsx",()=>typeof info==="object"&&"status" in info?info:answer(200,info));
  if(!signedIn)delete page.kept.jobpilot_token;
  return {page,shown:await page.run()};
};
const missing=[/not given a name here/,/not given a contact address here/,/not said how long data is kept/,/not said how long deleted data stays in backups/,/not given a minimum age/,/not named any others/];

test("the page shows what the operator set and everything the server lists",async()=>{
  const {page,shown}=await open(given);
  for(const text of [given.operator,given.contact,given.retention,given.backups,given.minimum_age,"Your CVs.","Your answers.","Google","That you sign in here.","Example Hosting"])assert.ok(shown.includes(text),text);
  for(const text of missing)assert.doesNotMatch(shown,text);
  assert.match(shown,/contact the operator:/);
  assert.deepEqual(page.sent,["GET /privacy"]);
});

test("what the operator has not given is said plainly, and nothing is made up for it",async()=>{
  const {shown}=await open(unset);
  for(const text of missing)assert.match(shown,text);
  assert.match(shown,/ask the operator of this server/);
  assert.doesNotMatch(shown,/undefined|null|contact the operator:/);
});

test("the page says what the law and the issue ask of it",async()=>{
  const {shown}=await open(given);
  for(const text of [/No application is sent to an employer unless you approve it\./,/to provide the service you signed up for/,/health, religion/,/photos and your birth date/,/Download my data/,/Correct it\./,/Delete my account/,/breach/,/Minimum age/])assert.match(shown,text);
});

test("the page claims no more than the server does",async()=>{
  const {shown}=await open(given);
  for(const text of [
    /everything stored for it is gone from the database at once/,/One you pasted in keeps the text and link you gave it, so leave personal details out/,
    /Deleting a single thing can leave copies/,/An answer stays in the applications already prepared with it, and in the notification/,/corrections proposed for your profile/,/keeps the file's name and fingerprint/,
    /network address they come from, and a hash of the email address, in its memory\. These never go into the database, and are gone at the latest when the server restarts/,
    /What the server's memory and log hold is not in it/,/an email address that an email could not be sent to, and the internal ids of accounts, applications/,
    /No deletion reaches the server's log/,/a hash and the first characters are stored/,/stays until the account is deleted/,
    /Only this page, the sign-in pages and the server's health status need no account/,
  ])assert.match(shown.replace(/\s+/g," "),text);
  assert.doesNotMatch(shown,/without any tie to you|Nothing is sent to an employer|When you delete something|up to an hour/);
});

test("a visitor without a session reads the page and is sent nowhere",async()=>{
  for(const [signedIn,back] of [[true,"/settings"],[false,"/login"]]){
    const {page,shown}=await open(given,{signedIn});
    assert.match(shown,/Who runs this server/);
    assert.deepEqual(page.moved,[]);
    assert.equal(page.location.href,"");
    assert.ok(page.find(n=>n.props?.href===back),back);
    assert.equal(!!page.find(n=>n.props?.href==="/settings"),signedIn);
  }
});

test("only a plain address or an https page becomes a contact link",async()=>{
  const links=async contact=>{const {page,shown}=await open({...given,contact});assert.ok(shown.includes(contact),contact);return page.find(n=>n.type==="a")?.props.href};
  assert.equal(await links("privacy@example.com"),"mailto:privacy@example.com");
  assert.equal(await links("first.last+data@mail.example.com"),"mailto:first.last+data@mail.example.com");
  assert.equal(await links("https://example.com/privacy?x=1"),"https://example.com/privacy?x=1");
  for(const text of ["javascript:alert(1)","http://example.com","Write to privacy@example.com","privacy@example.com?bcc=other@example.com","Privacy <privacy@example.com>","https:// example.com","data:text/html,https://example.com","privacy@example"])
    assert.equal(await links(text),undefined,text);
});

test("a failed or incomplete answer is an error, never an empty policy",async()=>{
  for(const info of [answer(500,{error:"Something went wrong."}),answer(200),{},{...given,stored:[]},{...given,stored:undefined},{...given,recipients:undefined},{...given,other_recipients:null}]){
    const {shown}=await open(info);
    assert.match(shown,/Could not read this server's privacy information/);
    assert.doesNotMatch(shown,/Who runs this server|Loading/);
  }
});
