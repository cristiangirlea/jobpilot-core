import {useEffect,useState} from "react";
import {apiAs} from "@/lib/api";
import type {OutboxEntry} from "@/lib/types";

// Whether an application takes no action any more. A failed one is prepared again from its job.
export const isDone=(entry:OutboxEntry)=>["sent","cancelled","sending"].includes(entry.status);

// useReview reads one application by itself: that answer says what the
// application is now and, in its review, what stands between it and its
// approval. entry is what to show and act on: the answer, or listed until
// there is one. known is false until the answer about it is in, and again
// while it is asked for once more: nothing may be approved then. asked is
// raised to ask again. onRead is told each answer, for what follows the application beside it.
export function useReview(listed:OutboxEntry,session:string|null,asked:number,onRead:(entry:OutboxEntry)=>void){
  const [read,setRead]=useState<{of:string;from:string;entry?:OutboxEntry;known?:boolean;error?:string}>({of:"",from:""});
  const [tries,setTries]=useState(0);
  const from=[listed.version,listed.status,listed.updated_at,listed.cv_document_id,listed.cv?.approved,listed.corrections?.length].join(" "),of=`${from} ${asked} ${tries}`;
  const done=isDone(listed);
  useEffect(()=>{
    if(done)return;
    let live=true;
    setRead(last=>({...last,of,known:false,error:""}));
    apiAs<OutboxEntry>(session,`/outbox/${encodeURIComponent(listed.id)}`).then(entry=>{
      if(!entry.review)throw new Error("The server did not say.");
      if(!live)return;
      setRead({of,from,entry,known:true});onRead(entry);
    }).catch(e=>{if(live)setRead(last=>({...last,of,error:(e as Error).message}))});
    return()=>{live=false};
  },[session,listed.id,of,from,done,onRead]);
  const current=!done&&read.from===from?read.entry:undefined;
  return {entry:current?{...current,job:current.job??listed.job}:listed,
    // Of the entry shown, or the last one read, which is told by current.
    review:read.entry?.review,current:!!current,
    known:!!current&&read.of===of&&!!read.known,error:read.of===of?read.error??"":"",retry:()=>setTries(n=>n+1)};
}
