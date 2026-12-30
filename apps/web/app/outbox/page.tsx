"use client";

import Link from "next/link";
import {useEffect,useState} from "react";
import {api,token} from "@/lib/api";
import {backupDraftLabel,CVDocument,HistoryCV,OutboxCorrection,OutboxEntry} from "@/lib/types";
import {ApplicationHistory} from "@/components/ApplicationHistory";
import {AvailabilityNote} from "@/components/Availability";
import {JobPosting} from "@/components/JobPosting";
import {MemberDraftsNote} from "@/components/MemberDrafts";
import {OutboxCorrections} from "@/components/OutboxCorrections";
import {Shell} from "@/components/Shell";
import {Timeline} from "@/components/Timeline";
import {useMe} from "@/components/useMe";
import {ApprovalChip,Empty,ErrorMessage,Header,Notice} from "@/components/UI";

const statusTone:Record<string,string>={
  needs_review:"bg-amber-50 text-amber-700",ready:"bg-sky-50 text-sky-700",
  approved:"bg-sage text-moss",sending:"bg-sage text-moss",sent:"bg-emerald-50 text-emerald-700",
  failed:"bg-red-50 text-red-700",cancelled:"bg-black/5 text-ink/50",
};

const sourceLabel:Record<string,string>={
  profile:"from your profile",bank:"reused answer",bank_similar:"reused from a similar role",
  ai:"drafted by AI",ai_backup:backupDraftLabel,template:"deterministic template",unanswered:"needs you",
  cv:"CV attached",cover_letter:"letter attached",declaration:"you declare this",upload:"you upload this",personal:"only you choose this",
  correction:"wording you accepted",
};
const letterLabel:Record<string,string>={ai:"written by AI from your stored facts",ai_backup:backupDraftLabel,correction:"wording you accepted",template:"deterministic template"};

const refreshEvery=5000;
// Whether the sender takes, sends or hands back such an application without the
// user. A server that has not said whether it sends may do so.
const moving=(status:string,sending?:boolean)=>status==="sending"||(status==="approved"&&sending!==false);

