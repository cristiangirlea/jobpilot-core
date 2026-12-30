"use client";

import Link from "next/link";
import {useEffect,useState} from "react";
import {api,apiAs,token} from "@/lib/api";
import {AnswerEntry,backupDraftLabel,CVDocument,HistoryCV,OutboxAnswer,OutboxCorrection,OutboxEntry} from "@/lib/types";
import {AnswerActions,AnswerForm} from "@/components/AnswerForm";
import {ApplicationHistory} from "@/components/ApplicationHistory";
import {AvailabilityNote} from "@/components/Availability";
import {JobPosting} from "@/components/JobPosting";
import {ListFilter} from "@/components/ListFilter";
import {MemberDraftsNote} from "@/components/MemberDrafts";
import {OutboxCorrections} from "@/components/OutboxCorrections";
import {Shell} from "@/components/Shell";
import {Timeline} from "@/components/Timeline";
import {NextStep,Part,Section,SectionTabs} from "@/components/Workspace";
import {useMe} from "@/components/useMe";
import {isDone,useReview} from "@/components/useReview";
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

// Each is counted by itself: an approved application is not a sent one.
const statusLabel:Record<string,string>={needs_review:"Needs you",ready:"Ready to approve",approved:"Approved, not sent",sending:"Being sent",sent:"Sent",failed:"Back with you",cancelled:"Removed"};

