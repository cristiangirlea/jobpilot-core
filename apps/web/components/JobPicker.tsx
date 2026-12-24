"use client";

import {useEffect,useRef,useState} from "react";
import {apiPage} from "@/lib/api";
import {JobMatch} from "@/lib/types";

export type PickedJob={id:string;title:string;company:string};

const LIMIT=20;
type Found={jobs:PickedJob[];total:number;next:number};

async function jobs(search:string,offset:number){
  const query=new URLSearchParams({open:"true",state:"accepted",fields:"summary",limit:String(LIMIT)});
  if(search)query.set("q",search);
  if(offset)query.set("offset",String(offset));
  const page=await apiPage<JobMatch>(`/jobs?${query}`);
  return {jobs:page.items.map(x=>x.job),total:page.total,next:offset+LIMIT};
}

// Picks one of the user's own open jobs, found by words of the posting.
export function JobPicker({picked,onPick}:{picked:PickedJob|null;onPick:(job:PickedJob|null)=>void}){
  const [words,setWords]=useState("");
  const [found,setFound]=useState<Found|null>(null);
  // The list whose next page is on its way, so another search's is not held back.
  const [loading,setLoading]=useState<Found|null>(null);
  const [error,setError]=useState("");
  // The list on screen, for answers that arrive after it was replaced.
  const shown=useRef<Found|null>(null);
  const show=(list:Found|null)=>{shown.current=list;setFound(list);setError("")};
  const search=words.trim();
  useEffect(()=>{
    if(picked)return;
    // A slower answer to older words must not land on newer ones.
    let current=true;
    const timer=setTimeout(()=>{
      jobs(search,0).then(page=>{if(current)show(page)}).catch(e=>{if(current){show(null);setError((e as Error).message)}});
    },search?300:0);
    return ()=>{current=false;clearTimeout(timer)};
  },[search,picked]);

  const more=async(list:Found)=>{
    setLoading(list);setError("");
    try{
      const page=await jobs(search,list.next);
      if(shown.current===list)show({...page,jobs:[...list.jobs,...page.jobs.filter(job=>!list.jobs.some(x=>x.id===job.id))]});
    }catch(e){if(shown.current===list)setError((e as Error).message)}
    setLoading(now=>now===list?null:now);
  };
  const type=(value:string)=>{setWords(value);if(value.trim()!==search)show(null)};

  if(picked)return <p className="text-sm">Only for <strong>{picked.title} at {picked.company}</strong>{" "}
    <button type="button" className="text-moss underline" onClick={()=>onPick(null)}>Change</button></p>;
  return <div className="space-y-2">
    <input value={words} maxLength={60} onChange={e=>type(e.target.value)} aria-label="Find a job" placeholder="A word from the job's title or description"/>
    {error&&<p className="text-xs text-red-700" role="alert">{error}</p>}
    {found&&(found.jobs.length===0
      ?<p className="muted text-xs">No open job of yours has that word.</p>
      :<ul className="max-h-56 overflow-y-auto rounded-xl border border-black/10">{found.jobs.map(job=><li key={job.id}>
        <button type="button" className="block w-full px-3 py-2 text-left text-sm hover:bg-sage" onClick={()=>onPick({id:job.id,title:job.title,company:job.company})}>{job.title} at {job.company}</button></li>)}</ul>)}
    {found&&found.total>found.next&&<p className="muted text-xs">The first {found.jobs.length} of {found.total}. Add a word to find others, or <button type="button" className="text-moss underline" disabled={loading===found} onClick={()=>more(found)}>show more</button>.</p>}
  </div>;
}
