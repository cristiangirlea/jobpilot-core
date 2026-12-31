"use client";

import {useEffect,useRef,useState} from "react";
import {api,changed,readAnswer,token} from "@/lib/api";
import {CVDocument,CVImportResult} from "@/lib/types";
import {MemberDraftsNote} from "@/components/MemberDrafts";
import {Shell} from "@/components/Shell";
import {useMe} from "@/components/useMe";
import {CVImport} from "@/components/CVImport";
import {TailoredPreview} from "@/components/TailoredPreview";
import {CVChanges} from "@/components/CVChanges";
import {ApprovalChip,Empty,ErrorMessage,Header,Notice} from "@/components/UI";

const API=process.env.NEXT_PUBLIC_API_URL||"http://localhost:8080/api";

const documentID=/^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

// What a CV is called where it could be mistaken for another one.
const fullName=(item:CVDocument)=>item.label&&item.label!==item.filename?`${item.label} (${item.filename})`:item.filename;

export default function CVPage(){
  const [items,setItems]=useState<CVDocument[]>([]);
  const [open,setOpen]=useState<CVDocument|null>(null);
  const [error,setError]=useState("");
  const [notice,setNotice]=useState("");
  const [busy,setBusy]=useState(false);
  // The CV a link asked for in full, and whether the user has chosen another since.
  const [linked,setLinked]=useState<CVDocument|null>(null);
  const picked=useRef(false);
  // The CV being deleted: the state for the page, the ref for a second click before it has rendered.
  const [deleting,setDeleting]=useState("");
  const deleteSent=useRef(false);
  // Deleted here, so an answer sent before that must not open it again.
  const gone=useRef(new Set<string>());
  const file=useRef<HTMLInputElement>(null);
  const me=useMe();

  // null when the list could not be read, which is not an empty list.
  const load=async()=>{try{const list=await api<CVDocument[]>("/cv");setItems(list);return list}catch(e){setError((e as Error).message);return null}};
  // /cv?open=<id> opens that document, so the outbox can link to the CV an
  // application carries and a notification to the one that waits. The list
  // holds the first 100 only, so one that is not in it is asked for by its id.
  // The parameter is dropped once used, so a reload stays on what the user
  // picked since.
  useEffect(()=>{
    const link=window.location.href,wanted=new URLSearchParams(window.location.search).get("open")?.toLowerCase();
    // The user may leave, or follow another link, while this one is asked for.
    let current=true;
    const left=()=>!current||window.location.href!==link;
    load().then(async list=>{
      if(!wanted||!list||left())return;
      const listed=list.find(item=>item.id===wanted);
      let found=listed,problem="That CV no longer exists.",answered=true;
      if(!listed&&documentID.test(wanted))try{found=await api<CVDocument>(`/cv/${wanted}`)}
      catch(e){if((e as {status?:number}).status!==404){problem=(e as Error).message;answered=false}}
      if(left())return;
      if(answered)window.history.replaceState(null,"",window.location.pathname);
      if(picked.current||gone.current.has(wanted))return;
      if(!found)return setError(problem);
      if(!listed)setLinked(found);
      setOpen(found);
    });
    return ()=>{current=false};
  },[]);
  const pick=(item:CVDocument)=>{picked.current=true;setLinked(null);setOpen(item)};

  // Upload goes through fetch directly: the shared client sends JSON, and this
  // is multipart.
  const upload=async(chosen:File)=>{
    setBusy(true);setError("");setNotice("");
    try{
      const body=new FormData();body.append("file",chosen);
      const response=await fetch(`${API}/cv`,{method:"POST",body,headers:{Authorization:`Bearer ${token()}`}});
      const data=await readAnswer(response,"Upload failed");changed();
      setNotice(`Read ${data.filename}. Review the parse below, then import and approve it.`);
      await load();pick(data);
    }catch(e){setError((e as Error).message)}finally{setBusy(false);if(file.current)file.current.value=""}
  };

  const approve=async(item:CVDocument,approved:boolean)=>{
    setBusy(true);setError("");
    try{
      const updated=await api<CVDocument>(`/cv/${item.id}/approve`,{method:"POST",body:JSON.stringify({approved})});
      setNotice(approved?"Approved. This CV can now be attached to applications.":"Approval withdrawn.");
      setOpen(updated);await load();
    }catch(e){setError((e as Error).message)}finally{setBusy(false)}
  };

  const imported=(result:CVImportResult)=>{
    const count=(n:number,one:string,verb:string)=>n?[`${verb} ${n} ${one}${n===1?"":"s"}`]:[];
    const done=[...count(result.imported_fields.length,"field","wrote"),...count(result.added_experiences,"role","added"),...count(result.updated_experiences,"role","changed"),
      ...count(result.added_skills,"skill","added"),...count(result.updated_skills,"skill","changed")].join(", ");
    const employers=new Set(result.excluded_employers).size;
    setNotice(`Imported into your profile: ${done}.${employers?` ${employers} ${employers===1?"employer is":"employers are"} now excluded from matches.`:""}`);
  };

  const remove=async(item:CVDocument)=>{
    if(deleteSent.current||!confirm(`Delete ${fullName(item)}? This cannot be undone.`))return;
    deleteSent.current=true;setDeleting(item.id);setBusy(true);setError("");setNotice("");
    try{
      await api(`/cv/${item.id}`,{method:"DELETE"});gone.current.add(item.id);
      setNotice(`Deleted ${fullName(item)}.`);
      setItems(list=>list.filter(kept=>kept.id!==item.id));setOpen(shown=>shown?.id===item.id?null:shown);
      await load();
    }catch(e){setError((e as Error).message)}finally{deleteSent.current=false;setDeleting("");setBusy(false)}
  };

  return <Shell>
    <Header eyebrow="Documents" title="CV" description="Upload your CV, check what was read out of it, then import it into your profile and approve it for sending. Nothing is sent until you approve."
      action={<div><input ref={file} type="file" accept=".pdf,.docx,.md,.txt" className="hidden" onChange={e=>{const chosen=e.target.files?.[0];if(chosen)upload(chosen)}}/>
        <button className="btn-primary" disabled={busy} onClick={()=>file.current?.click()}>{busy?"Working…":"Upload a CV"}</button></div>}/>
    <p className="muted mb-4 text-xs">Please leave out special-category data, such as health or religion, and your photo and birth date.</p>
    <ErrorMessage message={error}/><Notice message={notice}/><MemberDraftsNote me={me}/>

    {items.length===0&&!open
      ? <Empty title="No CV yet" body="Upload a PDF, DOCX, Markdown or text CV. It is parsed on this machine, and nothing is written to your profile until you say so."/>
      : <div className="grid grid-cols-1 gap-4 lg:grid-cols-[340px_1fr]">
          <div className="space-y-2">
            {items.map(item=>
              <div key={item.id} className={`card flex items-start gap-3 !p-0 ${open?.id===item.id?"ring-2 ring-moss":""}`}>
                <button key={item.id} onClick={()=>pick(item)} className="flex min-w-0 flex-1 items-start justify-between gap-2 rounded-xl py-3 pl-4 text-left">
                  <div className="min-w-0">
                    <p className="truncate text-sm font-semibold"><span className="sr-only">Open </span>{item.label||item.filename}</p>
                    <p className="muted mt-0.5 text-xs">{item.kind==="tailored"?"Tailored":"Base"} · {item.format.toUpperCase()} · {Math.round(item.size_bytes/1024)} KB</p>
                  </div>
                  <ApprovalChip approved={item.approved}/>
                </button>
                <button aria-label={`${deleting===item.id?"Deleting":"Delete"} ${fullName(item)}`} disabled={busy} onClick={()=>remove(item)}
                  className="my-2 mr-3 shrink-0 rounded-lg px-2 py-1 text-xs font-semibold text-red-700 hover:bg-red-50 disabled:opacity-50">{deleting===item.id?"Deleting…":"Delete"}</button>
              </div>)}
          </div>
          {open&&<CVDetail key={open.id} item={open} known={linked} busy={busy} onApprove={approve} onImported={imported} onDelete={remove}/>}
        </div>}
  </Shell>;
}

