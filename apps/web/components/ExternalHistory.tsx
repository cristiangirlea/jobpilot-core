"use client";
import {useEffect,useState} from "react";
import {api} from "@/lib/api";
import {ExternalApplication,HistoryPage} from "@/lib/types";
import {ErrorMessage} from "@/components/UI";

export function ExternalHistory(){
 const [items,setItems]=useState<ExternalApplication[]>([]),[next,setNext]=useState(""),[error,setError]=useState(""),[busy,setBusy]=useState(false);
 async function load(after=""){setBusy(true);try{const page=await api<HistoryPage>(`/application-history?limit=50&after=${encodeURIComponent(after)}`);setItems(old=>after?[...old,...page.items]:page.items);setNext(page.next);setError("")}catch(e){setError(e instanceof Error?e.message:"Could not load history")}finally{setBusy(false)}}
 useEffect(()=>{void load()},[]);
 return <section className="mt-8 space-y-3" aria-label="External application history"><h2 className="text-xl font-semibold">External application history</h2><p className="muted">Private records imported from earlier applications. Evidence references are supplied facts; JobPilot has not independently verified them. These records have no application actions.</p><ErrorMessage message={error}/>{!busy&&!error&&!items.length&&<p className="muted">No external history imported.</p>}{items.map(x=><details className="card !p-4" key={x.id}><summary className="cursor-pointer font-semibold">{x.employer} · {x.title||"Role unknown"} · {x.latest_status||x.status}{x.outcome_unclear&&" (unclear)"}</summary><dl className="mt-3 grid gap-2 text-sm sm:grid-cols-2">{Object.entries({"External key":x.external_key,"Requisition":x.requisition,"Canonical URL (reference only)":x.canonical_url,"Original applied date":x.applied_at,"Original outcome date":x.outcome_at,"Source":x.source,"Evidence kind":x.evidence_kind,"Evidence reference":x.evidence_ref,"CV version (historical reference)":x.cv_version,"Imported at":x.imported_at}).map(([k,v])=><div className="break-words" key={k}><dt className="font-semibold">{k}</dt><dd>{v||"Unknown"}</dd></div>)}</dl>{!!x.outcomes?.length&&<Outcomes record={x}/>}</details>)}{next&&<button className="btn" disabled={busy} onClick={()=>void load(next)}>Load more history</button>}</section>
}

// The import's own outcome stays above; these were recorded after it.
function Outcomes({record}:{record:ExternalApplication}){
 return <section className="mt-4 border-t border-black/5 pt-3 text-sm" aria-label="Later outcomes">
  <h3 className="font-semibold">Later outcomes</h3>
  <p className="muted mt-1">The import above is unchanged and says {record.status}{record.outcome_at&&` on ${record.outcome_at}`}.{record.outcome_unclear&&" The evidence does not settle which outcome is the latest, so none replaces another."}</p>
  <ol className="mt-2 space-y-2">{record.outcomes!.map(x=><li className="break-words" key={x.id}><span className="font-semibold">{x.status}</span> · {x.occurred_at||"date unknown"}<br/><span className="muted">{x.evidence_kind}: {x.evidence_ref}, from {x.source}. Recorded {x.recorded_at}</span></li>)}</ol>
 </section>;
}