export default function OutboxPage(){
  const [items,setItems]=useState<OutboxEntry[]>([]);
  const [open,setOpen]=useState<OutboxEntry|null>(null);
  const [error,setError]=useState("");
  const [notice,setNotice]=useState("");
  const [busy,setBusy]=useState(false);
  // Whether this server sends approved applications, as its health says; undefined until it has.
  const [sending,setSending]=useState<boolean>();
  // An empty list means nothing queued only once it was read.
  const [loaded,setLoaded]=useState(false);
  const [session]=useState(()=>token());
  // The application the notice calls approved, if it does.
  const [about,setAbout]=useState("");
  // Raised when the user records something about the application itself, which its timeline then shows.
  const [recorded,setRecorded]=useState(0);
  // The entries refused decisions were about that could not be read again: no decision is offered on them.
  const [outdated,setOutdated]=useState<OutboxEntry[]>([]);
  const say=(text:string,id="")=>{setNotice(text);setAbout(id)};

  // null when the list could not be read.
  const load=async()=>{try{const list=await api<OutboxEntry[]>("/outbox");setItems(list);setLoaded(true);return list}catch(e){setError((e as Error).message);return null}};
  useEffect(()=>{load();api<{sending?:boolean}>("/health").then(h=>setSending(!!h.sending)).catch(()=>{})},[]);

  // While one is moving the list is read again, only as long as the page is seen
  // and no other tab has signed in as someone else.
  const inFlight=items.some(item=>moving(item.status,sending))||(!!open&&moving(open.status,sending));
  useEffect(()=>{
    if(!inFlight||busy)return;
    let live=true,asking=false,timer:ReturnType<typeof setTimeout>|undefined;
    const wait=()=>{clearTimeout(timer);if(!document.hidden)timer=setTimeout(look,refreshEvery)};
    const look=async()=>{
      if(asking||token()!==session)return;
      clearTimeout(timer);asking=true;
      const list=await api<OutboxEntry[]>("/outbox").catch(()=>null);
      asking=false;
      // An action started meanwhile knows better, and reads the list itself.
      if(!live||token()!==session)return;
      if(!list)return wait();
      // One still in review keeps what the user is reading: approving it names that
      // version. One that was moving and left the list can no longer be followed.
      setOpen(shown=>shown&&moving(shown.status,sending)?list.find(item=>item.id===shown.id)??null:shown);
      // The new list starts the next wait.
      setItems(list);
    };
    const seen=()=>{if(document.hidden)clearTimeout(timer);else look()};
    wait();
    document.addEventListener("visibilitychange",seen);
    return()=>{live=false;clearTimeout(timer);document.removeEventListener("visibilitychange",seen)};
  },[items,inFlight,busy,sending,session]);

  const act=async(entry:OutboxEntry,action:"approve"|"cancel")=>{
    setBusy(true);setError("");setNotice("");
    // The user may have opened another one meanwhile.
    const show=(now:OutboxEntry)=>setOpen(shown=>shown?.id===now.id?now:shown);
    try{
      const updated=await api<OutboxEntry>(`/outbox/${entry.id}/${action}`,{method:"POST",body:JSON.stringify(action==="approve"?{version:entry.version}:{})});
      show(updated);
      // So it is followed even if the list cannot be read now.
      setItems(list=>list.map(item=>item.id===updated.id?updated:item));
      const now=(await load())?.find(item=>item.id===updated.id);
      // The sender may have been faster.
      if(now)show(now);
      if(action==="approve")say(sending?"Approved. It goes to the employer's form in a few minutes; Remove it before then to stop it.":"Approved. This server does not send applications, so nothing has been sent.",updated.id);
      else say("Removed from the queue.");
    }catch(e){
      setError((e as Error).message);
      // Prepared again since it was opened: show what an approval would cover now.
      if((e as {code?:string}).code==="outbox_changed"){
        await api<OutboxEntry>(`/outbox/${entry.id}`).then(setOpen).catch(()=>setOpen(null));await load();
      }
    }finally{setBusy(false)}
  };

  // Approving a CV clears its blocker on every application carrying it, so the
  // entry is only read back, not prepared again.
  const approveCV=async(entry:OutboxEntry)=>{
    if(!entry.cv_document_id)return;
    setBusy(true);setError("");setNotice("");
    try{
      await api(`/cv/${entry.cv_document_id}/approve`,{method:"POST",body:JSON.stringify({approved:true})});
      say("CV approved. Applications carrying it no longer wait on it.");
      setOpen(await api<OutboxEntry>(`/outbox/${entry.id}`));await load();
    }catch(e){setError((e as Error).message)}finally{setBusy(false)}
  };

  // earlier is the application whose CV is used again; the server checks it is the file sent then.
  const chooseCV=async(entry:OutboxEntry,id:string,earlier?:string)=>{
    setBusy(true);setError("");setNotice("");
    try{
      const updated=await api<OutboxEntry>(`/outbox/${entry.id}/cv`,{method:"POST",body:JSON.stringify({cv_document_id:id,version:entry.version,...(earlier?{earlier_application:earlier}:{})})});
      setOpen(updated);await load();
      say("CV chosen. This application keeps it until you choose another.");
    }catch(e){
      setError((e as Error).message);
      if((e as {code?:string}).code==="outbox_changed"){
        await api<OutboxEntry>(`/outbox/${entry.id}`).then(setOpen).catch(()=>setOpen(null));await load();
      }
    }finally{setBusy(false)}
  };

  const decide=async(entry:OutboxEntry,correction:OutboxCorrection,accept:boolean)=>{
    setBusy(true);setError("");setNotice("");
    try{
      const updated=await api<OutboxEntry>(`/outbox/${entry.id}/corrections/${correction.id}/${accept?"accept":"decline"}`,{method:"POST",body:JSON.stringify({version:entry.version})});
      setOpen(shown=>shown?.id===updated.id?updated:shown);await load();
      setRecorded(n=>n+1);
      say(accept?`The application now carries that wording.${entry.status==="approved"?" It needs approving again.":""}`
        :correction.status==="accepted"?"Prepare this application again to replace that wording.":"Declined. The application stays as it was.");
    }catch(e){
      setError((e as Error).message);
      // Decided or replaced elsewhere, it is no longer the one to decide about.
      const read=await api<OutboxEntry>(`/outbox/${entry.id}`).catch(()=>null);
      const now=(await load())?.find(item=>item.id===entry.id)??read??entry;
      if(now===entry)setOutdated(list=>[...list,entry]);
      setItems(list=>list.map(item=>item.id===entry.id?now:item));
      setOpen(shown=>shown?.id===entry.id?now:shown);
    }finally{setBusy(false)}
  };

  // A handed-back application was not sent: the user applies on the
  // employer's form and records it here.
  const appliedByHand=async(entry:OutboxEntry)=>{
    if(!entry.application_id)return;
    setBusy(true);setError("");setNotice("");
    try{
      await api(`/applications/${entry.application_id}`,{method:"PATCH",body:JSON.stringify({status:"applied"})});
      setRecorded(n=>n+1);say("Recorded as applied.");
    }catch(e){setError((e as Error).message)}finally{setBusy(false)}
  };

  const waiting=items.filter(item=>item.status==="needs_review").length;
  const me=useMe();
  // It is over once that application moves on or can no longer be followed.
  const spoken=about?items.find(item=>item.id===about)??(open?.id===about?open:null):null;
  const told=about&&spoken?.status!=="approved"?"":notice;

  return <Shell>
    <Header eyebrow="Applications" title="Outbox"
      description="Every application is composed in full and held here. You see exactly what an employer would receive before anything is released."/>
    <ErrorMessage message={error}/><Notice message={told}/><MemberDraftsNote me={me}/>

    {items.length===0&&!loaded
      ? !error&&<div className="card">Loading applications…</div>
      : items.length===0
      ? <Empty title="Nothing queued" body="Open a matched job and choose Prepare application. The CV, cover letter and every form answer are assembled here for you to review."
          action={<Link className="btn-primary" href="/matches">Go to matches</Link>}/>
      : <>
        {waiting>0&&<p className="muted mb-4 text-sm">{waiting} of {items.length} {waiting===1?"application needs":"applications need"} something from you before it can be approved.</p>}
        <div className="grid gap-4 lg:grid-cols-[360px_1fr]">
          <div className="space-y-2">
            {items.map(item=>
              <button key={item.id} onClick={()=>setOpen(item)}
                className={`card w-full text-left !py-3 ${open?.id===item.id?"ring-2 ring-moss":""}`}>
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <p className="truncate text-sm font-semibold">{item.job?.title||"Job"}</p>
                    <p className="muted truncate text-xs">{item.job?.company}</p>
                    <AvailabilityNote job={item.job}/>
                  </div>
                  <span className={`shrink-0 rounded-lg px-2 py-1 text-[10px] font-bold ${statusTone[item.status]||"bg-black/5"}`}>
                    {item.status.replace("_"," ").toUpperCase()}</span>
                </div>
                <p className="muted mt-1.5 text-xs">
                  {item.channel==="ats_form"?`${item.ats_provider} form`:item.channel==="email"?"email":"apply by hand"}
                  {item.blockers.length>0&&` · ${item.blockers.length} to fix`}</p>
              </button>)}
          </div>
          {open&&<Detail entry={open} busy={busy} recorded={recorded} sending={!!sending} onAct={act} onApproveCV={approveCV} onChooseCV={chooseCV} onApplied={appliedByHand} onDecide={outdated.includes(open)?undefined:decide}/>}
        </div>
      </>}
  </Shell>;
}

