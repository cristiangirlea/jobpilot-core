import type {KeyboardEvent,ReactNode} from "react";
import type {OutboxEntry} from "@/lib/types";

export type Section="job"|"cv"|"letter"|"questions"|"activity";
const sections:[Section,string][]=[["job","Job"],["cv","CV"],["letter","Cover letter"],["questions","Questions"],["activity","Activity"]];

// SectionTabs switches between the parts of one application. open counts what
// waits for the user in a part.
export function SectionTabs({section,open,onSection}:{section:Section;open:Partial<Record<Section,number>>;onSection:(section:Section)=>void}){
  const move=(event:KeyboardEvent<HTMLButtonElement>,at:number)=>{
    const to=({ArrowRight:at+1,ArrowLeft:at-1,Home:0,End:sections.length-1} as Record<string,number>)[event.key];
    if(to===undefined)return;
    event.preventDefault();
    const next=(to+sections.length)%sections.length;
    onSection(sections[next][0]);
    (event.currentTarget.parentElement?.children[next] as HTMLElement|undefined)?.focus();
  };
  return <div role="tablist" aria-label="Parts of this application" className="flex flex-wrap gap-1">
    {sections.map(([name,label],i)=><button key={name} type="button" role="tab" id={`tab-${name}`} aria-controls={`part-${name}`} aria-selected={section===name}
      tabIndex={section===name?0:-1} onClick={()=>onSection(name)} onKeyDown={event=>move(event,i)}
      className={`rounded-lg px-3 py-1.5 text-xs font-semibold ${section===name?"bg-ink text-white":"bg-black/5"}`}>
      {label}{!!open[name]&&` (${open[name]})`}</button>)}
  </div>;
}

// Part is one section. It stays in the page while another is shown, so what was typed in it is kept.
export function Part({name,section,children}:{name:Section;section:Section;children:ReactNode}){
  return <div role="tabpanel" id={`part-${name}`} aria-labelledby={`tab-${name}`} tabIndex={0} hidden={section!==name} className="space-y-5">{children}</div>;
}

// Where one application stands: how many refusals beside its blockers an approval
// would meet, whether that is known yet, whether its posting was applied to
// before, and whether one handed back may have arrived.
type Standing={entry:OutboxEntry;refusals:number;known:boolean;applied?:string;rejected:boolean;earlier:boolean;unverified:boolean;arrived?:boolean;sending:boolean};

// NextStep is the one thing to do next, with the way to it.
export function NextStep({onSection,...standing}:Standing&{onSection:(section:Section)=>void}){
  const [text,to]=step(standing);
  return <p className="text-sm"><b>Next:</b> {text}{to&&<> <button type="button" className="font-semibold text-moss underline" onClick={()=>onSection(to)}>{to==="cv"?"Go to the CV":"Go to the questions"}</button></>}</p>;
}

function step({entry,refusals,known,applied,rejected,earlier,unverified,arrived,sending}:Standing):[string,Section?]{
  if(entry.status==="sent")return ["nothing. It was sent through the employer's form."];
  if(entry.status==="cancelled")return ["nothing. You removed it from the queue."];
  if(entry.status==="sending")return ["wait. It is being sent now."];
  // Approved, it would still go out.
  if(applied)return [`${entry.status==="failed"?"nothing.":entry.status==="approved"?"remove it, or it is sent as well.":"remove it."} You recorded this application as ${applied}.`];
  if(earlier)return [`${entry.status==="failed"?"nothing.":"remove it."} This posting is not to be applied to again.`];
  if(entry.status==="failed"&&arrived!==false)return [arrived?"check with the employer whether it arrived, before you apply again.":"read below why it stopped, before you apply again."];
  if(rejected)return ["remove it. This job is rejected now."];
  if(entry.job?.closed_at)return ["remove it. The posting has closed, so it can no longer be applied to."];
  if(entry.status==="failed")return ["apply on the employer's form, then record it here."];
  if(!entry.cv)return ["choose a CV.","cv"];
  if(!entry.cv.approved)return ["read the CV and approve it.","cv"];
  if(entry.answers.some(a=>a.required&&!a.answer.trim()&&!ownOnForm.includes(a.source)))return ["answer the open questions.","questions"];
  if(entry.blockers.length>0)return ["clear what is listed below."];
  if(refusals>0)return ["settle the answers listed below.","questions"];
  if(!known)return ["wait until it is known what is left."];
  if(entry.status==="approved")return [sending?"nothing. It goes out in a few minutes.":"nothing here. This server does not send applications."];
  if(unverified)return ["confirm your email address, then approve it."];
  return ["read it through and approve it."];
}

// What only the applicant can do, on the employer's own form.
export const ownOnForm=["declaration","upload","personal","cv","cover_letter"];
