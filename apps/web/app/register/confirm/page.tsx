"use client";
import Link from "next/link";import {FormEvent,useEffect,useState} from "react";import {api} from "@/lib/api";import {ErrorMessage,Field} from "@/components/UI";
// Opened from the sign-up email: choosing a password here creates the account.
// The token is in the fragment, which never reaches a server log; it is kept
// in memory once read, so a failed attempt can be tried again.
export default function ConfirmSignUp(){
  const [token,setToken]=useState(''),[read,setRead]=useState(false),[password,setPassword]=useState(''),[error,setError]=useState(''),[message,setMessage]=useState(''),[busy,setBusy]=useState(false);
  useEffect(()=>{const t=new URLSearchParams(window.location.hash.slice(1)).get('token');if(t){setToken(t);history.replaceState(null,'',window.location.pathname)}setRead(true)},[]);
  async function submit(e:FormEvent){e.preventDefault();setError('');setBusy(true);try{
      const r=await api<{status:string}>('/auth/register/confirm',{method:'POST',body:JSON.stringify({token,password})});setMessage(r.status);setToken('');setPassword('')
    }catch(e){setError(e instanceof Error?e.message:'Unable to continue')}finally{setBusy(false)}}
  return <main className="grid min-h-screen place-items-center p-6"><form onSubmit={submit} className="w-full max-w-md rounded-3xl bg-white p-7 shadow-soft sm:p-10"><p className="eyebrow">Your account</p><h2 className="mt-2 text-3xl font-semibold">Finish creating your account</h2>
    <p className="muted mt-2 mb-7">Choose the password you will sign in with. The link works once and expires 24 hours after it was sent.</p>
    <ErrorMessage message={error}/>{message&&<div className="mb-4 rounded-xl bg-emerald-50 px-4 py-3 text-sm text-emerald-800">{message}</div>}
    {read&&!token&&!message&&<p className="muted mb-4">This link has no token. Open the link from the email again.</p>}
    {token&&<div className="space-y-4"><Field label="Password"><input type="password" required minLength={8} autoComplete="new-password" value={password} onChange={e=>setPassword(e.target.value)}/></Field>
    <button className="btn w-full" disabled={busy}>{busy?'Working…':'Create account'}</button></div>}
    <p className="muted mt-6 text-center"><Link className="font-semibold text-moss" href="/login">Sign in</Link></p></form></main>;
}
