import Link from "next/link";
import {AvailabilityLine} from "@/components/Availability";
import {JobDescription} from "@/components/JobDescription";
import {jobHref} from "@/lib/api";
import {Job} from "@/lib/types";

// The posting an application answers, to read beside it. The page already
// holds the text, so opening it asks for nothing and counts as no click. It
// links to the job's own page only, which decides whether an apply link shows.
export function JobPosting({job}:{job?:Job}){
  if(!job)return <section className="rounded-xl bg-black/[0.03] px-4 py-3 text-sm"><h3 className="font-semibold">Job description</h3><p className="muted mt-1">The job could not be read. Reload the page to try again.</p></section>;
  const facts=[["Location",job.location],["Remote policy",job.remote_type],["Source",job.source_name]];
  return <section className="rounded-xl bg-black/[0.03] px-4 py-3 text-sm">
    <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
      <dl className="flex min-w-0 flex-wrap gap-x-4 gap-y-1 text-xs">{facts.map(([label,value])=><div key={label} className="flex min-w-0 gap-1"><dt className="text-ink/50">{label}</dt><dd className="min-w-0 break-words font-semibold">{value?.trim()||"not stated"}</dd></div>)}</dl>
      <Link className="font-semibold text-moss underline" href={jobHref(job)}>View job details</Link>
    </div>
    <p className="mt-1 text-xs text-ink/50"><AvailabilityLine job={job}/></p>
    <details className="mt-2">
      <summary className="cursor-pointer font-semibold">Job description</summary>
      <div className="[overflow-wrap:anywhere]"><JobDescription text={job.description||""}/></div>
    </details>
  </section>;
}
