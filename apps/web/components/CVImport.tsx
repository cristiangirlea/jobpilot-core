import {useEffect,useRef,useState} from "react";
import {ErrorMessage} from "@/components/UI";
import {api} from "@/lib/api";
import {CVImportItem,CVImportResult,CVImportReview,Experience,Skill} from "@/lib/types";

const groups=[["field","Profile"],["experience","Experience"],["skill","Skills"]] as const;
const fieldNames:Record<string,string>={linkedin:"LinkedIn",github:"GitHub",current_title:"Current title",years_experience:"Years of experience"};
const marks:Record<string,string>={new:"new",change:"changes your entry",similar:"likely a duplicate"};
const nameOf=(item:CVImportItem)=>item.kind==="field"?fieldNames[item.name]||item.name[0].toUpperCase()+item.name.slice(1):item.name;

function Value({item,value}:{item:CVImportItem;value:unknown}){
  if(item.kind==="field")return <span className="whitespace-pre-wrap">{Array.isArray(value)?value.join(", "):String(value)}</span>;
  if(item.kind==="skill"){const skill=value as Skill;return <>{skill.name}{skill.years?`, ${skill.years} years`:""}</>}
  const role=value as Experience;
  return <>{role.title}{role.company?` at ${role.company}`:", employer not found"}
    {(role.start_date||role.end_date||role.current)&&` · ${role.start_date||"unknown start"} – ${role.current?"present":role.end_date||"unknown end"}`}
    {role.description&&<span className="mt-1 block whitespace-pre-wrap text-xs text-ink/70">{role.description}</span>}</>;
}

// CVImport lists what a CV would write into the profile and writes what is
// ticked. Only new things are ticked to begin with.
export function CVImport({id,onDone,onCancel}:{id:string;onDone:(result:CVImportResult)=>void;onCancel:()=>void}){
  const [review,setReview]=useState<CVImportReview|null>(null);
  const [ticked,setTicked]=useState<string[]>([]);
  const [error,setError]=useState("");
  const [busy,setBusy]=useState(false);
  const [opened,setOpened]=useState(0);
  const sent=useRef(false);
  useEffect(()=>{
    let current=true;
    setReview(null);setError("");
    api<CVImportReview>(`/cv/${id}/import`).then(found=>{if(current){setReview(found);setTicked(found.items.filter(x=>x.status==="new").map(x=>x.key))}})
      .catch(e=>{if(current)setError((e as Error).message)});
    return ()=>{current=false};
  },[id,opened]);

  const save=async()=>{
    if(!review||sent.current)return;
    sent.current=true;setBusy(true);setError("");
    try{onDone(await api<CVImportResult>(`/cv/${id}/import`,{method:"POST",body:JSON.stringify({fingerprint:review.fingerprint,items:ticked})}))}
    catch(e){setError((e as Error).message)}finally{sent.current=false;setBusy(false)}
  };
  const tick=(keys:string[],on:boolean)=>setTicked(now=>[...now.filter(key=>!keys.includes(key)),...on?keys:[]]);
  const employers=review?.items.some(x=>x.kind==="experience"&&x.status!=="change"&&ticked.includes(x.key)&&!!(x.after as Experience).company);

  return <section className="mt-5 rounded-xl border border-black/10 p-4">
    <h3 className="font-semibold">Import into your profile</h3>
    <p className="muted mt-1 text-sm">Only what you tick is written. Projects are not read from a CV, and the profile has no place for education.</p>
    {error&&<div className="mt-3"><ErrorMessage message={error}/>
      <button className="btn-secondary !py-1.5" disabled={busy} onClick={()=>setOpened(n=>n+1)}>Open the review again</button></div>}
    {!review&&!error&&<p className="muted mt-3 text-sm">Comparing with your profile…</p>}
    {review&&groups.map(([kind,title])=>{
      const items=review.items.filter(x=>x.kind===kind),open=items.filter(x=>x.status!=="same"),same=items.filter(x=>x.status==="same");
      if(!items.length)return null;
      const all=open.every(x=>ticked.includes(x.key));
      return <fieldset key={kind} className="mt-4 min-w-0" disabled={busy}>
        <legend className="text-sm font-semibold">{title}</legend>
        {open.length>1&&<button type="button" className="text-xs font-semibold text-moss underline" onClick={()=>tick(open.map(x=>x.key),!all)}>
          {all?"Untick all":"Tick all"}<span className="sr-only"> in {title}</span></button>}
        <ul className="mt-1 space-y-2">{open.map(item=>
          <li key={item.key}><label className="mb-0 flex items-start gap-2 text-sm font-normal normal-case tracking-normal text-ink">
            <input type="checkbox" className="mt-0.5 !w-auto shrink-0" checked={ticked.includes(item.key)} onChange={e=>tick([item.key],e.target.checked)}/>
            <span className="min-w-0 [overflow-wrap:anywhere]">
              {item.kind==="field"&&<b>{nameOf(item)}: </b>}<Value item={item} value={item.after}/>
              {" "}<span className={`rounded px-1.5 py-0.5 text-xs font-semibold ${item.status==="new"?"bg-sage text-moss":"bg-amber-50 text-amber-900"}`}>{marks[item.status]}</span>
              {item.before!=null&&<span className="muted mt-0.5 block text-xs">{item.status==="change"?"Now: ":"Similar to: "}<Value item={item} value={item.before}/></span>}
            </span></label></li>)}</ul>
        {same.length>0&&<p className="muted mt-2 text-xs">Already in your profile: {same.map(nameOf).join(", ")}</p>}
      </fieldset>})}
    {review&&!review.items.length&&<p className="mt-3 text-sm">Nothing was read from this CV that a profile can hold.</p>}
    {employers&&<p className="mt-4 text-sm">Employers of the roles you add are excluded from your matches.</p>}
    <div className="mt-4 flex flex-wrap gap-2">
      {review&&<button className="btn-primary !py-2" disabled={busy||!ticked.length} onClick={save}>{busy?"Importing…":`Import ${ticked.length} selected`}</button>}
      <button className="btn-secondary !py-2" disabled={busy} onClick={onCancel}>Cancel</button>
    </div>
  </section>;
}
