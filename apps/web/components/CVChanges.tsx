import {CVChanges as Changes,CVLineChange,CVVersion} from "@/lib/types";

const status={unchanged:"Unchanged",reordered:"Reordered",changed:"Changed",left_out:"Left out"};
const kinds:Record<CVLineChange["kind"],{label:string;tone:string}>={
  kept:{label:"",tone:""},
  moved:{label:"Moved",tone:"bg-black/5 text-ink/70"},
  added:{label:"Added from your profile",tone:"bg-emerald-50 text-emerald-800"},
  reworded:{label:"Reworded",tone:"bg-amber-100 text-amber-900"},
  unsupported:{label:"Not in your profile or CV",tone:"bg-red-100 text-red-800"},
  dropped:{label:"Left out",tone:"bg-black/5 text-ink/70"},
};
const sources={cv:"your CV",profile:"your profile"};

const version=(x:CVVersion)=>x.kind==="profile"?"your profile (no CV is stored)":`${x.label||x.filename||"a CV"}${x.fingerprint?`, version ${x.fingerprint.slice(0,8)}`:""}`;
const Version=({x}:{x:CVVersion})=><dd>{version(x)}{x.id&&<span className="muted block text-xs">Document {x.id}</span>}</dd>;

function Line({line}:{line:CVLineChange}){
  const kind=kinds[line.kind]??{label:line.kind,tone:"bg-black/5"};
  return <li className="text-sm [overflow-wrap:anywhere]">
    {kind.label&&<span className={`mr-2 inline-block rounded-md px-1.5 py-0.5 text-xs font-semibold ${kind.tone}`}>{kind.label}</span>}
    {line.kind==="dropped"?<del>{line.text}</del>:line.kind==="kept"||line.kind==="moved"?line.text:<ins className="no-underline">{line.text}</ins>}
    {line.before&&<p className="muted text-xs">Instead of: <del>{line.before}</del></p>}
    {line.kind!=="dropped"&&line.evidence?.filter(x=>x.text!==line.text||line.kind==="reworded").map((x,i)=>
      <p key={i} className="muted text-xs">Based on {sources[x.source]}: “{x.text}”</p>)}
  </li>;
}

// CVChanges shows what a tailored CV says differently from what it was written
// from, and the exact text each changed line rests on.
export function CVChanges({changes}:{changes:Changes}){
  return <div className="mt-4 space-y-4">
    <dl className="grid gap-x-3 gap-y-1 text-sm [overflow-wrap:anywhere] sm:grid-cols-[max-content_1fr]">
      <dt className="muted">Compared with</dt><Version x={changes.base}/>
      <dt className="muted">This CV</dt><Version x={changes.proposed}/>
    </dl>
    {changes.stale.length+changes.warnings.length>0&&<div className="rounded-xl bg-amber-50 px-4 py-3 text-sm text-amber-900">
      <p className="font-semibold">Check before approving</p>
      <ul className="mt-1 space-y-0.5 [overflow-wrap:anywhere]">{[...changes.stale,...changes.warnings].map((x,i)=><li key={i}>· {x}</li>)}</ul>
    </div>}
    {changes.sections.map((section,i)=>{
      const lines=<ul className="mt-2 space-y-2">{section.lines.map((line,at)=><Line key={at} line={line}/>)}</ul>;
      return <section key={i} className="rounded-xl border border-black/10 p-4" aria-label={section.title}>
        <h3 className="flex flex-wrap items-baseline justify-between gap-2 text-sm font-semibold"><span className="[overflow-wrap:anywhere]">{section.title}</span>
          <span className="muted text-xs font-normal">{status[section.status]??section.status}</span></h3>
        {section.status==="unchanged"?<details><summary className="muted mt-1 cursor-pointer text-xs">Show the text</summary>{lines}</details>:lines}
      </section>;
    })}
    <p className="muted text-xs">Every line is compared with your CV and your profile as they are now. A word of the job posting proves nothing here.</p>
  </div>;
}
