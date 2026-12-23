"use client";

import Link from "next/link";
import {useEffect,useState} from "react";
import {api} from "@/lib/api";
import {KnownNotificationKind,Notification,NotificationFeed} from "@/lib/types";
import {Shell} from "@/components/Shell";
import {Empty,ErrorMessage,Header} from "@/components/UI";

const kindLabel:Record<KnownNotificationKind,string>&Partial<Record<string,string>>={answer:"Answer",cv:"CV",outbox:"Application",handed_back:"Back with you",quiet_application:"Quiet application"};

// href comes from the API; only a path inside this app becomes a link. A
// second slash or a backslash would make it a link to another host.
const internalHref=(n:Notification)=>{const href=n.detail?.href;return typeof href==="string"&&href.startsWith("/")&&href[1]!=="/"&&href[1]!=="\\"?href:""};

// The employer's page comes from a job feed: only a web page becomes a link.
const employerPage=(n:Notification)=>{const url=n.detail?.employer_url;return n.kind==="handed_back"&&typeof url==="string"&&/^https?:\/\//i.test(url)?url:""};

export default function NotificationsPage(){
  const [feed,setFeed]=useState<NotificationFeed|null>(null);
  const [state,setState]=useState<"open"|"all">("open");
  const [error,setError]=useState("");
  const [loadingMore,setLoadingMore]=useState(false);

  // A response for a filter no longer selected is dropped, so switching fast
  // cannot leave one filter's rows under the other.
  useEffect(()=>{let current=true;setError("");setFeed(null);api<NotificationFeed>(`/notifications?state=${state}&limit=100`).then(f=>{if(current)setFeed(f)}).catch(e=>{if(current)setError((e as Error).message)});return ()=>{current=false}},[state]);
  const more=async()=>{if(!feed?.next)return;setLoadingMore(true);try{const page=await api<NotificationFeed>(`/notifications?state=${state}&limit=100&after=${encodeURIComponent(feed.next)}`);setFeed(f=>f&&{...page,items:[...f.items,...page.items]})}catch(e){setError((e as Error).message)}finally{setLoadingMore(false)}};

  return <Shell>
    <Header eyebrow="Inbox" title="Waiting for you"
      description="Every draft and application that needs your decision, in one list. An item clears itself once you approve, cancel, apply to or delete the thing it points to."/>
    <ErrorMessage message={error}/>
    <div className="mb-4 flex gap-2">
      {(["open","all"] as const).map(name=>
        <button key={name} disabled={loadingMore} className={`rounded-lg px-3 py-1.5 text-xs font-semibold ${state===name?"bg-ink text-white":"bg-black/5"}`} onClick={()=>setState(name)}>
          {name==="open"?`Open${feed?` (${feed.open})`:""}`:"History"}
        </button>)}
    </div>
    {!feed?<div className="card animate-pulse text-ink/40">Loading…</div>
      :feed.items.length===0?<Empty title={state==="open"?"Nothing waits for you":"No history yet"} body="Drafted answers, CVs and composed applications that need your decision appear here."/>
      :<div className="space-y-3">{feed.items.map(n=>{const href=internalHref(n);const form=employerPage(n);const reason=n.kind==="handed_back"&&typeof n.detail?.reason==="string"?n.detail.reason:"";const blockers=Array.isArray(n.detail?.blockers)?n.detail.blockers as string[]:[];return <div key={n.id} className={`card flex flex-wrap items-start justify-between gap-3 !p-4 ${n.resolved_at?"opacity-60":""}`}>
        <div className="min-w-0">
          <p className="text-[10px] font-bold uppercase tracking-widest text-ink/40">{kindLabel[n.kind]||n.kind}</p>
          <h2 className="font-semibold">{n.title}</h2>
          {blockers.length>0&&<ul className="mt-1 list-disc pl-5 text-sm text-amber-700">{blockers.map(b=><li key={b}>{b}</li>)}</ul>}
          {reason&&<p className="mt-1 text-sm text-red-800">{reason}</p>}
          <p className="mt-1 text-xs text-ink/50">Waiting since {new Date(n.created_at).toLocaleString()}{n.resolved_at?` · resolved ${new Date(n.resolved_at).toLocaleString()}`:""}</p>
        </div>
        {!n.resolved_at&&(href||form)&&<div className="flex flex-wrap gap-2">
          {form&&<a className="btn-primary !px-3 !py-1.5 text-xs" href={form} target="_blank" rel="noopener noreferrer">Open the employer's form</a>}
          {href&&<Link className="btn-secondary !px-3 !py-1.5 text-xs" href={href}>Open</Link>}
        </div>}
      </div>})}{feed.next&&<button className="btn-secondary w-full" disabled={loadingMore} onClick={more}>{loadingMore?"Loading…":"Show more"}</button>}</div>}
  </Shell>
}
