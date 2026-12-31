// ListFilter searches a list and narrows it to one status. Each status is
// counted by itself: a prepared application is not a sent one.
export function ListFilter({q,status,counts,onQ,onStatus}:{q:string;status:string;counts:{value:string;label:string;count:number}[];onQ:(q:string)=>void;onStatus:(status:string)=>void}){
  return <div className="mb-4 space-y-2">
    <input type="search" aria-label="Search by job or company" placeholder="Search by job or company" value={q} onChange={e=>onQ(e.target.value)}/>
    <div className="flex flex-wrap gap-2" role="group" aria-label="Status">
      {counts.map(x=><button key={x.value} type="button" aria-pressed={status===x.value} onClick={()=>onStatus(x.value)}
        className={`rounded-lg px-3 py-1.5 text-xs font-semibold ${status===x.value?"bg-ink text-white":"bg-black/5"}`}>{x.label} ({x.count})</button>)}
    </div>
  </div>;
}
