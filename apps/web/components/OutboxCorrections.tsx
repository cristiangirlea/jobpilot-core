import {OutboxCorrection} from "@/lib/types";

const Wording=({of:x}:{of:OutboxCorrection})=>x.selections?.length
  ?<ul className="list-disc pl-5 text-sm">{x.selections.map(option=><li key={option}>{option}</li>)}</ul>
  :<p className="whitespace-pre-wrap text-sm [overflow-wrap:anywhere]">{x.text}</p>;

const outcome:Record<string,string>={declined:"You declined this",replaced:"No longer used"};
// The timeline names a proposal by the same start of its ID.
const by=(x:OutboxCorrection)=>`Proposal ${x.id.slice(0,8)}, by ${x.proposed_by==="agent"?"an agent":"you"}`;

// OutboxCorrections shows the corrections of one text of a prepared
// application: the exact wording that waits with what it is based on, the one
// in use, and earlier ones. of names the text. Without onDecide nothing can be
// decided any more.
export function OutboxCorrections({corrections,of,busy,approved,onDecide}:{corrections:OutboxCorrection[];of:string;busy:boolean;approved:boolean;
  onDecide?:(correction:OutboxCorrection,accept:boolean)=>void}){
  const pending=corrections.filter(x=>x.status==="pending"),used=corrections.filter(x=>x.status==="accepted");
  const earlier=corrections.filter(x=>x.status!=="pending"&&x.status!=="accepted");
  if(!corrections.length)return null;
  return <div className="mt-2 w-full space-y-2">
    {pending.map(x=><div key={x.id} className="rounded-xl bg-amber-50 px-4 py-3">
      <p className="text-sm font-semibold text-amber-900">Proposed wording, not used yet</p>
      <div className="mt-2 max-h-72 overflow-auto rounded-lg bg-white p-3"><Wording of={x}/></div>
      <p className="mt-2 text-sm text-amber-800 [overflow-wrap:anywhere]"><b>{by(x)}. Based on:</b> {x.basis}</p>
      <p className="mt-1 text-xs text-amber-800">JobPilot has not checked this against your profile or CV.{onDecide&&` Check that every word is true before using it.${approved?" Using it withdraws the approval you gave.":""}`}</p>
      {onDecide&&<>
        <div className="mt-3 flex flex-wrap gap-2">
          <button className="btn-primary !py-2" disabled={busy} aria-label={`Use this wording: ${of}`} onClick={()=>onDecide(x,true)}>Use this wording</button>
          <button className="btn-secondary !py-2" disabled={busy} aria-label={`Decline: ${of}`} onClick={()=>onDecide(x,false)}>Decline</button>
        </div>
      </>}
    </div>)}
    {used.map(x=><div key={x.id} className="rounded-xl bg-black/[0.03] px-4 py-3 text-sm">
      <p>You accepted this wording{x.accepted_at&&` on ${new Date(x.accepted_at).toLocaleDateString()}`}. It is kept when the application is prepared again.</p>
      <p className="muted mt-1 [overflow-wrap:anywhere]">{by(x)}. Based on: {x.basis}</p>
      {onDecide&&<button className="btn-secondary mt-2 !py-2" disabled={busy} aria-label={`Stop using it: ${of}`} onClick={()=>onDecide(x,false)}>Stop using it</button>}
    </div>)}
    {earlier.length>0&&<details className="text-sm"><summary className="muted cursor-pointer text-xs">Earlier proposals ({earlier.length})</summary>
      <ul className="mt-2 space-y-2">{earlier.map(x=><li key={x.id} className="rounded-lg bg-black/[0.03] p-3">
        <p className="muted text-xs">{x.accepted_at?`You accepted this on ${new Date(x.accepted_at).toLocaleDateString()}; no longer used`:outcome[x.status]||x.status} · {by(x)}</p><Wording of={x}/></li>)}</ul></details>}
  </div>;
}
