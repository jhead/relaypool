// Inline this script with the page's per-response CSP nonce. All report values
// enter the document through textContent or DOM properties.
export const client = String.raw`
"use strict";
const byId = id => document.getElementById(id);
const filterBar = byId("filterBar");
const search = byId("search");
const traceDialog = byId("detail");
const dimensions = ["device","model","pool","resource"];
const statuses = {success:"Success",error:"Error",cancelled:"Cancelled"};
const number = n => n == null ? "—" : n.toLocaleString();
const time = ms => ms == null ? "—" : ms >= 1000 ? (ms/1000).toFixed(2)+" s" : number(ms)+" ms";
const money = value => value == null ? "—" : value > 0 && value < .0001 ? "<$0.0001" : "$"+value.toLocaleString("en-US",{minimumFractionDigits:2,maximumFractionDigits:4});
const tokens = event => event.input_tokens == null && event.output_tokens == null ? "—" : number((event.input_tokens||0)+(event.output_tokens||0));
let hours=24, data, pending, lastUpdate=0, timer;
let cursors=[""];
function el(tag, text, className) {
  const item=document.createElement(tag);
  if (text!=null) item.textContent=text;
  if (className) item.className=className;
  return item;
}
function statusLabel(status) {
  return el("span",statuses[status],"badge "+status);
}
function showMessage(message) {
  byId("notice").hidden=!message;
  byId("notice").textContent=message;
}
function metric(id,value,description) {
  byId(id).textContent=value;
  byId(id+"Info").textContent=description;
}
function summary(s) {
  const total=s.requests;
  metric("requests",number(total),number(s.succeeded)+" successful · "+number(s.fallback_requests)+" retried");
  metric("rate",total ? (s.succeeded*100/total).toFixed(1)+"%" : "—",number(s.failed)+" failed · "+number(s.cancelled)+" cancelled");
  metric("speed",time(s.latency_p50_ms),"p95 "+time(s.latency_p95_ms));
  metric("tokens",s.usage_samples ? number(s.input_tokens+s.output_tokens) : "—",
    s.usage_samples ? (s.input_samples ? number(s.input_tokens) : "—")+" in · "+(s.output_samples ? number(s.output_tokens) : "—")+" out" : "No usage reported");
  const quality=byId("quality");
  quality.replaceChildren();
  const speed=s.output_tokens_per_second;
  for (const [key,value] of [["First token p50",time(s.ttft_p50_ms)],["Generation",speed==null?"—":speed.toFixed(1)+" tok/s"],
    ["Busy skips",number(s.busy_skips)],["Reported cost",money(s.cost_samples?s.cost_usd:null)]]) {
    const item=el("span",key);
    item.append(el("b",value));
    quality.append(item);
  }
}
function chart(series) {
  const plot=byId("plot");
  plot.replaceChildren();
  const peak=Math.max(...series.map(p=>p.requests),4);
  const scale=10**Math.floor(Math.log10(peak/4));
  const step=Math.ceil(peak/(4*scale))*scale;
  const labels=new Intl.DateTimeFormat(undefined,hours>24 ? {month:"short",day:"numeric"} : {hour:"2-digit",minute:"2-digit",hourCycle:"h23"});
  for (let i=0;i<=4;i++) {
    const grid=el("div",null,"gridline");
    grid.style.bottom=(i*25)+"%";
    grid.append(el("span",number(i*step)));
    plot.append(grid);
  }
  series.forEach((point,i)=>{
    const slot=el("div",null,"slot "+(i<6?"early":i>17?"late":""));
    const stack=el("div",null,"stack");
    const start=new Date(point.start);
    const counts={success:point.requests-point.failed-point.cancelled,error:point.failed,cancelled:point.cancelled};
    const info=[start.toLocaleString(undefined,{month:"short",day:"numeric",hour:"numeric",minute:"2-digit",second:"2-digit"})];
    stack.style.height=point.requests ? "max(3px,"+(100*point.requests/(4*step))+"%)" : "0";
    for (const [key,value] of Object.entries(counts)) {
      info.push(statuses[key]+"   "+number(value));
      if (value) {
        const block=el("div",null,key);
        block.style.flexGrow=value;
        stack.append(block);
      }
    }
    info.push("Output tokens   "+number(point.output_tokens));
    slot.tabIndex=0;
    slot.setAttribute("role","img");
    slot.setAttribute("aria-label",info.join(", "));
    slot.append(stack,el("span",info.join("\n"),"tip"));
    if (i%6===0) slot.append(el("span",labels.format(start),"tick"));
    plot.append(slot);
  });
  const end=el("span",labels.format(new Date(data.end)),"tick");
  end.style.left="100%";
  plot.append(end);
}
function showGroups() {
  const list=byId("groups");
  const dimension=byId("dimension").value;
  const entries=data["by_"+dimension];
  list.replaceChildren();
  if (!entries.length) list.append(el("p","No matching requests"));
  for (const entry of entries) {
    const button=el("button",null,"group");
    const name=groupName(entry,entries);
    const heading=el("div",null,"groupTitle");
    const percent=entry.requests/data.summary.requests*100;
    heading.append(el("span",name),el("span",number(entry.requests)+" · "+percent.toFixed(1)+"%"));
    const track=el("div",null,"track");
    const fill=el("div",null,"fill");
    fill.style.width=percent+"%";
    track.append(fill);
    button.append(heading,track);
    button.title="Filter by "+name+" · "+entry.failed+" failed · p95 "+time(entry.latency_p95_ms);
    button.onclick=()=>{
      const select=filterBar.elements[dimension];
      const key=entry.id||entry.name;
      select.value=select.value===key?"":key;
      expand(true);
      reload();
    };
    list.append(button);
  }
}
function groupName(entry,entries) {
  if (entry.id && entries.some(other=>other.name===entry.name && other.id!==entry.id)) return entry.name+" · "+entry.id.slice(0,6);
  return entry.name;
}
function details(event) {
  const box=byId("trace");
  const list=el("dl");
  const fields=[
    ["Request ID",event.id],["Started",new Date(event.started_at).toLocaleString()],["Device",event.device_name],["Device ID",event.device_id],
    ["Model",event.model],["Resource",event.resource],["Pool",event.pool],["HTTP status",event.http_status],
    ["Duration",time(event.duration_ms)],["First token",time(event.ttft_ms)],
    ["Input tokens",number(event.input_tokens)],["Output tokens",number(event.output_tokens)],["Reported cost",money(event.cost_usd)]
  ];
  for (const [label,value] of fields) list.append(el("dt",label),el("dd",value||"—"));
  box.replaceChildren(statusLabel(event.status),list,el("h2","Routing attempts · "+event.attempts.length));
  for (const attempt of event.attempts) {
    const item=el("div",null,"attempt");
    item.append(el("strong",attempt.resource||"Unassigned"),el("p",attempt.model||"—"),
      el("p",[attempt.reason,attempt.status?"HTTP "+attempt.status:"",time(attempt.duration_ms)].filter(Boolean).join(" · "),"muted"));
    box.append(item);
  }
  traceDialog.showModal();
}
function renderRows() {
  const rows=byId("rows");
  rows.replaceChildren();
  for (const event of data.recent) {
    const row=el("tr");
    const started=new Date(event.started_at);
    const clock=started.toLocaleTimeString(undefined,{hourCycle:"h23"});
    const timestamp=el("td",started.toDateString()===new Date().toDateString()?clock:started.toLocaleDateString(undefined,{month:"short",day:"numeric"})+" "+clock);
    timestamp.title=started.toLocaleString();
    const model=el("td");
    const button=el("button",event.model||"Unassigned","clip");
    button.title=event.model||"Request details";
    model.append(button);
    row.append(timestamp,model);
    for (const value of [event.device_name,event.resource,event.pool]) {
      const cell=el("td",value||"—","clip");
      cell.title=value;
      row.append(cell);
    }
    const state=el("td");
    state.append(statusLabel(event.status));
    row.append(state,el("td",time(event.duration_ms)),el("td",tokens(event)),el("td","›"));
    row.onclick=()=>details(event);
    rows.append(row);
  }
  byId("empty").hidden=!!data.recent.length;
  byId("empty").textContent=filtered() ? "No requests match these filters." : "No shared requests in this period. Enable Share request metrics with team on the devices sending requests.";
  byId("count").textContent="Page "+cursors.length+" · "+data.recent.length+" requests shown";
  byId("next").disabled=!data.next;
  byId("prev").disabled=cursors.length<=1;
}
function filtered() {
  return [...new FormData(filterBar).values()].filter(Boolean).length+Number(!!search.elements.q.value.trim());
}
function render() {
  byId("team").textContent=data.team;
  const latest=cursors.length===1;
  byId("updated").classList.toggle("live",latest);
  byId("updated").textContent=(latest?"Updated ":"Snapshot at ")+new Date(data.end).toLocaleTimeString();
  for (const key of dimensions) {
    const select=filterBar.elements[key];
    const selected=select.value;
    const entries=data["by_"+key];
    if (!filtered()) select.length=1;
    const existing=new Set([...select.options].map(o=>o.value));
    for (const entry of entries) {
      const value=entry.id||entry.name;
      if (!existing.has(value)) select.add(new Option(groupName(entry,entries),value));
    }
    select.value=selected;
  }
  showMessage(data.truncated?"Summary covers the newest 10,000 matches. Older requests remain in the log.":"");
  summary(data.summary);
  chart(data.series);
  showGroups();
  renderRows();
}
function expand(open) {
  filterBar.hidden=!open;
  byId("filters").setAttribute("aria-expanded",String(open));
}
async function reload(pages=[""]) {
  clearTimeout(timer);
  pending?.abort();
  const controller=new AbortController();
  pending=controller;
  const params=new URLSearchParams(new FormData(filterBar));
  params.set("hours",hours);
  const q=search.elements.q.value.trim();
  if (q) params.set("q",q);
  if (pages.length>1) {
    params.set("end",data.end);
    params.set("before",pages.at(-1));
  }
  byId("filters").querySelector("span").textContent=filtered()?"Filters ("+filtered()+")":"Filters";
  byId("refresh").disabled=true;
  byId("prev").disabled=true;
  byId("next").disabled=true;
  try {
    const response=await fetch("/dashboard/report?"+params,{signal:controller.signal,cache:"no-store"});
    if (response.status===401) {location.replace("/dashboard/signed-out");return}
    if (!response.ok) throw Error("Report unavailable");
    const report=await response.json();
    if (controller.signal.aborted) return;
    data=report;
    cursors=pages;
    render();
    lastUpdate=Date.now();
  } catch (err) {
    if (controller.signal.aborted) return;
    showMessage(data?"Refresh failed. Showing the last successful report.":"Team analytics is unavailable. Use Refresh to try again.");
    if (!data) byId("updated").textContent="Report unavailable";
    byId("prev").disabled=cursors.length<=1;
    byId("next").disabled=!data?.next;
  } finally {
    if (pending===controller) {
      byId("refresh").disabled=false;
      pending=null;
    }
  }
}
byId("range").onclick=e=>{
  if (!e.target.dataset.hours) return;
  hours=Number(e.target.dataset.hours);
  for (const button of byId("range").children) button.setAttribute("aria-pressed",String(button===e.target));
  reload();
};
byId("close").onclick=()=>traceDialog.close();
byId("filters").onclick=()=>expand(filterBar.hidden);
byId("refresh").onclick=()=>reload();
byId("dimension").onchange=()=>{if (data) showGroups()};
byId("next").onclick=()=>reload([...cursors,data.next]);
byId("prev").onclick=()=>reload(cursors.slice(0,-1));
filterBar.onchange=()=>reload();
filterBar.onreset=()=>{search.reset();queueMicrotask(()=>reload())};
search.onsubmit=e=>{e.preventDefault();reload()};
search.oninput=()=>{clearTimeout(timer);timer=setTimeout(()=>reload(),350)};
window.addEventListener("pageshow",e=>{if (e.persisted) location.reload()});
setInterval(()=>{
  if (!document.hidden && !pending && !traceDialog.open && cursors.length===1 && Date.now()-lastUpdate>=30000) reload();
},5000);
reload();
`;