const entryOf=(session:string|null,id:string)=>apiAs<OutboxEntry>(session,`/outbox/${encodeURIComponent(id)}`);
const sections:Section[]=["job","cv","letter","questions","activity"];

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
  const [session]=useState(token());
  // The application the notice calls approved, if it does.
  const [about,setAbout]=useState("");
  // Raised when something about the application itself was recorded or refused: it is then read again.
  const [recorded,setRecorded]=useState(0);
  // The entries refused decisions were about that could not be read again: no decision is offered on them.
  const [outdated,setOutdated]=useState<OutboxEntry[]>([]);
  const [section,setSection]=useState<Section>("job");
  const [q,setQ]=useState("");
  const [status,setStatus]=useState("");
  // Whether the address was followed: from then on it says what is shown.
  const [followed,setFollowed]=useState(false);
  // The one opened by its address though the list does not hold it.
  const [apart,setApart]=useState("");
  // The application the last action was about: the user may be reading another when it ends.
  const [acted,setActed]=useState({id:"",name:""});
  // The one the browser's Back leads to, while it is read by itself. What the user opens meanwhile stays.
  const [going,setGoing]=useState("");
  // The open one as it was last read by itself, which may be on its way before the list says so.
  const [seen,setSeen]=useState<OutboxEntry|null>(null);
  const pick=(entry:OutboxEntry|null)=>{setGoing("");setOpen(entry)};
  const say=(text:string,id="")=>{setNotice(text);setAbout(id)};
  // Whatever an action did or was refused for, the one shown is then read as it is now.
  const end=()=>{setBusy(false);setRecorded(n=>n+1)};
  const begin=(entry:OutboxEntry)=>{setBusy(true);setError("");setNotice("");setActed({id:entry.id,name:entry.job?`${entry.job.title}, ${entry.job.company}`:"Another application"})};
  const call=<T,>(path:string,options?:RequestInit)=>apiAs<T>(session,path,options);
  // The application as it is now, unless another one was opened meanwhile.
  const show=(now:OutboxEntry)=>setOpen(shown=>shown?.id===now.id?now:shown);
  const reread=(id:string)=>entryOf(session,id);
  // One that cannot be read again is not left open to approve.
  const refresh=(id:string)=>reread(id).then(show).catch(()=>setOpen(shown=>shown?.id===id?null:shown));

  // null when the list could not be read.
  const load=async()=>{try{const list=await call<OutboxEntry[]>("/outbox");setItems(list);setLoaded(true);return list}catch(e){setError((e as Error).message);return null}};
  // What the address asks for, and the application it names. A status there is none of narrows nothing.
  const follow=()=>{
    const asked=new URLSearchParams(window.location.search),wanted=asked.get("status")??"";
    setQ(asked.get("q")??"");setStatus(Object.keys(statusLabel).includes(wanted)?wanted:"");
    setSection(sections.find(x=>x===asked.get("section"))??"job");
    return asked.get("application");
  };
  useEffect(()=>{
    let live=true;
    const id=follow();
    apiAs<OutboxEntry[]>(session,"/outbox").then(async list=>{
      setItems(list);setLoaded(true);
      if(!live)return;
      try{
        const listed=list.find(x=>x.id===id),wanted=id&&(listed??await entryOf(session,id));
        if(live&&id&&!listed)setApart(id);
        // The user may have opened another one meanwhile.
        if(live&&wanted)setOpen(shown=>shown??wanted);
      }catch(e){if(live)setError(`The application in this link could not be opened: ${(e as Error).message}`)}
      if(live)setFollowed(true);
      // Unread, the address stays for a reload.
    }).catch(e=>setError((e as Error).message));
    api<{sending?:boolean}>("/health").then(h=>setSending(!!h.sending)).catch(()=>{});
    return()=>{live=false};
  },[session]);
  const shownId=open?.id;
  useEffect(()=>{
    if(!followed||going)return;
    const now=new URLSearchParams();
    if(q.trim())now.set("q",q.trim());
    if(status)now.set("status",status);
    if(shownId){now.set("application",shownId);now.set("section",section)}
    const query=now.toString(),to=`${window.location.pathname}${query&&`?${query}`}`;
    // Opening one is a step the browser's Back undoes.
    if(shownId&&new URLSearchParams(window.location.search).get("application")!==shownId)window.history.pushState(null,"",to);
    else window.history.replaceState(null,"",to);
  },[followed,going,q,status,shownId,section]);
  useEffect(()=>{
    const back=()=>{
      const id=follow(),listed=items.find(x=>x.id===id);
      if(id&&!listed)return setGoing(id);
      setGoing("");setOpen(listed??null);
    };
    window.addEventListener("popstate",back);
    return()=>window.removeEventListener("popstate",back);
  },[items]);
  useEffect(()=>{
    if(!going)return;
    let live=true;
    entryOf(session,going).then(now=>{if(live){setApart(going);setOpen(now);setGoing("")}})
      .catch(e=>{if(live){setOpen(null);setError((e as Error).message);setGoing("")}});
    return()=>{live=false};
  },[going,session]);

  // While one is moving the list is read again, only as long as the page is seen
  // and no other tab has signed in as someone else.
  const inFlight=items.some(item=>moving(item.status,sending))||(!!open&&moving(open.status,sending));
  const ahead=open&&seen?.id===open.id&&moving(seen.status,sending)?open.id:"";
  // The list ends at the newest 200: one opened by its address may be older, and is read by itself.
  const older=open?.id===apart&&!items.some(item=>item.id===apart)?apart:"";
  useEffect(()=>{
    if(!inFlight&&!ahead||busy)return;
    let live=true,asking=false,timer:ReturnType<typeof setTimeout>|undefined;
    const wait=()=>{clearTimeout(timer);if(!document.hidden)timer=setTimeout(look,refreshEvery)};
    const look=async()=>{
      if(asking||token()!==session)return;
      clearTimeout(timer);asking=true;
      const [list,one]=await Promise.all([api<OutboxEntry[]>("/outbox").catch(()=>null),older?entryOf(session,older).catch(()=>null):null]);
      asking=false;
      // An action started meanwhile knows better, and reads the list itself.
      if(!live||token()!==session)return;
      if(!list)return wait();
      // One still in review keeps what the user is reading: approving it names that
      // version. One that was moving and left the list can no longer be followed.
      setOpen(shown=>shown&&(moving(shown.status,sending)||shown.id===ahead)?list.find(item=>item.id===shown.id)??(shown.id===older?one??shown:null):shown);
      // The new list starts the next wait.
      setItems(list);
      // One followed only by its own reading is asked for again where that failed.
      if(!ahead||ahead!==older||one||list.some(item=>item.id===ahead))setSeen(null);
    };
    const seen=()=>{if(document.hidden)clearTimeout(timer);else look()};
    wait();
    document.addEventListener("visibilitychange",seen);
    return()=>{live=false;clearTimeout(timer);document.removeEventListener("visibilitychange",seen)};
  },[items,inFlight,ahead,busy,sending,session,older]);

  const act=async(entry:OutboxEntry,action:"approve"|"cancel")=>{
    begin(entry);
    try{
      const updated=await call<OutboxEntry>(`/outbox/${entry.id}/${action}`,{method:"POST",body:JSON.stringify(action==="approve"?{version:entry.version}:{})});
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
      if((e as {code?:string}).code==="outbox_changed"){await refresh(entry.id);await load()}
    }finally{end()}
  };

  // Approving a CV clears its blocker on every application carrying it, so the
  // entry is only read back, not prepared again.
  const approveCV=async(entry:OutboxEntry)=>{
    if(!entry.cv_document_id)return;
    begin(entry);
    try{
      await call(`/cv/${entry.cv_document_id}/approve`,{method:"POST",body:JSON.stringify({approved:true})});
      say("CV approved. Applications carrying it no longer wait on it.");
      show(await reread(entry.id));await load();
    }catch(e){setError((e as Error).message)}finally{end()}
  };

  // earlier is the application whose CV is used again; the server checks it is the file sent then.
  const chooseCV=async(entry:OutboxEntry,id:string,earlier?:string)=>{
    begin(entry);
    try{
      const updated=await call<OutboxEntry>(`/outbox/${entry.id}/cv`,{method:"POST",body:JSON.stringify({cv_document_id:id,version:entry.version,...(earlier?{earlier_application:earlier}:{})})});
      show(updated);await load();
      say("CV chosen. This application keeps it until you choose another.");
    }catch(e){
      setError((e as Error).message);
      if((e as {code?:string}).code==="outbox_changed"){await refresh(entry.id);await load()}
    }finally{end()}
  };

  const decide=async(entry:OutboxEntry,correction:OutboxCorrection,accept:boolean)=>{
    begin(entry);
    try{
      const updated=await call<OutboxEntry>(`/outbox/${entry.id}/corrections/${correction.id}/${accept?"accept":"decline"}`,{method:"POST",body:JSON.stringify({version:entry.version})});
      show(updated);await load();
      say(accept?`The application now carries that wording.${entry.status==="approved"?" It needs approving again.":""}`
        :correction.status==="accepted"?"Prepare this application again to replace that wording.":"Declined. The application stays as it was.");
    }catch(e){
      setError((e as Error).message);
      // Decided or replaced elsewhere, it is no longer the one to decide about.
      const read=await reread(entry.id).catch(()=>null);
      const now=(await load())?.find(item=>item.id===entry.id)??read??entry;
      if(now===entry)setOutdated(list=>[...list,entry]);
      setItems(list=>list.map(item=>item.id===entry.id?now:item));
      show(now);
    }finally{end()}
  };

  // The three ways to resolve a question. Each says what went wrong, or "", so
  // the form keeps what was typed and says so beside it.
  const propose=async(entry:OutboxEntry,answer:OutboxAnswer,text:string,basis:string)=>{
    begin(entry);
    const waiting=entry.corrections?.find(x=>x.status==="pending"&&x.target==="answer"&&x.field===answer.field);
    try{
      const updated=await call<OutboxEntry>(`/outbox/${entry.id}/corrections`,{method:"POST",body:JSON.stringify({version:entry.version,field:answer.field,answer:text,basis,...(waiting?{replaces:waiting.id}:{})})});
      show(updated);await load();
      say("Proposed. The application carries it once you choose Use this wording.");
      return "";
    }catch(e){
      await load();
      return (e as Error).message;
    }finally{end()}
  };
  // Stored for this job only, where it can replace no answer another job uses.
  const saveAnswer=async(entry:OutboxEntry,answer:OutboxAnswer,text:string)=>{
    begin(entry);
    try{return await call<AnswerEntry>("/answers",{method:"POST",body:JSON.stringify({question_text:answer.label,answer:text,approved:false,scope:"job",job_id:entry.job_id})})}
    catch(e){return (e as Error).message}finally{end()}
  };
  // Both name the stored answer as it was read, never its wording: other words stored since are refused, not approved or lost.
  const approveAnswer=async(entry:OutboxEntry,id:string,asOf:string)=>{
    begin(entry);
    try{await call(`/answers/${id}`,{method:"PATCH",body:JSON.stringify({approved:true,updated_at:asOf})});return ""}
    catch(e){return (e as Error).message}finally{end()}
  };
  const approveDraft=async(entry:OutboxEntry,answer:OutboxAnswer,asOf:string)=>{
    begin(entry);
    try{
      await call(`/answers/${answer.entry_id}`,{method:"PATCH",body:JSON.stringify({approved:true,updated_at:asOf,outbox:{id:entry.id,version:entry.version,field:answer.field}})});
      return "";
    }catch(e){
      if((e as {code?:string}).code!=="outbox_changed")return (e as Error).message;
      await load();
      // Its question may be gone, so this is said for the page.
      setError((e as Error).message);
      return "";
    }finally{end()}
  };
  const prepare=async(entry:OutboxEntry)=>{
    begin(entry);
    try{
      const updated=await call<OutboxEntry>(`/jobs/${entry.job_id}/compose`,{method:"POST",body:"{}"});
      // The answer does not carry the job.
      show({...updated,job:updated.job??entry.job});
      const now=(await load())?.find(item=>item.id===updated.id);
      if(now)show(now);
      say("Prepared again. Read it through before you approve it.");
      return "";
    }catch(e){
      await load();
      return (e as Error).message;
    }finally{end()}
  };

  // A handed-back application was not sent: the user applies on the
  // employer's form and records it here.
  const appliedByHand=async(entry:OutboxEntry)=>{
    if(!entry.application_id)return;
    begin(entry);
    try{
      await call(`/applications/${entry.application_id}`,{method:"PATCH",body:JSON.stringify({status:"applied"})});
      say("Recorded as applied.");
    }catch(e){setError((e as Error).message)}finally{end()}
  };

  const waiting=items.filter(item=>item.status==="needs_review").length;
  const listed=items.filter(item=>(!status||item.status===status)&&`${item.job?.title??""} ${item.job?.company??""}`.toLowerCase().includes(q.trim().toLowerCase()));
  const counts=[{value:"",label:"All",count:items.length},...Object.entries(statusLabel).map(([value,label])=>({value,label,count:items.filter(item=>item.status===value).length})).filter(x=>x.count>0||x.value===status)];
  const me=useMe();
  // It is over once that application moves on or can no longer be followed.
  const spoken=about?items.find(item=>item.id===about)??(open?.id===about?open:null):null;
  const told=about&&spoken?.status!=="approved"?"":notice;
  // What came of an action on another application than the one open names it.
  const named=(text:string)=>text&&acted.id&&open&&open.id!==acted.id?`${acted.name}: ${text}`:text;
  const back=(id:string)=>{pick(null);setTimeout(()=>document.getElementById(`entry-${id}`)?.focus())};

  return <Shell>
    <Header eyebrow="Applications" title="Outbox"
      description="Every application is composed in full and held here. You see exactly what an employer would receive before anything is released."/>
    <ErrorMessage message={named(error)}/><Notice message={named(told)}/><MemberDraftsNote me={me}/>

    {items.length===0&&!loaded
      ? !error&&<div className="card">Loading applications…</div>
      : items.length===0
      ? <Empty title="Nothing queued" body="Open a matched job and choose Prepare application. The CV, cover letter and every form answer are assembled here for you to review."
          action={<Link className="btn-primary" href="/matches">Go to matches</Link>}/>
      : <>
        {waiting>0&&<p className="muted mb-4 text-sm">{waiting} of {items.length} {waiting===1?"application needs":"applications need"} something from you before it can be approved.</p>}
        <div className="grid gap-4 lg:grid-cols-[360px_1fr]">
          {/* On a phone an open application takes the place of the list. */}
          <div className={`space-y-2 ${open?"hidden lg:block":""}`}>
            <ListFilter q={q} status={status} counts={counts} onQ={setQ} onStatus={setStatus}/>
            {!listed.length&&<p className="card muted">No application matches. <button type="button" className="font-semibold text-moss underline" onClick={()=>{setQ("");setStatus("")}}>Show all</button></p>}
            {listed.map(item=>
              <button key={item.id} id={`entry-${item.id}`} aria-current={open?.id===item.id||undefined} onClick={()=>pick(item)}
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
                  {item.blockers.length>0&&` · ${item.blockers.length} to fix`}{item.job?.closed_at&&" · posting closed"}</p>
              </button>)}
          </div>
          {open&&<Detail key={open.id} section={section} onSection={setSection} onBack={()=>back(open.id)} onRead={setSeen} session={session} unverified={me?!!me.verification_required&&!me.email_verified:me} onPropose={propose} onSave={saveAnswer} onApproveAnswer={approveAnswer} onApproveDraft={approveDraft} onPrepare={prepare} entry={open} busy={busy} recorded={recorded} sending={!!sending} onAct={act} onApproveCV={approveCV} onChooseCV={chooseCV} onApplied={appliedByHand} onDecide={outdated.includes(open)?undefined:decide}/>}
        </div>
      </>}
  </Shell>;
}

