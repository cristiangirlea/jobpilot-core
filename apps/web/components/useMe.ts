"use client";
import {useEffect,useState} from "react";import {api,token} from "@/lib/api";import type {Me} from "@/lib/types";
// useMe reads what the signed-in account may do (GET /api/me) so the
// navigation and pages can hide what only an admin can use. The API enforces
// every one of these on its own; this only keeps members from seeing controls
// that would refuse them. It is undefined while loading and null when it
// could not be read. The answer is shared within a page load and kept per
// token, so signing in as someone else asks again. It is read again when the
// window regains focus, since the address may have been verified elsewhere.
let cached:{token:string|null;me:Promise<Me>}|null=null;
// The components showing the account, each with the session it is shown for.
const users=new Map<(me:Me)=>void,string|null>();
let asked=0;

// Only the newest answer is used.
function refresh(){
  const session=token();
  // Signed out, or in as someone else, in another tab: not this page's account.
  if(!session||!Array.from(users.values()).includes(session))return;
  const mine=++asked,me=api<Me>("/me");
  me.then(now=>{
    if(mine!==asked||token()!==session)return;
    cached={token:session,me};users.forEach((whose,show)=>{if(whose===session)show(now)});
  },()=>{/* One that failed: what was read before still stands. */});
}

// forgetMe makes the next page read the account again.
export function forgetMe(){asked++;cached=null}

export function useMe(){
  const [me,setMe]=useState<Me|null|undefined>(undefined);
  useEffect(()=>{
    const session=token();
    if(!cached||cached.token!==session){asked++;cached={token:session,me:api<Me>("/me")}}
    const mine=cached;let newer=false; // or this component is gone
    // What an account shows would be asked for as whoever is signed in by then.
    const wanted=()=>!newer&&token()===session;
    mine.me.then(now=>{if(wanted())setMe(now)}).catch(()=>{if(cached===mine)cached=null;if(wanted())setMe(null)});
    const show=(now:Me)=>{newer=true;setMe(now)};
    if(!users.size)window.addEventListener("focus",refresh);
    users.set(show,session);
    return ()=>{newer=true;users.delete(show);if(!users.size)window.removeEventListener("focus",refresh)};
  },[]);
  return me;
}
