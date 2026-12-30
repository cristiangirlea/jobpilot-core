import {hostOf} from "@/lib/api";
import {Job,JobClosure} from "@/lib/types";

const day=(at:string)=>new Date(at).toLocaleDateString();
const moment=(at:string)=>new Date(at).toLocaleString(undefined,{dateStyle:"medium",timeStyle:"short"});

// closedName is what a closed posting is called. One that only the site which
// listed it says is gone may still be open at the employer.
export const closedName=(job:Job)=>job.closed_by_listing?"No longer listed":"No longer available";

// Whether the last check that got an answer was another one than the closing itself.
const answered=(job:Job)=>!!job.verified_at&&job.verified_at!==job.closed_at;

// availability says in a few words what the latest check of the posting found.
export function availability(job:Job){
  if(job.closed_at)return `${closedName(job)} since ${day(job.closed_at)}${job.check_problem&&job.last_checked_at?`, unable to verify on ${moment(job.last_checked_at)}`:""}${answered(job)?`, last check with an answer on ${day(job.verified_at!)}`:""}`;
  if(job.check_problem&&job.last_checked_at)return `Unable to verify on ${moment(job.last_checked_at)}${job.verified_at?`, last seen available on ${day(job.verified_at)}`:""}`;
  if(job.verified_at)return `Available when checked on ${day(job.verified_at)}`;
  return job.last_checked_at?`Checked on ${moment(job.last_checked_at)}, before results were kept`:"";
}

export function AvailabilityNote({job}:{job?:Job}){
  const said=job&&availability(job);
  return said?<p className="muted text-xs">{said}</p>:null;
}

// AvailabilityLine shows the latest check and, when it got no answer, why and
// when the posting was last seen.
export function AvailabilityLine({job}:{job:Job}){
  const said=availability(job);
  if(!said)return <span>Not checked yet</span>;
  if(job.closed_at)return <span>{said}{job.closed_reason&&`: ${job.closed_reason}`}</span>;
  if(!job.check_problem)return <span>{said}</span>;
  return <span>{said}{job.verified_at?".":". No check has got an answer yet."} The latest: {job.check_problem}.</span>;
}

// ClosedPosting stands on a closed job's own page. The address stays as a
// record of where the posting was, not as a way to apply.
export function ClosedPosting({job}:{job:Job}){
  if(!job.closed_at)return null;
  const link=[job.employer_url,job.apply_url].find(x=>x&&/^https?:\/\//i.test(x));
  return <section className="mb-5 rounded-2xl border border-slate-200 bg-slate-50 p-4 text-sm text-slate-700">
    <strong>{closedName(job)}</strong>
    <p className="mt-1">Closed on {moment(job.closed_at)}: {job.closed_reason||"it is no longer available"}.{job.last_checked_at&&` Last checked on ${moment(job.last_checked_at)}${job.check_problem?`, without an answer: ${job.check_problem}`:""}.`}
      {answered(job)&&job.verified_at!==job.last_checked_at&&` The last check that got an answer was on ${moment(job.verified_at!)}.`}
      {job.closed_by_listing&&` Only ${job.source_name||"the site that listed it"} says so; the employer's own page is not known.`} It stays here for your records, but it can no longer be applied to.</p>
    {link&&<p className="mt-1">Original posting, for reference: <a className="break-all underline" href={link} target="_blank" rel="noopener noreferrer">{hostOf(link)}</a></p>}
  </section>;
}

export function EarlierClosures({items}:{items?:JobClosure[]}){
  if(!items?.length)return null;
  return <div className="mb-4 text-xs text-ink/50">Closed before and opened again:<ul>{items.map(x=><li key={x.closed_at}>{day(x.closed_at)} to {day(x.reopened_at)}{x.reason&&`: ${x.reason}`}</li>)}</ul></div>;
}
