"use client";import {useEffect,useRef,useState} from "react";import {useRouter} from "next/navigation";import {Shell} from "@/components/Shell";import {Header,Field,ErrorMessage,CopyButton} from "@/components/UI";import {API,LOCAL_SERVER,api,token} from "@/lib/api";import {useMe} from "@/components/useMe";import {memberDraftsText} from "@/components/MemberDrafts";import {YourData} from "@/components/YourData";import type {AccountSettings,AgentToken,AgentTokenCreated,Invite,InviteCreated,Me} from "@/lib/types";

// The address the connector must be given: the API's, from the browser's view of
// it. None for the connector's own default. The connector drops one final /api,
// so that stays where the path before it ends in /api too.
function connectorAddress(){
  const base=new URL(API,window.location.origin).href.replace(/\/$/,""),server=base.replace(/\/api$/,"");
  return server===LOCAL_SERVER?"":server.endsWith("/api")?base:server;
}
// No shell reads any of these characters as anything but text.
const plain=(address:string)=>/^[A-Za-z0-9.:\/_-]+$/.test(address);

function when(value?:string){return value?new Date(value).toLocaleDateString():"—"}

// GoogleLink links a Google account to this one, after which it can sign in
// with Google. It shows only when the API has Google configured.
function GoogleLink(){
  const [enabled,setEnabled]=useState(false);
  const [linked,setLinked]=useState(false);
  useEffect(()=>{api<{google:boolean}>("/auth/providers").then(p=>setEnabled(p.google)).catch(()=>setEnabled(false));setLinked(new URLSearchParams(window.location.search).get("google")==="linked")},[]);
  if(!enabled)return null;
  return <section className="card md:col-span-2">
    <h2 className="font-semibold">Sign in with Google</h2>
    <p className="muted mt-2 mb-4">Link a Google account to sign in with it from now on. Your password keeps working.</p>
    {linked&&<p className="mb-4 text-sm font-semibold text-moss">Google account linked.</p>}
    <a className="btn-secondary inline-flex" href={`${API}/auth/google/start?link=1`}>Link a Google account</a>
  </section>;
}