function Detail({entry,busy,recorded,sending,onAct,onApproveCV,onChooseCV,onApplied,onDecide}:{entry:OutboxEntry;busy:boolean;recorded:number;sending:boolean;
  onAct:(entry:OutboxEntry,action:"approve"|"cancel")=>void;onApproveCV:(entry:OutboxEntry)=>void;onChooseCV:(entry:OutboxEntry,id:string,earlier?:string)=>void;onApplied:(entry:OutboxEntry)=>void;
  onDecide?:(entry:OutboxEntry,correction:OutboxCorrection,accept:boolean)=>void}){
  const blocked=entry.blockers.length>0;
  // Sent, cancelled and in-flight entries take no action; a failed one is
  // prepared again from its job.
  const done=entry.status==="sent"||entry.status==="cancelled"||entry.status==="sending";
  const corrections=(of:string,field?:string)=>{
    const own=(entry.corrections??[]).filter(x=>field===undefined?x.target==="cover_letter":x.target==="answer"&&x.field===field);
    return own.length>0&&<OutboxCorrections corrections={own} of={of} busy={busy} approved={entry.status==="approved"}
      onDecide={!onDecide||done||entry.status==="failed"?undefined:(x,accept)=>onDecide(entry,x,accept)}/>;
  };
  // Feed links are not trusted: only a web page becomes a link.
  const link=entry.job?.employer_url||entry.job?.apply_url||"";
  const form=/^https?:\/\//i.test(link)?link:"";
  const skipped=Array.isArray(entry.form?.skipped)?entry.form.skipped.map(String):[];
  return <div className="card space-y-5">
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h2 className="text-lg font-semibold">{entry.job?.title}</h2>
        <p className="muted text-sm">{entry.job?.company}{entry.job?.location?` · ${entry.job.location}`:""}</p>
      </div>
      <div className="flex gap-2">
        {!done&&<button className="btn-secondary !py-2" disabled={busy} onClick={()=>onAct(entry,"cancel")}>Remove</button>}
        {!done&&entry.status!=="failed"&&<button className="btn-primary !py-2" disabled={busy||blocked} title={blocked?"Clear the items below first":""}
          onClick={()=>onAct(entry,"approve")}>{entry.status==="approved"?"Approved":"Approve"}</button>}
      </div>
    </div>

    {!onDecide&&<p className="rounded-xl bg-amber-50 px-4 py-3 text-sm text-amber-900">This application could not be read again, so what you see may be out of date and its proposed wording cannot be decided here. Reload the page.</p>}

    <JobPosting key={`job-${entry.id}`} job={entry.job}/>
    <ApplicationHistory history={entry.job?.application_history}
      reuse={done||entry.status==="failed"?undefined:{carried:entry.cv_document_id,chosen:entry.cv_decision==="chosen",busy,onUse:(cv:HistoryCV,earlier:string)=>onChooseCV(entry,cv.document_id!,earlier)}}/>

    {blocked&&<div className="rounded-xl bg-amber-50 px-4 py-3">
      <p className="text-sm font-semibold text-amber-900">Needs you before this can be approved</p>
      <ul className="mt-1 space-y-1 text-sm text-amber-800">{entry.blockers.map(b=><li key={b}>· {b}</li>)}</ul>
    </div>}

    {entry.notices.length>0&&<div className="rounded-xl bg-black/[0.03] px-4 py-3">
      <p className="text-sm font-semibold">Worth knowing</p>
      <ul className="muted mt-1 space-y-1 text-sm">{entry.notices.map(n=><li key={n}>· {n}</li>)}</ul>
    </div>}

    {entry.status==="approved"&&<div className="rounded-xl bg-sage px-4 py-3 text-sm text-moss">
      {sending
        ?"Approved. It goes to the employer's form a few minutes after approval; Remove it before then to stop it."
        :"Approved and queued. This server does not send applications, so nothing has left your machine."}
    </div>}

    {entry.status==="sending"&&<div className="rounded-xl bg-sage px-4 py-3 text-sm text-moss">
      Being sent to the employer's form now.
    </div>}

    {entry.status==="sent"&&<div className="rounded-xl bg-emerald-50 px-4 py-3 text-sm text-emerald-800">
      Sent through the employer's form{entry.sent_at&&` on ${new Date(entry.sent_at).toLocaleString()}`}. It is recorded as applied.
    </div>}

    {entry.status==="failed"&&<div className="rounded-xl bg-red-50 px-4 py-3">
      <p className="text-sm font-semibold text-red-900">{entry.earlier_application?"Not applying again: nothing is left to do here":"Back with you: JobPilot has stopped sending this one"}</p>
      {(entry.earlier_application||entry.error)&&<p className="mt-1 text-sm text-red-800">{entry.earlier_application||entry.error}</p>}
      {!entry.earlier_application&&<div className="mt-3 flex flex-wrap gap-2">
        {form&&<a className="btn-primary !py-2" href={form} target="_blank" rel="noopener noreferrer">Open the employer's form</a>}
        {entry.application_id&&<button className="btn-secondary !py-2" disabled={busy} onClick={()=>onApplied(entry)}>I applied</button>}
      </div>}
    </div>}

    {entry.application_id&&<Timeline applicationId={entry.application_id} version={`${entry.version} ${entry.status} ${recorded}`}/>}

    <CVCard key={entry.id} entry={entry} busy={busy} done={done} onApprove={onApproveCV} onChoose={onChooseCV}/>

    <div>
      <div className="flex items-baseline justify-between">
        <h3 className="font-semibold">Cover letter</h3>
        <span className="muted text-xs">{entry.cover_letter?letterLabel[entry.cover_letter_source]||letterLabel.template:""}</span>
      </div>
      <pre className="mt-2 max-h-72 overflow-auto whitespace-pre-wrap rounded-xl bg-black/[0.03] p-4 text-sm leading-relaxed">{entry.cover_letter||"No letter was written."}</pre>
      {corrections("Cover letter")}
    </div>

    {entry.answers.length>0&&<div>
      <div className="flex items-baseline justify-between">
        <h3 className="font-semibold">Application form</h3>
        <span className="muted text-xs">{entry.answers.filter(a=>!a.needs_review).length} of {entry.answers.length} resolved</span>
      </div>
      <div className="mt-2 divide-y divide-black/5">
        {entry.answers.map(answer=>
          <div key={answer.field} className="flex flex-wrap items-start gap-x-4 gap-y-1 py-2">
            <div className="min-w-0 grow basis-48">
              <p className="text-sm font-medium">{answer.label}{answer.required&&<span className="text-red-600"> *</span>}</p>
              {answer.selections?.length?<ul className="list-disc pl-5 text-sm">{answer.selections.map(option=><li key={option}>{option}</li>)}</ul>
                :<p className={`text-sm ${answer.answer?"":"italic text-amber-700"}`}>{answer.answer||"no answer yet"}</p>}
            </div>
            <span className={`shrink-0 rounded-lg px-2 py-0.5 text-[10px] font-semibold ${answer.needs_review?"bg-amber-50 text-amber-700":"bg-black/5 text-ink/50"}`}>
              {sourceLabel[answer.source]||answer.source}</span>
            {corrections(answer.label,answer.field)}
          </div>)}
      </div>
      <p className="muted mt-3 text-xs">
        Answer anything marked “needs you” on the <Link className="underline" href="/answers">Answers</Link> page, then prepare this application again. Approved answers are reused for similar roles.
      </p>
    </div>}

    {skipped.length>0&&<div>
      <h3 className="font-semibold">Left blank for you</h3>
      <p className="muted mt-1 text-xs">Voluntary questions about you. JobPilot does not answer them, and nobody can propose an answer here.</p>
      <ul className="mt-2 list-disc space-y-1 pl-5 text-sm [overflow-wrap:anywhere]">{skipped.map((label,i)=><li key={i}>{label}</li>)}</ul>
    </div>}
  </div>;
}

// Where the CV came from. Whether it is approved now is the chip's to say: an
// approval can be withdrawn after the application was prepared.
const decisionLabel:Record<string,string>={
  base:"Your uploaded CV, sent as it is",
  reused:"A tailored CV kept from before",
  generated:"Tailored for this role",
  chosen:"The CV you chose",
};

const version=(fingerprint?:string)=>fingerprint?` · version ${fingerprint.slice(0,8)}`:"";
type CVChoice=Pick<CVDocument,"id"|"label"|"filename"|"fingerprint"|"role_family"|"approved">;
const cvName=(cv:CVChoice)=>`${cv.label||cv.filename}${version(cv.fingerprint)} · ${cv.role_family&&cv.role_family!=="general"?`${cv.role_family} · `:""}${cv.approved?"approved":"not approved"}`;

// CVCard names the exact CV this application carries, or was sent with, and
// how well it covers the job, with a way to read it, approve a draft, or
// choose another. The entry carries the CV's summary as it is now, so only the
// list to choose from is fetched.
function CVCard({entry,busy,done,onApprove,onChoose}:{entry:OutboxEntry;busy:boolean;done:boolean;
  onApprove:(entry:OutboxEntry)=>void;onChoose:(entry:OutboxEntry,id:string)=>void}){
  const [cvs,setCVs]=useState<CVDocument[]|null>(null);
  const [more,setMore]=useState(false);
  const [picked,setPicked]=useState(entry.cv_document_id||"");
  const [error,setError]=useState("");
  const cv=entry.cv;
  const sent=entry.sent_cv;
  const without=!!sent&&!sent.document_id;
  const missing=cv?.missing??[];
  const fixed=done||entry.status==="failed";
  // The list comes in hundreds, so the attached CV may not be in the first.
  const read=(have:CVDocument[])=>{setError("");api<CVDocument[]>(`/cv${have.length?`?offset=${have.length}`:""}`)
    .then(next=>{setMore(next.length===100);setCVs([...have,...next.filter(item=>!have.some(known=>known.id===item.id))])}).catch(e=>setError((e as Error).message))};
  const change=()=>{setPicked(entry.cv_document_id||"");read([])};
  const choices:CVChoice[]=cvs&&cv&&!cvs.some(item=>item.id===cv.id)?[cv,...cvs]:cvs||[];
  if(fixed&&!entry.cv_document_id&&!sent)return null;
  return <div className="rounded-xl border border-black/10 px-4 py-3">
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div className="min-w-0">
        <h3 className="font-semibold">CV</h3>
        {sent
          ?<p className="muted text-sm">{!without?`Sent with ${sent.filename}${version(sent.fingerprint)}${cv?"":" · since deleted"}`:"Sent without a CV: the employer's form did not ask for one."}</p>
          :<p className="muted text-sm">{cv?`${decisionLabel[entry.cv_decision||""]||"Attached CV"} · ${cv.filename}${version(cv.fingerprint)}`:"No CV is attached."}</p>}
        {!sent&&cv?.label&&<p className="muted text-xs">{cv.label}</p>}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {cv&&!without&&<ApprovalChip approved={cv.approved}/>}
        {entry.cv_document_id&&!without&&<Link className="btn-secondary !py-2" href={`/cv?open=${entry.cv_document_id}`}>Preview</Link>}
        {cv&&!cv.approved&&!done&&<button className="btn-primary !py-2" disabled={busy} onClick={()=>onApprove(entry)}>Approve CV</button>}
        {!fixed&&!cvs&&<button className="btn-secondary !py-2" disabled={busy} onClick={change}>Choose CV</button>}
      </div>
    </div>
    <ErrorMessage message={error}/>
    {!fixed&&cvs&&<div className="mt-3 flex flex-wrap items-end gap-2">
      <label className="min-w-0 grow basis-48 text-sm">
        <span className="font-medium">CV for this application</span>
        <select className="mt-1" disabled={busy} value={picked} onChange={e=>setPicked(e.target.value)}>
          {!choices.some(item=>item.id===picked)&&<option value={picked} disabled>Choose a CV</option>}
          {choices.map(item=><option key={item.id} value={item.id}>{cvName(item)}</option>)}
        </select>
      </label>
      <button className="btn-primary !py-2" disabled={busy||!choices.some(item=>item.id===picked)} onClick={()=>{setCVs(null);onChoose(entry,picked)}}>Use this CV</button>
      {more&&<button className="btn-secondary !py-2" disabled={busy} onClick={()=>read(cvs)}>Show older CVs</button>}
      <p className="muted w-full text-xs">It stays with this application until you choose another. Replacing the CV withdraws an approval you gave.</p>
    </div>}
    {cv?.alignment!==undefined&&!without&&<p className="muted mt-2 text-xs">
      Covers {Math.round(cv.alignment*100)}% of the technologies of the job it was written for.
      {missing.length>0&&` Not on your CV, so not added: ${missing.join(", ")}.`}</p>}
  </div>;
}
