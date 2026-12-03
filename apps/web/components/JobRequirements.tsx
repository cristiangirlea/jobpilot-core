import {Extraction,ExtractedSkills} from "@/lib/types";

const kinds:Record<string,string>={citizenship:"Citizenship",work_authorization:"Work authorization",clearance:"Security clearance",language:"Language"};

function Entries({title,entries}:{title:string;entries:ExtractedSkills[]}){
  if(!entries.length)return null;
  return <><p className="mt-4 text-xs font-bold uppercase tracking-wider text-ink/50">{title}</p><ul className="mt-2 space-y-2 text-sm">{entries.map((x,i)=><li key={i}><span className="font-medium">{x.skills.join(" or ")}</span><blockquote className="mt-0.5 border-l-2 border-black/10 pl-2 text-xs text-ink/55">“{x.quote}”</blockquote></li>)}</ul></>;
}

// The model's reading of the posting that the score used. Every quote is the employer's text, shown as written.
export function JobRequirements({extraction}:{extraction?:Extraction}){
  if(!extraction)return null;
  const {required,nice_to_have,stack,seniority,min_years,constraints}=extraction;
  return <section className="card"><h2 className="font-semibold">What the posting asks for</h2><p className="muted mt-1">Read from the posting by the extraction model; the score uses these. Quotes are the employer's words.</p>
    <Entries title="Required" entries={required||[]}/>
    <Entries title="Bonus" entries={nice_to_have||[]}/>
    <Entries title="Team stack" entries={stack||[]}/>
    {(seniority?.level&&seniority.level!=="unspecified"||min_years!=null)&&<><p className="mt-4 text-xs font-bold uppercase tracking-wider text-ink/50">Experience</p><ul className="mt-2 space-y-2 text-sm">{seniority?.level&&seniority.level!=="unspecified"&&<li><span className="font-medium capitalize">{seniority.level}</span>{seniority.quote&&<blockquote className="mt-0.5 border-l-2 border-black/10 pl-2 text-xs text-ink/55">“{seniority.quote}”</blockquote>}</li>}{min_years!=null&&<li><span className="font-medium">{min_years} years</span></li>}</ul></>}
    {(constraints||[]).length>0&&<><p className="mt-4 text-xs font-bold uppercase tracking-wider text-ink/50">Conditions</p><ul className="mt-2 space-y-2 text-sm">{(constraints||[]).map((x,i)=><li key={i}><span className="font-medium">{kinds[x.kind]||x.kind.replace(/_/g," ")}</span> <span className="text-xs text-ink/50">{x.hard?"required":"preferred"}</span><blockquote className="mt-0.5 border-l-2 border-black/10 pl-2 text-xs text-ink/55">“{x.quote}”</blockquote></li>)}</ul></>}
  </section>;
}