// The heading of what was opened takes the keyboard there.
const focus=(heading:HTMLElement|null)=>heading?.focus();
const wantsAnswer=(answer:OutboxAnswer)=>answer.needs_review||!answer.answer;
// A form can name another question the same way later: what was typed belongs to the one that was asked.
const asked=(answer:OutboxAnswer)=>JSON.stringify([answer.field,answer.label,answer.type,answer.options??[]]);

function Detail({section,onSection,onBack,onRead,session,unverified,onPropose,onSave,onApproveAnswer,onApproveDraft,onPrepare,entry:listed,busy,recorded,sending,onAct,onApproveCV,onChooseCV,onApplied,onDecide}:{entry:OutboxEntry;busy:boolean;recorded:number;sending:boolean;
  section:Section;onSection:(section:Section)=>void;onBack:()=>void;onRead:(entry:OutboxEntry)=>void;
  onPropose:(entry:OutboxEntry,answer:OutboxAnswer,text:string,basis:string)=>Promise<string>;onSave:(entry:OutboxEntry,answer:OutboxAnswer,text:string)=>ReturnType<AnswerActions["onSave"]>;
  onApproveAnswer:(entry:OutboxEntry,id:string,asOf:string)=>Promise<string>;onApproveDraft:(entry:OutboxEntry,answer:OutboxAnswer,asOf:string)=>Promise<string>;
  onPrepare:(entry:OutboxEntry)=>Promise<string>;session:string|null;
  // Whether the address waits for its confirmation: undefined while the account is read, null when it could not be.
  unverified?:boolean|null;
  onAct:(entry:OutboxEntry,action:"approve"|"cancel")=>void;onApproveCV:(entry:OutboxEntry)=>void;onChooseCV:(entry:OutboxEntry,id:string,earlier?:string)=>void;onApplied:(entry:OutboxEntry)=>void;
  onDecide?:(entry:OutboxEntry,correction:OutboxCorrection,accept:boolean)=>void}){
  const {entry,review,current,known,error,retry}=useReview(listed,session,recorded,onRead);
  const closed=!!entry.job?.closed_at;
  const [failed,setFailed]=useState("");
  // The questions with an open form, which stays whatever becomes of them: it holds what was typed.
  const [held,setHeld]=useState<OutboxAnswer[]>([]);
  const done=isDone(entry);
  const drafts=current?review?.drafts??{}:{};
  const refusals=current?review?.refusals??[]:[],left=entry.blockers.length+refusals.length;
  // What the user recorded about the application itself: one applied to by hand is over.
  const applied=review&&["applied","interview","offer","rejected"].includes(review.application_status)?review.application_status:undefined;
  const rejected=!!review?.rejected;
  // The posting was applied to already, here or as another listing of it.
  const earlier=done||entry.status==="failed"||applied?undefined:entry.earlier_application;
  const over=closed||!!applied||rejected||!!earlier;
  const unsure=!done&&!known,unasked=unverified!==false;
  const blocked=left>0||over||unasked||unsure;
  // Until it was read, it can only be removed: what the server may refuse is not offered.
  const waits=busy||unsure;
  const editable=!done&&entry.status!=="failed"&&!over;
  const corrections=(of:string,field?:string)=>{
    const own=(entry.corrections??[]).filter(x=>field===undefined?x.target==="cover_letter":x.target==="answer"&&x.field===field);
    return own.length>0&&<OutboxCorrections corrections={own} of={of} busy={waits} approved={entry.status==="approved"}
      onDecide={!onDecide||!editable?undefined:(x,accept)=>onDecide(entry,x,accept)}/>;
  };
  // Feed links are not trusted: only a web page becomes a link.
  const link=entry.job?.employer_url||entry.job?.apply_url||"";
  const form=/^https?:\/\//i.test(link)?link:"";
  const skipped=Array.isArray(entry.form?.skipped)?entry.form.skipped.map(String):[];
  const cv=entry.sent_cv?(entry.sent_cv.document_id?`${entry.sent_cv.filename}${version(entry.sent_cv.fingerprint)}, as sent`:"sent without one")
    :entry.cv?`${entry.cv.filename}${version(entry.cv.fingerprint)}, ${entry.cv.approved?"approved":"not approved"}`:"none attached";
  // A draft approved with the words carried is settled, though the entry still marks it.
  const unanswered=entry.answers.filter(a=>a.needs_review&&drafts[a.field]?.state!=="approved").length;
  const questions=[...entry.answers,...held.filter(x=>!entry.answers.some(a=>asked(a)===asked(x)))];
  const hold=(answer:OutboxAnswer,on:boolean)=>setHeld(list=>[...list.filter(x=>asked(x)!==asked(answer)),...(on?[answer]:[])]);
  return <div className="card space-y-5">
    <div className="space-y-3 lg:sticky lg:top-0 lg:z-10 lg:-mx-5 lg:-mt-5 lg:rounded-t-2xl lg:border-b lg:border-black/5 lg:bg-white lg:px-5 lg:pb-3 lg:pt-5">
    <button type="button" className="text-sm font-semibold text-moss underline lg:hidden" onClick={onBack}>Back to the list</button>
    <div className="flex flex-wrap items-start justify-between gap-3 lg:!mt-0">
      <div className="min-w-0">
        <h2 ref={focus} tabIndex={-1} className="text-lg font-semibold outline-none">{entry.job?.title}</h2>
        <p className="muted text-sm">{entry.job?.company}{entry.job?.location?` · ${entry.job.location}`:""}</p>
      </div>
      <div className="flex gap-2">
        {!done&&<button className="btn-secondary !py-2" disabled={busy} onClick={()=>onAct(entry,"cancel")}>Remove</button>}
        {!done&&entry.status!=="failed"&&<button className="btn-primary !py-2" disabled={busy||blocked} title={closed?"The posting has closed":applied?"You recorded this application as done":rejected?"This job is rejected now":earlier?"This posting is not to be applied to again":left>0?"Clear the items below first":unverified?"Confirm your email address first":unasked?"Your account could not be told yet":unsure?"What is left could not be told yet":""}
          onClick={()=>onAct(entry,"approve")}>{entry.status==="approved"?"Approved":"Approve"}</button>}
      </div>
    </div>
    <p className="text-sm [overflow-wrap:anywhere]"><b>{entry.status==="failed"&&entry.earlier_application?"Not applying again":statusLabel[entry.status]??entry.status}</b> · CV: {cv}{!done&&entry.status!=="failed"&&` · ${left?`${left} to fix`:known?"nothing to fix":error?"what is left is not known":"checking what is left…"}`}</p>
    <NextStep entry={entry} refusals={refusals.length} known={done||known&&!(unasked&&!unverified)} applied={applied} rejected={rejected} earlier={!!earlier||entry.status==="failed"&&!!entry.earlier_application} unverified={!!unverified} arrived={known?!!review?.may_have_arrived:undefined} sending={sending} onSection={onSection}/>
    {!done&&error&&<p role="alert" className="rounded-xl bg-red-50 px-4 py-3 text-sm text-red-700">What is left to do could not be read, so nothing can be approved: {error} <button type="button" className="font-semibold underline" onClick={retry}>Try again</button></p>}
    <SectionTabs section={section} onSection={onSection} open={{cv:!done&&entry.cv&&!entry.cv.approved?1:0,questions:done?0:unanswered}}/>
    </div>

    {!onDecide&&<p className="rounded-xl bg-amber-50 px-4 py-3 text-sm text-amber-900">This application could not be read again, so what you see may be out of date and its proposed wording cannot be decided here. Reload the page.</p>}

    {closed&&!done&&<p className="rounded-xl bg-black/[0.03] px-4 py-3 text-sm">This posting has closed{entry.job?.closed_reason&&`: ${entry.job.closed_reason}`}. It can no longer be applied to.</p>}

    {rejected&&!done&&<p className="rounded-xl bg-amber-50 px-4 py-3 text-sm text-amber-900">This job is rejected now by one of your rules, so this application can only be removed.</p>}
    {earlier&&!rejected&&!closed&&<p className="rounded-xl bg-amber-50 px-4 py-3 text-sm text-amber-900">Not applying again. {earlier}</p>}
    {unverified===null&&!done&&!over&&<p role="alert" className="rounded-xl bg-amber-50 px-4 py-3 text-sm text-amber-900">Your account could not be read, so nothing can be prepared or approved. Reload the page.</p>}
    {unverified&&!done&&!over&&<p className="rounded-xl bg-amber-50 px-4 py-3 text-sm text-amber-900">Confirm your email address first: until then no application can be prepared or approved.</p>}

    {left>0&&<div className="rounded-xl bg-amber-50 px-4 py-3">
      <p className="text-sm font-semibold text-amber-900">Needs you before this can be approved</p>
      <ul className="mt-1 space-y-1 text-sm text-amber-800">{[...entry.blockers,...refusals].map(b=><li key={b}>· {b}</li>)}</ul>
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
        {form&&!applied&&!rejected&&<a className={`${known&&!review?.may_have_arrived?"btn-primary":"btn-secondary"} !py-2`} href={form} target="_blank" rel="noopener noreferrer">Open the employer's form</a>}
        {entry.application_id&&!applied&&!rejected&&<button className="btn-secondary !py-2" disabled={waits} onClick={()=>onApplied(entry)}>I applied</button>}
      </div>}
    </div>}

    <Part name="job" section={section}>
    <JobPosting key={`job-${entry.id}`} job={entry.job}/>
    <ApplicationHistory history={entry.job?.application_history}
      reuse={!editable?undefined:{carried:entry.cv_document_id,chosen:entry.cv_decision==="chosen",busy:waits,onUse:(cv:HistoryCV,earlier:string)=>onChooseCV(entry,cv.document_id!,earlier)}}/>
    </Part>

    <Part name="cv" section={section}>
    <CVCard key={entry.id} entry={entry} session={session} busy={waits} fixed={!editable} over={done||over} onApprove={onApproveCV} onChoose={onChooseCV}/>
    {!editable&&!entry.cv_document_id&&!entry.sent_cv&&<p className="muted">No CV is attached.</p>}
    </Part>

    <Part name="letter" section={section}>
    <div>
      <div className="flex items-baseline justify-between">
        <h3 className="font-semibold">Cover letter</h3>
        <span className="muted text-xs">{entry.cover_letter?letterLabel[entry.cover_letter_source]||letterLabel.template:""}</span>
      </div>
      <pre className="mt-2 max-h-72 overflow-auto whitespace-pre-wrap rounded-xl bg-black/[0.03] p-4 text-sm leading-relaxed">{entry.cover_letter||"No letter was written."}</pre>
      {corrections("Cover letter")}
    </div>
    </Part>

    <Part name="questions" section={section}>
    {!entry.answers.length&&!skipped.length&&<p className="muted">{entry.form?"The form asks nothing beyond your documents.":"The employer's form could not be read, so its questions are not known here."}</p>}
    {questions.length>0&&<div>
      <div className="flex items-baseline justify-between">
        <h3 className="font-semibold">Application form</h3>
        <span className="muted text-xs">{entry.answers.length-unanswered} of {entry.answers.length} resolved</span>
      </div>
      <div className="mt-2 divide-y divide-black/5">
        {questions.map(answer=>
          <div key={asked(answer)} className="flex flex-wrap items-start gap-x-4 gap-y-1 py-2">
            <div className="min-w-0 grow basis-48">
              <p className="text-sm font-medium">{answer.label}{answer.required&&<span className="text-red-600"> *</span>}</p>
              {answer.selections?.length?<ul className="list-disc pl-5 text-sm">{answer.selections.map(option=><li key={option}>{option}</li>)}</ul>
                :<p className={`text-sm ${answer.answer?"":"italic text-amber-700"}`}>{answer.answer||"no answer yet"}</p>}
            </div>
            <span className={`shrink-0 rounded-lg px-2 py-0.5 text-[10px] font-semibold ${answer.needs_review?"bg-amber-50 text-amber-700":"bg-black/5 text-ink/50"}`}>
              {sourceLabel[answer.source]||answer.source}</span>
            {entry.answers.includes(answer)&&corrections(answer.label,answer.field)}
            {(editable&&wantsAnswer(answer)||held.some(x=>asked(x)===asked(answer)))&&<AnswerForm answer={answer} busy={busy} draft={entry.answers.includes(answer)?drafts[answer.field]?.state:undefined} known={known} own={!!review?.own_answers.includes(answer.field)}
              over={!editable||!wantsAnswer(answer)||!entry.answers.includes(answer)} unverified={unasked||unsure} onHold={on=>hold(answer,on)} onApproveDraft={()=>onApproveDraft(entry,answer,drafts[answer.field].updated_at)}
              onPropose={(text,basis)=>onPropose(entry,answer,text,basis)} onSave={text=>onSave(entry,answer,text)} onApprove={(id,asOf)=>onApproveAnswer(entry,id,asOf)} onPrepare={()=>onPrepare(entry)}/>}
          </div>)}
      </div>
      <p className="muted mt-3 text-xs">
        Answer anything marked “needs you” here, or on the <Link className="underline" href="/answers">Answers</Link> page and then prepare this application again. Approved answers are reused for similar roles.
      </p>
      {editable&&<button type="button" className="btn-secondary mt-3 !py-2" disabled={waits||unasked} title={entry.status==="approved"?"This withdraws the approval you gave":""}
        onClick={()=>onPrepare(entry).then(setFailed)}>Prepare with my approved answers</button>}
      {failed&&<p role="alert" className="mt-2 rounded-xl bg-red-50 px-4 py-3 text-sm text-red-700">{failed}</p>}
    </div>}

    {skipped.length>0&&<div>
      <h3 className="font-semibold">Left blank for you</h3>
      <p className="muted mt-1 text-xs">Voluntary questions about you. JobPilot does not answer them, and nobody can propose an answer here.</p>
      <ul className="mt-2 list-disc space-y-1 pl-5 text-sm [overflow-wrap:anywhere]">{skipped.map((label,i)=><li key={i}>{label}</li>)}</ul>
    </div>}
    </Part>

    <Part name="activity" section={section}>
    {entry.application_id?<>
      <Timeline applicationId={entry.application_id} version={`${entry.version} ${entry.status} ${recorded}`} session={session}/>
      <p className="text-sm"><Link className="font-semibold text-moss underline" href={`/applications/${entry.application_id}`}>Open the application record</Link></p>
    </>:<p className="muted">Nothing is recorded yet.</p>}
    </Part>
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
// list to choose from is fetched. fixed offers no other CV, over no approval of this one either.
function CVCard({entry,session,busy,fixed,over,onApprove,onChoose}:{entry:OutboxEntry;session:string|null;busy:boolean;fixed:boolean;over:boolean;
  onApprove:(entry:OutboxEntry)=>void;onChoose:(entry:OutboxEntry,id:string)=>void}){
  const [cvs,setCVs]=useState<CVDocument[]|null>(null);
  const [more,setMore]=useState(false);
  const [picked,setPicked]=useState(entry.cv_document_id||"");
  const [error,setError]=useState("");
  const cv=entry.cv;
  const sent=entry.sent_cv;
  const without=!!sent&&!sent.document_id;
  const missing=cv?.missing??[];
  // The list comes in hundreds, so the attached CV may not be in the first.
  const read=(have:CVDocument[])=>{setError("");apiAs<CVDocument[]>(session,`/cv${have.length?`?offset=${have.length}`:""}`)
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
        {cv&&!cv.approved&&!over&&<button className="btn-primary !py-2" disabled={busy} onClick={()=>onApprove(entry)}>Approve CV</button>}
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
