"use client";
import Link from "next/link";
import {useEffect,useState} from "react";
import {ErrorMessage} from "@/components/UI";
import {api,apiAs} from "@/lib/api";
import type {Timeline as Events,TimelineEvent} from "@/lib/types";

const actors={"":"",user:"You",agent:"An assistant",sender:"JobPilot's sender",jobpilot:"JobPilot",external:"Imported"};
// What an event proves, where that is not simply that it was done here.
const proof={recorded:"",reported:"Reported",attempted:"Attempt",accepted:"Accepted by the form",unconfirmed:"Not confirmed",failed:"Not sent"};
const tone:Record<string,string>={accepted:"bg-emerald-50 text-emerald-800",unconfirmed:"bg-amber-100 text-amber-900",failed:"bg-red-50 text-red-800"};
const when=(at:string)=>at.length===10?at:new Date(at).toLocaleString();

function Event({event}:{event:TimelineEvent}){
  const by=[actors[event.actor],event.occurred_at&&when(event.occurred_at),event.actor==="external"&&`recorded ${when(event.recorded_at)}`].filter(Boolean);
  return <li className={`break-words border-l-2 pl-3 text-sm ${event.certainty==="unconfirmed"?"border-amber-500":"border-black/10"}`}>
    <p className="font-medium">{event.summary}{proof[event.certainty]&&<span className={`ml-2 inline-block rounded-lg px-2 py-0.5 text-xs font-semibold ${tone[event.certainty]||"bg-black/5 text-ink/70"}`}>{proof[event.certainty]}</span>}</p>
    <p className="muted text-xs">{by.join(" · ")}</p>
    {event.detail&&<p className="mt-1">{event.detail}</p>}
    {event.correction_id&&<p className="muted mt-1 text-xs">Proposal {event.correction_id.slice(0,8)}</p>}
    {event.cv&&<p className="mt-1"><Link className="underline" href={`/cv?open=${encodeURIComponent(event.cv.document_id)}`}>CV{event.cv.fingerprint&&` version ${event.cv.fingerprint.slice(0,8)}`}</Link></p>}
    {event.evidence_kind&&<p className="muted mt-1">Evidence: {event.evidence_kind.replaceAll("_"," ")}. The imported record holds the rest.</p>}
  </li>;
}

// What was read, and of which application, or application and session.
type Shown={id:string;events?:Events;error?:string};
const address=(applicationId:string)=>`/applications/${applicationId}/timeline?limit=50`;
// follow shows an answer when it comes, until the page moves on.
function follow(asked:Promise<Events>,id:string,show:(shown:Shown)=>void){
  let live=true;
  asked.then(events=>{
    if(!Array.isArray(events?.events)||!events.events.every(x=>x&&typeof x.summary==="string"))throw new Error("The timeline could not be read.");
    if(live)show({id,events});
  })
    .catch(e=>{if(live)show({id,error:(e as Error).message})});
  return()=>{live=false};
}

type Of={applicationId:string;version:string};

// What happened to an application, read again when the version of it that is shown changes.
// A page that keeps the session it was opened with names it, and gets nothing of another one.
export function Timeline({session,...of}:Of&{session?:string|null}){
  return session===undefined?<OwnTimeline {...of}/>:<SessionTimeline {...of} session={session}/>;
}

function OwnTimeline({applicationId,version}:Of){
  const [shown,setShown]=useState<Shown>({id:""});
  useEffect(()=>follow(api<Events>(address(applicationId)),applicationId,setShown),[applicationId,version]);
  return <Shown of={applicationId} shown={shown}/>;
}

function SessionTimeline({applicationId,version,session}:Of&{session:string|null}){
  const [shown,setShown]=useState<Shown>({id:""}),id=JSON.stringify([applicationId,session]);
  useEffect(()=>follow(apiAs<Events>(session,address(applicationId)),id,setShown),[applicationId,version,session,id]);
  return <Shown of={id} shown={shown}/>;
}

function Shown({of,shown}:{of:string;shown:Shown}){
  const {events,error}=shown.id===of?shown:{events:undefined,error:undefined};
  const undated=events?.events.filter(x=>!x.occurred_at)??[],dated=events?.events.filter(x=>x.occurred_at)??[];
  return <section className="mb-5 space-y-3 rounded-xl border border-black/10 p-4" aria-label="Timeline">
    <h2 className="font-semibold">Timeline</h2>
    {error?<ErrorMessage message={error}/>:!events?<p className="muted text-sm">Loading…</p>:<>
      {events.total>events.events.length&&<p className="muted text-xs">The newest {events.events.length} of {events.total} events.</p>}
      {dated.length>0&&<ol className="space-y-3">{dated.map(x=><Event key={x.id} event={x}/>)}</ol>}
      {undated.length>0&&<><h3 className="text-sm font-semibold">Date not known</h3><ul className="space-y-3">{undated.map(x=><Event key={x.id} event={x}/>)}</ul></>}
      {!events.events.length&&<p className="muted text-sm">Nothing is recorded yet.</p>}
    </>}
  </section>;
}
