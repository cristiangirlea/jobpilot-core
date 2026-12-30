import {useState} from "react";
import {ownOnForm} from "@/components/Workspace";
import type {OutboxAnswer} from "@/lib/types";

// A field inside its label does not take over the label's look.
const field="mt-1 font-normal tracking-normal";
const told="rounded-xl bg-sage px-4 py-3 text-sm text-moss";

// What the page does with an answer; each resolves to what went wrong, or "".
export type AnswerActions={
  onPropose:(text:string,basis:string)=>Promise<string>;
  onSave:(text:string)=>Promise<{id:string;updated_at?:string}|string>;
  onApprove:(id:string,asOf:string)=>Promise<string>;
  onApproveDraft:()=>Promise<string>;
  onPrepare:()=>Promise<string>;
};

// AnswerForm resolves one open question of a prepared application. Writing an
// answer and using it are two steps, and neither sends anything. draft is how
// the stored draft it carries stands. own marks a question only the user's
// saved answer may answer, which is told only once known. over marks one that
// waits for no answer any more: its open form stays, with what was typed.
// onHold says whether the form is open.
export function AnswerForm({answer,draft,known,own,over:closing,busy,unverified,onHold,onPropose,onSave,onApprove,onApproveDraft,onPrepare}:{answer:OutboxAnswer;draft?:"waiting"|"approved"|"changed";
  known:boolean;own:boolean;over:boolean;busy:boolean;unverified:boolean;onHold:(open:boolean)=>void}&AnswerActions){
  const [open,setOpen]=useState(false);
  // The keyboard goes back to the button that opened the form.
  const [closed,setClosed]=useState(false);
  const [text,setText]=useState("");
  const [basis,setBasis]=useState("I wrote this myself.");
  const [error,setError]=useState("");
  // The stored answer that waits for approval, with the wording and the time it was stored, and whether it was approved here.
  const [stored,setStored]=useState<{id:string;text:string;asOf:string;approved?:boolean}|null>(null);
  const theirs=ownOnForm.includes(answer.source)||answer.type==="file",over=closing||theirs;
  if(!open&&theirs)return null;
  const options=answer.options??[],several=answer.type==="multiselect";
  const show=(on:boolean)=>{setOpen(on);setClosed(!on);onHold(on)};
  // Options may hold a comma, so what is picked is not read back from the text.
  const [picked,choose]=[text?text.split("\n"):[],(list:string[])=>write(list.join("\n"))];
  const wording=several?options.filter(x=>picked.includes(x)).join(", "):text.trim();
  function write(next:string){setText(next);setStored(null);setError("")}
  const run=async(work:()=>Promise<string>)=>{setError("");const problem=await work();setError(problem);return !problem};
  const propose=()=>run(()=>onPropose(wording,basis)).then(ok=>{if(ok){setText("");show(false)}});
  const save=()=>run(async()=>{const saved=await onSave(wording);if(typeof saved==="string")return saved;setStored({id:saved.id,text:wording,asOf:saved.updated_at??""});return ""});
  const approve=(saved:NonNullable<typeof stored>)=>run(()=>onApprove(saved.id,saved.asOf)).then(ok=>{if(ok)setStored({...saved,approved:true})});
  const unlisted=several&&!options.length;
  const proposable=known&&!own&&!over;
  return <div className="w-full space-y-2">
    {!stored&&draft==="changed"&&<p className={told}>Your stored answer says something else by now. Prepare this application again to use it.</p>}
    {!stored&&draft==="approved"&&<p className={told}>Approved, as this application carries it.</p>}
    {stored&&<div className={told}>
      {stored.approved?<p>Approved. Prepare this application again to use it.</p>
        :<p>Saved to your answers for this job, not approved: <span className="whitespace-pre-wrap">{stored.text}</span></p>}
      {!stored.approved?<button type="button" className="btn-secondary mt-2 !py-2" disabled={busy} aria-label={`Approve this answer: ${answer.label}`} onClick={()=>approve(stored)}>Approve this answer</button>
        :!over&&<button type="button" className="btn-secondary mt-2 !py-2" disabled={busy||unverified} onClick={()=>run(onPrepare).then(ok=>{if(ok){setStored(null);setText("");show(false)}})}>Prepare again</button>}
    </div>}
    {!open&&<div className="flex flex-wrap gap-2">
      {unlisted?<p className="muted text-xs">The choices of this question could not be read, so it cannot be answered here. Prepare this application again, or answer it on the employer&apos;s form.</p>
        :<button type="button" className="btn-secondary !py-2" autoFocus={closed} aria-label={`Write an answer: ${answer.label}`} onClick={()=>show(true)}>Write an answer</button>}
      {!stored&&draft==="waiting"&&<button type="button" className="btn-secondary !py-2" disabled={busy||!known} aria-label={`Approve the draft: ${answer.label}`} onClick={()=>run(onApproveDraft)}>Approve the draft</button>}
    </div>}
    {open&&<div className="space-y-3 rounded-xl border border-black/10 px-4 py-3">
      {over&&<p className="text-sm text-amber-800">This application no longer takes an answer to this question here. What you wrote is kept until you close it: copy it, or save it to your answers.</p>}
      {/* Nothing typed while an action runs could be told from what it stored. */}
      {several?<fieldset disabled={busy}><legend className="text-sm font-medium">Your answer</legend>
          {options.map((x,i)=><label key={x} className="mt-1 flex items-center gap-2 !text-sm !font-normal !normal-case !tracking-normal"><input type="checkbox" className="!w-auto" autoFocus={!i} checked={picked.includes(x)}
            onChange={e=>choose(e.target.checked?[...picked,x]:picked.filter(y=>y!==x))}/>{x}</label>)}</fieldset>
        :<label>Your answer{options.length>0
          ?<select className={field} autoFocus disabled={busy} value={text} onChange={e=>write(e.target.value)}><option value="">Choose</option>{options.map(x=><option key={x} value={x}>{x}</option>)}</select>
          :<textarea className={field} autoFocus readOnly={busy} rows={4} value={text} onChange={e=>write(e.target.value)}/>}</label>}
      {proposable&&<label>What it rests on<input className={field} readOnly={busy} value={basis} onChange={e=>setBasis(e.target.value)}/></label>}
      <div className="flex flex-wrap gap-2">
        {proposable&&<button type="button" className="btn-primary !py-2" disabled={busy||!wording||!basis.trim()} onClick={propose}>Propose for this application</button>}
        <button type="button" className="btn-secondary !py-2" disabled={busy||!wording||!!stored} onClick={save}>Save to my answers</button>
        <button type="button" className="btn-secondary !py-2" disabled={busy} onClick={()=>show(false)}>Close</button>
      </div>
      {!known&&!over&&<p className="muted text-xs">Whether other wording may be proposed here is not known yet.</p>}
      <p className="muted text-xs">{own?"Only an answer you saved yourself may answer this. Save it, approve it, and prepare this application again to use it."
        :"Neither approves the answer or sends anything. A proposal waits here until you use it; a saved answer waits for your approval."}</p>
    </div>}
    {error&&<p role="alert" className="rounded-xl bg-red-50 px-4 py-3 text-sm text-red-700">{error}</p>}
  </div>;
}