function CVDetail({item,known=null,busy,onApprove,onImported,onDelete}:{item:CVDocument;known?:CVDocument|null;busy:boolean;
  onApprove:(item:CVDocument,approved:boolean)=>void;onImported:(result:CVImportResult)=>void;onDelete:(item:CVDocument)=>void}){
  const [full,setFull]=useState<CVDocument|null>(null);
  const [error,setError]=useState("");
  const [importing,setImporting]=useState(false);
  // A tailored CV opens on its preview; a base CV on what was read from it.
  const [tab,setTab]=useState<"preview"|"changes"|"parsed"|"text">(item.kind==="tailored"?"preview":"parsed");
  useEffect(()=>{
    // A slower answer for the document open before must not land on this one.
    let current=true;
    setFull(known);setError("");setTab(item.kind==="tailored"?"preview":"parsed");
    if(known)return;
    api<CVDocument>(`/cv/${item.id}`).then(doc=>{if(current)setFull(doc)}).catch(e=>{if(current)setError((e as Error).message)});
    return ()=>{current=false};
  },[item.id,item.kind,known]);
  const parsed=full?.parsed;
  const tailored=parsed?.tailored;
  // A tailored CV made before previews existed has only its text to show.
  const legacyTailored=item.kind==="tailored"&&!!full&&!tailored;
  const tabs:readonly ("preview"|"changes"|"parsed"|"text")[]=tailored?(full?.changes?["preview","changes","text"]:["preview","text"]):item.kind==="tailored"?["text"]:["parsed","text"];
  const shown=tabs.includes(tab)?tab:tabs[0];
  const tabLabel={preview:"Preview",changes:"What changed",parsed:"What was read",text:"Extracted text"};

  return <div className="card">
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div><h2 className="text-lg font-semibold">{item.filename}</h2>
        <p className="muted text-xs">{item.kind==="tailored"?`Tailored for ${item.role_family||"a role"}`:"Base CV"}
          {item.approved_at&&` · approved ${new Date(item.approved_at).toLocaleDateString()}`}</p></div>
      <div className="flex flex-wrap gap-2">
        <a className="btn-secondary !py-2" href={`${API}/cv/${item.id}/file`} target="_blank" rel="noreferrer"
          onClick={e=>{e.preventDefault();downloadCV(item)}}>Download</a>
        {item.kind==="base"&&<button className="btn-secondary !py-2" disabled={busy||importing} onClick={()=>setImporting(true)}>Import into profile</button>}
        <button className={item.approved?"btn-secondary !py-2":"btn-primary !py-2"} disabled={busy||!item.approved&&!full}
          onClick={()=>onApprove(item,!item.approved)}>{item.approved?"Withdraw approval":"Approve for sending"}</button>
        <button className="btn-secondary !py-2 !text-red-700" disabled={busy} onClick={()=>onDelete(item)}>Delete</button>
      </div>
    </div>

    {importing&&<CVImport key={item.id} id={item.id} onCancel={()=>setImporting(false)} onDone={result=>{setImporting(false);onImported(result)}}/>}
    {error?<div className="mt-6"><ErrorMessage message={error}/></div>:!full&&<p className="muted mt-6 text-sm">Loading…</p>}
    {!!parsed?.blockers?.length&&
      <div className="mt-5 rounded-xl bg-red-50 px-4 py-3 text-red-800">
        <p className="text-sm font-semibold">PDF findings blocking approval</p>
        <ul className="mt-1 space-y-0.5 text-sm">{parsed.blockers.map(blocker=><li key={blocker}>· {blocker}</li>)}</ul>
      </div>}
    {!!full?.changes?.blockers.length&&
      <div className="mt-5 rounded-xl bg-red-50 px-4 py-3 text-red-800">
        <p className="text-sm font-semibold">Statements blocking approval</p>
        <ul className="mt-1 space-y-0.5 text-sm [overflow-wrap:anywhere]">{full.changes.blockers.map((blocker,i)=><li key={i}>· {blocker}</li>)}</ul>
        <p className="mt-2 text-sm">Correct your profile, or upload a corrected CV, then prepare the application again.</p>
      </div>}
    {!!parsed?.text_layer?.keywords?.length&&
      <div className="mt-5 rounded-xl bg-black/[0.03] px-4 py-3">
        <p className="text-sm font-semibold">Posting keywords in the PDF</p>
        <ul className="mt-1 space-y-1 text-sm">{parsed.text_layer.keywords.map(keyword=>
          <li key={keyword.technology}><span className="font-medium">{keyword.technology}</span> · {keyword.status.replaceAll("_"," ")}
            {keyword.status==="gap"&&" — No stored fact supports this term; do not add it."}
            {keyword.status==="missing"&&" — Supported by stored facts but absent from the PDF."}
            {keyword.status==="unsupported_present"&&" — This term appears in the PDF but no stored fact supports it; review the summary."}
          </li>)}</ul>
      </div>}
    {parsed&&!tailored&&parsed.warnings?.length>0&&
      <div className="mt-5 rounded-xl bg-amber-50 px-4 py-3">
        <p className="text-sm font-semibold text-amber-900">Check these before importing</p>
        <ul className="mt-1 space-y-0.5 text-sm text-amber-800">{parsed.warnings.map(w=><li key={w}>· {w}</li>)}</ul>
      </div>}

    {legacyTailored&&<p className="mt-5 rounded-xl bg-black/[0.03] px-4 py-3 text-sm text-ink/70">
      This CV was made before previews existed. {item.approved
        ?"An application keeps a CV you approved, so withdraw the approval first, then prepare the application again to get a fresh one you can preview."
        :"Prepare the application again to get a fresh one you can preview."}</p>}
    {full&&<>
      <div className="mt-5 flex gap-2">
        {tabs.map(name=>
          <button key={name} className={`rounded-lg px-3 py-1.5 text-xs font-semibold ${shown===name?"bg-ink text-white":"bg-black/5"}`}
            onClick={()=>setTab(name)}>{tabLabel[name]}</button>)}
      </div>
      {shown==="preview"&&tailored
        ? <TailoredPreview cv={tailored}/>
        : shown==="changes"&&full.changes
        ? <CVChanges changes={full.changes}/>
        : shown==="text"
        ? <pre className="mt-4 max-h-[30rem] overflow-auto whitespace-pre-wrap rounded-xl bg-black/[0.03] p-4 text-xs leading-relaxed">{full.extracted_text||"(no text)"}</pre>
        : parsed&&<div className="mt-4 space-y-5">
            <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-2">
              {([["Name",parsed.name],["Title",parsed.current_title],["Email",parsed.email],["Phone",parsed.phone],
                 ["Location",parsed.location],["Years",parsed.years_experience?String(parsed.years_experience):""],
                 ["LinkedIn",parsed.linkedin],["GitHub",parsed.github]] as [string,string][])
                .map(([label,value])=><div key={label}>
                  <dt className="text-[11px] font-bold uppercase tracking-wide text-ink/40">{label}</dt>
                  <dd className={`truncate text-sm ${value?"":"text-ink/30"}`}>{value||"not found"}</dd></div>)}
            </dl>
            {parsed.summary&&<div><p className="text-[11px] font-bold uppercase tracking-wide text-ink/40">Summary</p>
              <p className="mt-1 text-sm leading-relaxed">{parsed.summary}</p></div>}
            {parsed.skills?.length>0&&<div>
              <p className="text-[11px] font-bold uppercase tracking-wide text-ink/40">Skills ({parsed.skills.length})</p>
              <div className="mt-1.5 flex flex-wrap gap-1.5">{parsed.skills.map(skill=>
                <span key={skill.name} className="rounded-lg bg-sage px-2 py-0.5 text-xs font-semibold text-moss">
                  {skill.name}{skill.years?` ${skill.years}y`:""}</span>)}</div></div>}
            {parsed.experiences?.length>0&&<div>
              <p className="text-[11px] font-bold uppercase tracking-wide text-ink/40">Experience ({parsed.experiences.length})</p>
              <div className="mt-1.5 space-y-1">{parsed.experiences.map((role,index)=>
                <div key={index} className="flex flex-wrap items-baseline justify-between gap-2 border-b border-black/5 py-1 last:border-0">
                  <span className="text-sm font-medium">{role.title}</span>
                  <span className="muted text-xs">{role.company||<em className="text-amber-700">employer not found</em>}
                    {" · "}{role.start_date}{role.current?" – present":role.end_date?` – ${role.end_date}`:""}</span>
                </div>)}</div></div>}
            {parsed.education?.length>0&&<div>
              <p className="text-[11px] font-bold uppercase tracking-wide text-ink/40">Education</p>
              <p className="mt-1 text-sm">{parsed.education.join(" · ")}</p></div>}
          </div>}
    </>}
  </div>;
}

// Downloading needs the bearer token, so the file is fetched and handed to the
// browser as a blob rather than linked to directly.
async function downloadCV(item:CVDocument){
  const response=await fetch(`${API}/cv/${item.id}/file`,{headers:{Authorization:`Bearer ${token()}`}});
  if(!response.ok)return;
  const blob=await response.blob();
  const url=URL.createObjectURL(blob);
  const link=document.createElement("a");
  link.href=url;link.download=item.filename||"cv.pdf";link.click();
  URL.revokeObjectURL(url);
}
