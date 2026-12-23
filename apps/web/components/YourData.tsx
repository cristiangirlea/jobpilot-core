"use client";

import Link from "next/link";
import {useRef,useState} from "react";
import {useRouter} from "next/navigation";
import {api,apiFile,token} from "@/lib/api";
import {ErrorMessage,Field} from "@/components/UI";
import type {Me} from "@/lib/types";

const otherAccount="You signed in as someone else, or signed out, in another tab. Reload the page to go on.";

// YourData is where an account is downloaded and deleted. The refs stop a
// second click that comes before the first has rendered. session is the one the
// page was opened with: another tab may sign in as someone else since.
export function YourData({me,session}:{me:Me|null|undefined;session:string|null}){
  const router=useRouter();
  const [error,setError]=useState("");
  const [downloading,setDownloading]=useState(false);
  const [deleting,setDeleting]=useState(false);
  const [typed,setTyped]=useState("");
  const downloadSent=useRef(false),deleteSent=useRef(false);
  const confirmed=!!me?.email&&typed.trim().toLowerCase()===me.email.toLowerCase();

  const download=async()=>{
    if(downloadSent.current)return;
    if(token()!==session)return setError(otherAccount);
    downloadSent.current=true;setDownloading(true);setError("");
    try{
      const file=await apiFile("/account/export");
      if(token()!==session)throw new Error(otherAccount);
      const url=URL.createObjectURL(file);
      const link=document.createElement("a");
      link.href=url;link.download="jobpilot-data.json";link.click();
      URL.revokeObjectURL(url);
    }catch(e){setError((e as Error).message)}finally{downloadSent.current=false;setDownloading(false)}
  };
  const remove=async()=>{
    if(deleteSent.current||!confirmed)return;
    if(token()!==session)return setError(otherAccount);
    deleteSent.current=true;setDeleting(true);setError("");
    try{
      await api("/account",{method:"DELETE",body:JSON.stringify({email:typed})});
      if(token()===session)localStorage.removeItem("jobpilot_token");
      router.push("/login");
    }catch(e){setError((e as Error).message);deleteSent.current=false;setDeleting(false)}
  };

  return <section className="card md:col-span-2">
    <h2 className="font-semibold">Your data</h2>
    <p className="muted mt-2 mb-4">Everything the privacy page lists as stored for your account, as one JSON file with your CVs in it. <Link className="font-semibold text-moss" href="/privacy">What is stored, and who receives it</Link></p>
    <ErrorMessage message={error}/>
    <button className="btn-secondary" disabled={downloading} onClick={download}>{downloading?"Preparing…":"Download my data"}</button>
    <h3 className="mt-6 text-sm font-semibold text-red-700">Delete my account</h3>
    <p className="muted mt-2">Deletes your account and everything stored for it: your profile, CVs, matches, applications, answers, history, settings and agent tokens. This cannot be undone. An application already sent stays with the employer.</p>
    {me?.admin&&<p className="muted mt-2">Your discovery sources and schedule, and the invites you created, go too. The jobs they found stay for the other accounts.</p>}
    {me===null&&<p className="mt-2 text-sm text-amber-800">Your account could not be read, so it cannot be deleted from here now. Reload the page to try again.</p>}
    <div className="mt-4 grid gap-3 sm:grid-cols-[1fr_auto] sm:items-end">
      <Field label="Type your account's email to confirm"><input type="email" autoComplete="off" aria-label="Your account's email" value={typed} disabled={!me||deleting} onChange={e=>setTyped(e.target.value)}/></Field>
      <button className="btn-secondary !text-red-700 disabled:cursor-not-allowed disabled:opacity-50" disabled={!confirmed||deleting} onClick={remove}>{deleting?"Deleting…":"Delete my account"}</button>
    </div>
  </section>;
}
