"use client";
import Link from "next/link";
import {useEffect,useState} from "react";
import {availability,closedName} from "@/components/Availability";
import {ExternalHistory} from "@/components/ExternalHistory";
import {ListFilter} from "@/components/ListFilter";
import {Shell} from "@/components/Shell";
import {Empty,ErrorMessage,Header} from "@/components/UI";
import {api} from "@/lib/api";
import {Application} from "@/lib/types";

const colors:Record<string,string>={draft:"bg-slate-100 text-slate-700",ready:"bg-blue-50 text-blue-700",applied:"bg-violet-50 text-violet-700",interview:"bg-amber-50 text-amber-700",rejected:"bg-red-50 text-red-700",offer:"bg-emerald-50 text-emerald-700",withdrawn:"bg-slate-100 text-slate-500"};

export default function Applications(){
  // null until the list was read: an empty one means there are none.
  const [items,setItems]=useState<Application[]|null>(null);
  const [error,setError]=useState("");
  const [q,setQ]=useState("");
  const [status,setStatus]=useState("");
  const [followed,setFollowed]=useState(false);
  useEffect(()=>{
    const asked=new URLSearchParams(window.location.search);
    setQ(asked.get("q")??"");const wanted=asked.get("status")??"";setStatus(Object.keys(colors).includes(wanted)?wanted:"");setFollowed(true);
    api<Application[]>("/applications").then(setItems).catch(e=>setError(e.message));
  },[]);
  // The address says what is shown, for a reload, a bookmark and the way back.
  useEffect(()=>{
    if(!followed)return;
    const now=new URLSearchParams();
    if(q.trim())now.set("q",q.trim());
    if(status)now.set("status",status);
    const query=now.toString();
    window.history.replaceState(null,"",`${window.location.pathname}${query&&`?${query}`}`);
  },[followed,q,status]);
  const listed=(items??[]).filter(x=>(!status||x.status===status)&&`${x.job?.title??""} ${x.job?.company??""}`.toLowerCase().includes(q.trim().toLowerCase()));
  const counts=[{value:"",label:"all",count:items?.length??0},...Object.keys(colors).map(value=>({value,label:value,count:(items??[]).filter(x=>x.status===value).length})).filter(x=>x.count>0||x.value===status)];
  return <Shell>
    <Header eyebrow="Pipeline" title="Applications" description="A durable history from first draft through offer—or a clean no."/>
    <ErrorMessage message={error}/>
    {!items?!error&&<div className="card">Loading applications…</div>
      :!items.length?<Empty title="No applications yet" body="Open an accepted job match and create an application record." action={<Link href="/matches" className="btn">Review matches</Link>}/>
      :<>
        <ListFilter q={q} status={status} counts={counts} onQ={setQ} onStatus={setStatus}/>
        {!listed.length&&<p className="card muted">No application matches. <button type="button" className="font-semibold text-moss underline" onClick={()=>{setQ("");setStatus("")}}>Show all</button></p>}
        <div className="space-y-3">{listed.map(x=><Link href={`/applications/${x.id}`} className="card flex items-center justify-between gap-4 !p-4 hover:border-moss/30" key={x.id}>
          <div>
            <h2 className="font-semibold">{x.job?.title||"Application"}{x.job?.closed_at&&<span className="ml-2 rounded-full bg-slate-100 px-2 py-1 align-middle text-[10px] font-bold text-slate-600" title={x.job.closed_reason}>{closedName(x.job).toUpperCase()}</span>}</h2>
            <p className="muted">{x.job?.company} · updated {new Date(x.updated_at).toLocaleDateString()}{x.job&&availability(x.job)&&` · ${availability(x.job)}`}</p>
          </div>
          <span className={`shrink-0 rounded-full px-3 py-1 text-xs font-bold uppercase ${colors[x.status]}`}>{x.status}</span>
        </Link>)}</div>
      </>}
    <ExternalHistory/>
  </Shell>;
}