// With the policy off, a member keeps the list of tokens made before, to revoke them.
function Tokens({policy}:{policy:Me["agent_tokens"]}){
  const off=policy==="off";
  const [tokens,setTokens]=useState<AgentToken[]>([]);
  const [name,setName]=useState("");
  const [canWrite,setCanWrite]=useState(false);
  const [days,setDays]=useState(0);
  const [created,setCreated]=useState<AgentTokenCreated|null>(null);
  const [error,setError]=useState("");
  const load=()=>api<AgentToken[]>("/tokens").then(setTokens).catch(e=>setError(e.message));
  useEffect(()=>{load()},[]);
  const create=async()=>{
    setError("");
    try{
      const made=await api<AgentTokenCreated>("/tokens",{method:"POST",body:JSON.stringify({name,scopes:canWrite?["read","write"]:["read"],expires_in_days:days})});
      setCreated(made);setName("");setCanWrite(false);setDays(0);load();
    }catch(e){setError((e as Error).message)}
  };
  const revoke=async(t:AgentToken)=>{
    // Revocation is immediate and cannot be undone, and the backend has no
    // way to tell a misclick from an intention, so the confirm is the only
    // guard there is.
    if(!confirm(`Revoke "${t.name}"? ${off?"It stays unusable even if agent tokens are turned on again":"Anything using it stops working on its next request"}, and this cannot be undone.`))return;
    setError("");
    try{await api(`/tokens/${t.id}`,{method:"DELETE"});load()}catch(e){setError((e as Error).message)}
  };
  const live=tokens.filter(t=>!t.revoked_at);
  const address=created?connectorAddress():"";
  if(off&&!live.length&&!error)return null;
  return <section className="card md:col-span-2">
    <h2 className="font-semibold">Agent tokens</h2>
    <p className="muted mt-2 mb-4">{off?"Agent tokens are turned off for your account on this server, so the ones you made earlier do not work. Revoke those you no longer need.":"Long-lived tokens for the MCP server, scripts, or anything that is not this browser. A token can be revoked at any time, which takes effect immediately, and it never gives access to this page."}</p>
    <ErrorMessage message={error}/>
    {created&&<div className="mb-4 rounded-xl border border-amber-200 bg-amber-50 px-4 py-3">
      <p className="text-sm font-semibold text-amber-900">Copy this now. It is not stored and cannot be shown again.</p>
      <div className="mt-2 flex items-center gap-2"><code className="flex-1 overflow-x-auto rounded-lg bg-white px-3 py-2 text-xs">{created.token}</code><CopyButton text={created.token}/></div>
      <p className="muted mt-3 text-xs">For your first connector in Claude Code, build the MCP server, then fill in the marked parts of this template:</p>
      {/* It ends in a placeholder: a shell refuses the line until the path is filled in. */}
      <code className="mt-1 block overflow-x-auto rounded-lg bg-white px-3 py-2 text-xs">claude mcp add --scope user jobpilot -e JOBPILOT_TOKEN=<mark>{"<token>"}</mark>{address&&<> -e JOBPILOT_API_URL={plain(address)?address:<mark>{"<this server's address>"}</mark>}</>} -- <mark>{"<path to jobpilot-mcp>"}</mark></code>
      <p className="muted mt-2 text-xs">With a <code>jobpilot</code> connector already registered, replace the token in it instead. A script needs no connector: save the token to a file and name that file in <code>JOBPILOT_TOKEN_FILE</code>{address&&<>, with this server's address, <code>{address}</code>, in <code>JOBPILOT_API_URL</code></>}.</p>
      <button className="btn-secondary mt-3 !px-3 !py-1.5 text-xs" onClick={()=>setCreated(null)}>Done</button>
    </div>}
    {!off&&<div className="grid gap-3 sm:grid-cols-[1fr_auto_auto_auto] sm:items-end">
      <Field label="Name"><input value={name} placeholder="Claude Code on this laptop" onChange={e=>setName(e.target.value)}/></Field>
      {policy==="write"&&<Field label="Access"><select value={canWrite?"write":"read"} onChange={e=>setCanWrite(e.target.value==="write")}><option value="read">Read only</option><option value="write">Read and write</option></select></Field>}
      <Field label="Expires"><select value={days} onChange={e=>setDays(Number(e.target.value))}><option value={0}>Never</option><option value={30}>30 days</option><option value={90}>90 days</option><option value={365}>365 days</option></select></Field>
      <button className="btn-primary" disabled={!name.trim()} onClick={create}>Create token</button>
    </div>}
    {live.length>0&&<div className="mt-5 overflow-x-auto"><table className="w-full text-sm"><thead><tr className="text-left text-xs uppercase tracking-wide text-ink/45"><th className="pb-2">Name</th><th className="pb-2">Token</th><th className="pb-2">Access</th><th className="pb-2">Last used</th><th className="pb-2">Expires</th><th className="pb-2"></th></tr></thead><tbody>
      {live.map(t=><tr key={t.id} className="border-t border-black/5"><td className="py-2 font-semibold">{t.name}</td><td className="py-2"><code className="text-xs">jpat_{t.token_prefix}…</code></td><td className="py-2">{t.scopes.includes("write")?"Read and write":"Read only"}</td><td className="py-2">{when(t.last_used_at)}</td><td className="py-2">{t.expires_at?when(t.expires_at):"Never"}</td><td className="py-2 text-right"><button className="btn-secondary !px-3 !py-1.5 text-xs" onClick={()=>revoke(t)}>Revoke</button></td></tr>)}
    </tbody></table></div>}
    {!off&&live.length===0&&<p className="muted mt-4 text-sm">No active tokens.</p>}
  </section>;
}

// Invites shows only for the accounts the server names as admins; anyone
// else gets a 403 with this text, and the section stays hidden. It asks
// once it is known who asks (admin is null when that could not be read), and
// again when they turn out to be an admin.
const notAdmin="Only an admin of this server can manage invites.";

function Invites({admin}:{admin:boolean|null|undefined}){
  // Another tab may have signed in as someone else, whose invites are not this page's.
  const [session]=useState(token);
  const [invites,setInvites]=useState<Invite[]|null>(null);
  const [note,setNote]=useState("");
  const [days,setDays]=useState(14);
  const [created,setCreated]=useState<InviteCreated|null>(null);
  const [error,setError]=useState("");
  const [unread,setUnread]=useState("");
  // Only the newest answer is shown: an older one may lack an invite just made.
  const asked=useRef(0);
  const load=()=>{
    const mine=++asked.current;
    return api<Invite[]>("/invites").then(list=>{if(mine===asked.current){setInvites(list);setUnread("")}})
      .catch(e=>{if(mine===asked.current&&e.message!==notAdmin)setUnread(e.message)});
  };
  useEffect(()=>{if((admin||admin===null)&&token()===session)load()},[admin,session]);
  const create=async()=>{
    setError("");
    try{const made=await api<InviteCreated>("/invites",{method:"POST",body:JSON.stringify({note,expires_in_days:days})});setCreated(made);setNote("");load()}catch(e){setError((e as Error).message)}
  };
  const remove=async(x:Invite)=>{
    if(!confirm("Withdraw this invite? Its code stops working at once."))return;
    setError("");
    try{await api(`/invites/${x.id}`,{method:"DELETE"});load()}catch(e){setError((e as Error).message)}
  };
  if(invites===null&&!error&&!unread)return null;
  const link=created?`${window.location.origin}/register?invite=${encodeURIComponent(created.code)}`:"";
  return <section className="card md:col-span-2">
    <h2 className="font-semibold">Invites</h2>
    <p className="muted mt-2 mb-4">Sign-up on this server needs an invite. Each code creates one account and expires on its own.</p>
    <ErrorMessage message={error||unread}/>
    {created&&<div className="mb-4 rounded-xl bg-amber-50 p-4">
      <p className="text-sm font-semibold">Copy this invite link now. The code is not stored and cannot be shown again.</p>
      <div className="mt-2 flex items-center gap-2"><code className="flex-1 overflow-x-auto rounded-lg bg-white px-3 py-2 text-xs">{link}</code><CopyButton text={link}/></div>
    </div>}
    <div className="grid gap-3 md:grid-cols-[1fr_auto_auto] md:items-end">
      <Field label="Who it is for (only you see this)"><input value={note} maxLength={200} onChange={e=>setNote(e.target.value)}/></Field>
      <Field label="Expires after"><select value={days} onChange={e=>setDays(Number(e.target.value))}><option value={1}>1 day</option><option value={7}>7 days</option><option value={14}>14 days</option><option value={30}>30 days</option><option value={90}>90 days</option></select></Field>
      <button className="btn-primary" onClick={create}>Create invite</button>
    </div>
    {invites&&invites.length>0&&<div className="mt-5 overflow-x-auto"><table className="w-full text-sm"><thead><tr className="text-left text-xs uppercase tracking-wide text-ink/45"><th className="pb-2">For</th><th className="pb-2">Code</th><th className="pb-2">Created</th><th className="pb-2">Status</th><th className="pb-2"></th></tr></thead><tbody>
      {invites.map(x=><tr key={x.id} className="border-t border-black/5"><td className="py-2">{x.note||"—"}</td><td className="py-2"><code className="text-xs">jpi_{x.code_prefix}…</code></td><td className="py-2">{when(x.created_at)}</td><td className="py-2">{x.used_at?`Used ${when(x.used_at)}`:new Date(x.expires_at)<new Date()?"Expired":`Open until ${when(x.expires_at)}`}</td><td className="py-2 text-right">{!x.used_at&&<button className="btn-secondary !px-3 !py-1.5 text-xs" onClick={()=>remove(x)}>Withdraw</button>}</td></tr>)}
    </tbody></table></div>}
    {invites&&invites.length===0&&<p className="muted mt-4 text-sm">No invites yet.</p>}
  </section>;
}

function QuietReminders(){
  const [days,setDays]=useState<number|null>(null);
  const [error,setError]=useState("");
  const [saved,setSaved]=useState(false);
  const [saving,setSaving]=useState(false);
  useEffect(()=>{api<AccountSettings>("/account/settings").then(x=>setDays(x.quiet_application_days)).catch(e=>setError((e as Error).message))},[]);
  async function save(){
    setError("");setSaved(false);setSaving(true);
    try{const x=await api<AccountSettings>("/account/settings",{method:"PUT",body:JSON.stringify({quiet_application_days:days})});setDays(x.quiet_application_days);setSaved(true)}catch(e){setError((e as Error).message)}finally{setSaving(false)}
  }
  return <section className="card md:col-span-2">
    <h2 className="font-semibold">Quiet application reminders</h2>
    <p className="muted mt-2 mb-4">Remind me when an applied or interview application has no status change. Reminders open only during the 60 days after the chosen number of quiet days is reached.</p>
    <ErrorMessage message={error}/>
    <Field label="Days without a status change"><input type="number" min={1} max={365} step={1} value={days??""} disabled={days===null||saving} onChange={e=>{setDays(Number(e.target.value));setSaved(false)}}/></Field>
    <button className="btn-primary mt-4" onClick={save} disabled={days===null||!Number.isInteger(days)||days<1||days>365||saving}>{saving?"Saving...":"Save reminders"}</button>
    {saved&&<p className="mt-3 text-sm text-emerald-700">Reminder settings saved.</p>}
  </section>;
}

type AIStatus={enabled:boolean;provider:string;backup:string};

// What writes the drafts on this server, read from /api/ai/status.
function GenerationModeCard({ai}:{ai:AIStatus|null|undefined}){
  const text=ai===undefined?"Checking the AI provider…"
    :ai===null?"Could not read the AI provider's status. Whenever the provider cannot answer, drafts come from the deterministic templates."
    :ai.enabled?`Drafts are written by ${ai.provider}${ai.backup?`, with ${ai.backup} as the backup`:""}, from your stored facts only, and wait for your review. The deterministic templates write them when the provider fails or a call budget runs out.`
    :"Deterministic templates are active. They use only profile, experience, skill, and project data—no API key required.";
  return <section className="card"><h2 className="font-semibold">Generation mode</h2><p className="muted mt-2">{text}</p>{ai&&!ai.enabled&&<span className="mt-4 inline-block rounded-full bg-emerald-50 px-3 py-1 text-xs font-bold text-emerald-700">OFFLINE-SAFE</span>}</section>;
}

function GenerationMode(){
  const [ai,setAI]=useState<AIStatus|null|undefined>(undefined);
  useEffect(()=>{api<AIStatus>("/ai/status").then(setAI).catch(()=>setAI(null))},[]);
  return <GenerationModeCard ai={ai}/>;
}

// SafetyBoundaries says what this server may send, by its health's sending
// flag. Until health confirms it (null: pending, failed, or no boolean flag)
// the text makes no claim either way about sending.
function SafetyBoundaries({sending}:{sending:boolean|null}){
  return <section className="card"><h2 className="font-semibold">Safety boundaries</h2><p className="muted mt-2">{sending===true
    ?"This server sends applications you approve in the outbox to the employer's own form where JobPilot can fill it in; any other application comes back to you to send yourself. Nothing is sent without your approval."
    :sending===false
    ?"This server does not send applications. Sending is off unless the server enables it, and even then only what you approve in the outbox is sent."
    :"Applications are sent only after you approve them in the outbox, and only when this server has sending enabled."} No browser automation, no CAPTCHA bypass, and no LinkedIn or Indeed submission.</p></section>;
}

// healthSending reads the sending flag from a health answer: only a real
// boolean counts, and a failed call or a missing flag stays unknown.
function healthSending(health:Promise<unknown>):Promise<boolean|null>{
  return health.then(h=>{const s=(h as {sending?:unknown}|null)?.sending;return typeof s==="boolean"?s:null},()=>null);
}

function Safety(){
  const [sending,setSending]=useState<boolean|null>(null);
  useEffect(()=>{healthSending(api("/health")).then(setSending)},[]);
  return <SafetyBoundaries sending={sending}/>;
}

export default function Settings(){
  const r=useRouter();
  // Members (#128) see their own sections only; the cards about how this
  // server is set up are for its admins, and agent tokens follow
  // USER_AGENT_TOKENS.
  const [session]=useState(()=>token());
  const me=useMe(),admin=me?.admin===true;
  return <Shell>
    <Header eyebrow="Workspace" title="Settings" description="JobPilot Core is configured through local environment variables."/>
    <div className="grid gap-5 md:grid-cols-2">
      {admin&&<GenerationMode/>}
      {admin&&<Safety/>}
      {memberDraftsText(me)&&<section className="card"><h2 className="font-semibold">Drafts</h2><p className="muted mt-2">{memberDraftsText(me)}</p></section>}
      <QuietReminders/>
      <GoogleLink/>
      {me&&<Tokens policy={me.agent_tokens}/>}
      <Invites admin={me&&me.admin}/>
      <YourData me={me} session={session}/>
      <section className="card md:col-span-2"><h2 className="font-semibold">Session</h2><p className="muted mt-2 mb-4">Signing out removes the local access token from this browser.</p><button className="btn-secondary" onClick={()=>{localStorage.removeItem('jobpilot_token');r.push('/login')}}>Sign out</button></section>
    </div>
  </Shell>;
}
