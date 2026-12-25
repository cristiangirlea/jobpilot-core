import Link from "next/link";
import type {ApplicationHistory as History,HistoryCV} from "@/lib/types";

const relations={same_role:"Same role",different_role:"Different role",uncertain_role:"Role not certain"};

// The one-line state a job card shows, or "" when history has nothing to say now.
export function historyChip(history?:History){
 if(!history?.entries.length)return "";
 if(history.blocked)return "Excluded by history";
 const current=history.entries.filter(entry=>entry.in_window);
 if(!current.length)return "";
 return current.some(entry=>entry.relation==="same_role")?"Applied to this role before":"Applied to this company before";
}

// Where an application is being reviewed: the CV it carries now, and how to give it another.
type Reuse={carried?:string;chosen?:boolean;busy:boolean;onUse:(cv:HistoryCV,earlier:string)=>void};

const unusable={withdrawn:"You withdrew this CV's approval, so it is shown for information only.",changed:"The stored CV is no longer the file that was sent, so it is shown for information only.",
 deleted:"This CV is no longer stored, so it cannot be used again.",unverified:"JobPilot did not record which file was sent, so it cannot offer it again."};
const family=(name?:string)=>name&&name!=="general"?` for ${name} roles`:"";

// What can be done with the CV of an earlier application.
function EarlierCV({cv,earlier,reuse}:{cv:HistoryCV;earlier:string;reuse?:Reuse}){
 const carried=!!reuse&&reuse.carried===cv.document_id;
 if(!cv.state)return null;
 if(cv.state!=="available")return <p className="muted">{unusable[cv.state]}</p>;
 return <div className="space-y-2">
  {cv.newer&&<p className="rounded-lg bg-amber-50 px-3 py-2 text-amber-800">You have a newer CV: {cv.newer.filename}{family(cv.newer.role_family)}, stored {cv.newer.created_at.slice(0,10)}{!cv.newer.approved&&", not approved"}. The one sent then was written{family(cv.role_family)||" for no particular kind of role"}.</p>}
  <div className="flex flex-wrap items-center gap-2">
   <Link className="btn-secondary !py-2" href={`/cv?open=${encodeURIComponent(cv.document_id!)}`}>Preview previous CV</Link>
   {reuse&&(carried&&reuse.chosen?<span className="muted">This application carries it.</span>
    :<button className="btn-secondary !py-2" disabled={reuse.busy} onClick={()=>reuse.onUse(cv,earlier)}>Use this CV</button>)}
  </div>
  {reuse&&!(carried&&reuse.chosen)&&<p className="muted text-xs">{carried?"This application carries it already. Using it makes it your choice.":"Replacing the CV withdraws an approval you gave this application."}</p>}
 </div>;
}

export function ApplicationHistory({history,reuse}:{history?:History;reuse?:Reuse}){
 if(!history?.entries.length)return null;
 return <section className="mb-5 space-y-3 rounded-xl border border-black/10 p-4" aria-label="Earlier applications to this company">
  <h2 className="font-semibold">Earlier applications to this company</h2>
  <p className="text-sm">{history.blocked?"Excluded by your application-history rule.":history.entries.some(entry=>entry.in_window)?"You applied to this company before.":"Earlier applications are outside your lookback."}</p>
  {history.entries.map(entry=><article className="space-y-1 break-words border-t border-black/5 pt-3 text-sm" key={entry.id}>
   <h3 className="font-semibold">{entry.employer} - {entry.title||"Role unknown"}</h3>
   <p>{relations[entry.relation]}{entry.title_changed&&" - title changed since"}</p>
   <p>Applied: {entry.date_unknown||!entry.applied_at?"Unknown date":entry.applied_at} - {entry.status}</p>
   {entry.outcome_at&&<p>Outcome date: {entry.outcome_at}</p>}
   {entry.outcome_unclear&&<p>The recorded evidence does not settle the latest outcome. All of it is under External application history on the Applications page.</p>}
   {entry.requisition&&<p>Requisition: {entry.requisition}</p>}
   <p>Source: {entry.source}</p><p>Evidence: {entry.evidence_kind} - {entry.evidence_ref}</p>
   {!entry.in_window&&<p className="muted">Outside the lookback</p>}
   <p>{entry.cv?.document_id?<>CV used: {entry.cv.filename||`a file no longer stored (document ${entry.cv.document_id})`}{entry.cv.fingerprint&&` · version ${entry.cv.fingerprint.slice(0,8)}`}{entry.cv.version_at&&` (${entry.cv.version_at.slice(0,10)})`}</>:entry.cv_label?<>CV used: {entry.cv_label}</>:"CV used: Unknown. The previous application still counts."}</p>
   {entry.cv?.document_id&&<EarlierCV cv={entry.cv} earlier={entry.id} reuse={reuse}/>}
   {entry.job_id&&<p><Link className="text-moss underline" href={`/jobs/${encodeURIComponent(entry.job_id)}`}>View recorded job</Link></p>}
   {entry.canonical_url&&<p>Canonical URL (reference only): {entry.canonical_url}</p>}
  </article>)}
  <p className="muted text-xs">JobPilot has not checked any mailbox. This list holds only what was imported or recorded here.</p>
 </section>;
}
