// A working copy of the app's home page for the website: the same look, made-up work, nothing is sent.
const MARK=(ink,dot="#339cff")=>`<path d="M25.9 9h11.4l11.8 26.2H37l-5.6-12.4-14.3 32.7H5.2Z" fill="${ink}" stroke="${ink}" stroke-width="1.6" stroke-linejoin="round"/><circle cx="52" cy="48.7" r="7.6" fill="${dot}"/>`;
const IC={home:"M2 7l6-5 6 5v7H2zM6.5 14v-4h3v4",item:"M3 1.5h7l3 3v10H3zM5.5 9l2 2 3.3-3.6",proj:"M1.5 3.5h4.3l1.6 2h7.1v8h-13z",know:"M4.5 1.8h9v10.4h-9zM2.3 4v10.3h9M7 5h4M7 7.6h4",dev:"M1.5 2.5h13v8.6h-13zM5.5 14h5M8 11v3",find:"M7 2.2a4.8 4.8 0 110 9.6 4.8 4.8 0 010-9.6zM10.6 10.6L14 14",up:"M8 13.5V3M3.5 7.2L8 2.7l4.5 4.5"};
const ic=n=>`<svg viewBox="0 0 16 16"><path d="${IC[n]}"/></svg>`;
const askHtml=(a,L)=>`<h4>${a.q}</h4>`+a.o.map((b,i)=>`<button type="button" class="b" data-i="${i}"><b>${b[0]}${i?"":`<small>${L.best}</small>`}</b><p>${b[1]}</p></button>`).join("");
function Win(el,o={}){const L=o.words;
  el.innerHTML=`<div class="w ${o.dark?"dark":""} ${o.phone?"ph":""} ${o.top?"tf":""}"><div class="s"><div class="nm"><svg viewBox="0 0 64 64"><rect width="64" height="64" fill="#10151e"/><g transform="translate(8.3 8.3) scale(.74)">${MARK("#fff")}</g></svg>Alex</div><div class="q">${ic("find")}${L.find}<i>⌘K</i></div>
  <div class="n on">${ic("home")}${L.home}</div><div class="n">${ic("item")}${L.item}<b data-n></b></div><div class="n">${ic("proj")}${L.proj}</div><div class="n">${ic("know")}${L.know}</div><div class="n">${ic("dev")}${L.dev}</div><div class="h">${L.chats} <span data-c></span></div><div data-side></div><div class="ft"><i class="d ok"></i><span data-foot>${L.online}</span></div></div>
  <div class="m"><div class="hd">${L.home}<i data-hd></i></div><div class="f"></div><form class="in"><input class="tx" placeholder="${L.ask}" aria-label="${L.ask}"><div class="r"><span>${L.auto}</span><span>${L.nodir}</span><b>${L.tier}</b><button class="snd" aria-label="${L.send}">${ic("up")}</button></div></form></div>
  <div class="p"><div class="hd">${L.yours}<i>${L.all}</i></div><div data-right></div></div></div>`;
  const w=el.firstElementChild,$=s=>w.querySelector(s);
  const fit=()=>{const k=el.clientWidth/(o.phone?390:1280),H=o.h||(o.phone?620:800);w.style.height=H+"px";w.style.transform=`scale(${k})`;el.style.height=H*k+"px"};/* also when the style sheet comes after the script, as it may in Safari */new ResizeObserver(()=>requestAnimationFrame(fit)).observe(el);fit();
  const sync=(box,items,make)=>{const old=new Map([...box.children].map(e=>[e.dataset.k,e]));items.forEach((it,i)=>{const h=make(it);let e=old.get(it.k);if(!e||e._tag!==h.cls){const n=document.createElement("div");n.dataset.k=it.k;n.className=h.cls+" new";n._tag=h.cls;if(e)e.replaceWith(n);e=n}if(e._h!==h.html){e.innerHTML=h.html;e._h=h.html}old.delete(it.k);if(box.children[i]!==e)box.insertBefore(e,box.children[i]||null);if(h.css)e.style.cssText=h.css});old.forEach(e=>e.remove())};
  const d=s=>`<i class="d ${s||"nil"}"></i>`;
  const api={w,el,input:$(".tx"),form:$(".in"),snd:$(".snd"),fit,onpick:null,
   set(s){
    sync($("[data-side]"),s.side.flatMap(g=>[{k:"g"+g.name,g},...g.list.map(t=>({k:g.name+t.name,t}))]),x=>x.g?{cls:"g",html:x.g.name,css:`--gc:${x.g.c}`}:{cls:"t",html:`${d(x.t.s)}<span>${x.t.name}</span><i>${x.t.at||""}</i>`});
    $("[data-c]").textContent=s.side.reduce((a,g)=>a+g.list.length,0);
    sync($(".f"),s.feed.flatMap(m=>m.u?[{k:m.k,h:{cls:"u",html:m.u}},{k:m.k+"b",h:{cls:"by",html:`${m.via||L.web} ${m.at||""} · ${L.in} <b>${m.to}</b>`}}]:m.a?[{k:m.k,h:{cls:"al",html:m.a}}]:[{k:m.k,h:{cls:"c",html:`${d(m.s)}<div><b>${m.t}</b><p>${m.p}</p></div><em>${m.e||""}</em>`}}]).concat(o.phone&&s.ask?[{k:"ask"+s.ask.k,h:{cls:"o",html:askHtml(s.ask,L)}}]:[]),x=>x.h);
    const r=[];if(s.ask)r.push({k:"ak",h:{cls:"k",html:`${d("ask")}${L.waits} 1`}},{k:"ao"+s.ask.k,h:{cls:"o",html:askHtml(s.ask,L)}});
    else r.push({k:"no",h:{cls:"empty",html:L.none}});
    const run=s.feed.filter(m=>m.s=="run"),ok=s.feed.filter(m=>m.s=="ok");
    if(run.length)r.push({k:"rk",h:{cls:"k",html:`${d("run")}${L.doing} ${run.length}`}},...run.map(m=>({k:"r"+m.k,h:{cls:"k",html:`${d("nil")}<b>${m.t}</b><i>${m.w||""}</i>`}})));
    if(ok.length)r.push({k:"dk",h:{cls:"k",html:`${d("ok")}${L.done} ${ok.length}`}},...ok.map(m=>({k:"d"+m.k,h:{cls:"k",html:`${d("nil")}<b>${m.t}</b>`}})));
    sync($("[data-right]"),r,x=>x.h);$("[data-n]").textContent=s.ask?1:"";$("[data-hd]").textContent=s.ask?L.next:"";
   }};
  w.addEventListener("click",e=>{const b=e.target.closest(".b");if(b&&api.onpick){b.classList.add("pick");setTimeout(()=>api.onpick(+b.dataset.i),450)}});
  api.input.addEventListener("input",()=>api.snd.classList.toggle("on",!!api.input.value));
  return api}
