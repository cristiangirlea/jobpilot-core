// The connector's default too: jobpilot-mcp asks here when it is given no address.
export const LOCAL_SERVER="http://localhost:8080";
export const API=process.env.NEXT_PUBLIC_API_URL||`${LOCAL_SERVER}/api`;
export function token(){return typeof window!=="undefined"?localStorage.getItem("jobpilot_token"):null}
const unreadable={error:"Unexpected server response"};
// readAnswer is an answer's JSON, or null for one without content. An answer
// that is not JSON is an error even with status 200: it is not from the API,
// but from something in front of it, such as a proxy's own page.
export async function readAnswer(response:Response,failed="Request failed"){
  const data=response.status===204?null:await response.json().catch(()=>unreadable);
  if(!response.ok||data===unreadable)throw Object.assign(new Error(data?.error||`${failed} (${response.status})`),{code:data?.code,status:data===unreadable?undefined:response.status});
  return data;
}
// changed announces a saved change, so the navigation counts again what waits.
// The client calls it for every request but a read.
export const CHANGED="jobpilot:changed";
export function changed(){if(typeof window!=="undefined")window.dispatchEvent(new Event(CHANGED))}
async function request(path:string,options:RequestInit={}){
  const headers=new Headers(options.headers);headers.set("Content-Type","application/json");const t=token();if(t)headers.set("Authorization",`Bearer ${t}`);
  const response=await fetch(`${API}${path}`,{...options,headers,cache:"no-store"});
  if(response.status===401&&typeof window!=="undefined"&&!path.startsWith("/auth/")){
    // Another tab may have signed in since: that session is not the refused one.
    if(token()===t){
      localStorage.removeItem("jobpilot_token");
      // eslint-disable-next-line @next/next/no-location-assign-relative-destination -- outside React there is no router, and a full load drops the expired session's state
      window.location.href="/login";
    }
    throw new Error("Session expired");
  }
  return response;
}
async function send(path:string,options:RequestInit={}){
  const response=await request(path,options);
  const data=await readAnswer(response);
  if((options.method||"GET")!=="GET")changed();
  return {data,response};
}
// apiAs asks as the account a page shows, or not at all: another tab may have
// signed in as someone else, also while the answer was on its way.
export async function apiAs<T>(session:string|null,path:string,options?:RequestInit){
  const same=()=>{if(token()!==session)throw new Error("This page shows an account that is no longer signed in here. Reload it.")};
  same();const answer=await api<T>(path,options);same();
  return answer;
}
// notRescored is true for the API's answer when a change was saved but the
// matches could not be re-scored: its message then says all there is to say.
export const notRescored=(e:unknown)=>e instanceof Error&&(e as Error&{code?:string}).code==="not_rescored";
export async function api<T>(path:string,options:RequestInit={}):Promise<T>{return (await send(path,options)).data as T}
// apiFile reads a JSON answer as a file to save. A connection that ends early
// fails the reading, so half a file is an error and never saved.
export async function apiFile(path:string):Promise<Blob>{
  const response=await request(path);
  if(!response.ok||!(response.headers.get("Content-Type")||"").startsWith("application/json")){await readAnswer(response,"Download failed");throw new Error(unreadable.error)}
  return response.blob().catch(()=>{throw new Error("The download was cut off, so nothing was saved. Try again.")});
}
// apiPage reads one page of a list and the count the API reports for the
// whole list in X-Total-Count; without the header, the page is the list.
export async function apiPage<T>(path:string):Promise<{items:T[];total:number}>{
  const {data,response}=await send(path);const items=(data||[]) as T[];const header=response.headers.get("X-Total-Count");
  return {items,total:header!==null&&Number.isFinite(Number(header))?Number(header):items.length};
}
// jobHref is a job page's address: its readable slug, or its id until it has one.
export const jobHref=(job:{id:string;slug?:string})=>`/jobs/${job.slug||job.id}`;
export function hostOf(link:string){try{return new URL(link).hostname.replace(/^www\./,"")}catch{return link}}
export const split=(value:string)=>value.split(",").map(x=>x.trim()).filter(Boolean);
export const join=(value:string[]|undefined)=>(value||[]).join(", ");

