"use strict";
const $=s=>document.querySelector(s), $$=s=>[...document.querySelectorAll(s)];
const screen=$("#screen"), modal=$("#modal");
const token=location.hash.slice(1)||sessionStorage.getItem("gohost-token")||"";
if(location.hash){sessionStorage.setItem("gohost-token",token);history.replaceState(null,"",location.pathname);}
const R={python:["Python","Py","bot.py"],node:["Node.js","JS","index.js"],go:["Go","Go","."],java:["Java","Jv","Main.java"],php:["PHP","PHP","index.php"],rust:["Rust","Rs","app.exe"],cpp:["C++","C++","app.exe"],lua:["Lua","Lua","main.lua"],bun:["Bun","Bun","index.js"],custom:["Команда","EXE",""]};
const labels={running:"Работает",stopped:"Остановлено",failed:"Ошибка",starting:"Запуск",stopping:"Остановка",installing:"Подготовка",waiting:"Автоперезапуск"};
let page="home",project=null,tab="console",folder="",rev=0,logCursor=0,pollBusy=false,toastTimer,config,view,editing=false,fileList=[];
const esc=v=>String(v??"").replace(/[&<>"']/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c]));
const runtimeName=v=>R[v]?.[0]||v;
const runtimeIcon = id => '<span class="runtime-icon"><svg viewBox="0 0 32 32" aria-hidden="true"><use href="/runtimes.svg#'+(Object.hasOwn(R,id)?id:"custom")+'"></use></svg></span>';
const fmt=n=>!Number.isFinite(n)||n<=0?"0 Б":n<1024?Math.round(n)+" Б":n<1048576?(n/1024).toFixed(1)+" КиБ":n<1073741824?(n/1048576).toFixed(1)+" МиБ":(n/1073741824).toFixed(2)+" ГиБ";
const duration=n=>!n?"—":n<60?n+" с":n<3600?Math.floor(n/60)+" мин":Math.floor(n/3600)+" ч "+Math.floor(n%3600/60)+" мин";
const pct=n=>Math.max(0,Math.min(100,n||0));
const status=v=>'<span class="status '+esc(v.state)+'"><i></i>'+esc(labels[v.state]||v.state)+'</span>';
const stopped=v=>["stopped","failed"].includes(v.state);
const button=(text,action,cls="",attrs="")=>'<button class="'+cls+'" data-action="'+action+'" '+attrs+'>'+text+'</button>';
const apiPath=(suffix="")=>"/api/projects/"+encodeURIComponent(project)+(suffix?"/"+suffix:"");
async function api(url,opts={}){
 const headers={"X-GoHost-Token":token,...opts.headers};
 if(opts.json!==undefined){headers["Content-Type"]="application/json";opts.body=JSON.stringify(opts.json);delete opts.json;}
 const r=await fetch(url,{...opts,headers,cache:"no-store"});
 if(!r.ok){let msg="Ошибка "+r.status;try{msg=(await r.json()).error||msg;}catch{}throw Error(msg);}
 return r;
}
async function json(url,opts){return (await api(url,opts)).json();}
function toast(msg,bad=false){const t=$("#toast");t.textContent=msg;t.className=bad?"error":"";t.hidden=false;clearTimeout(toastTimer);toastTimer=setTimeout(()=>t.hidden=true,4800);}
function nav(next){
 if(modal.open)modal.close();rev++;page=next;project=null;config=null;view=null;editing=false;$("#homeNav").classList.toggle("active",next==="home");$("#settingsNav").classList.toggle("active",next==="settings");
 $("#crumb").textContent=next==="home"?"Развёртывания":"Настройки";screen.innerHTML='<div class="empty"><strong>Загрузка…</strong></div>';
 if(next==="home")home();else settings();
}
function metric(label,value,sub,bar,id=""){return '<div class="metric" '+(id?'id="'+id+'"':'')+'><div class="label">'+label+'</div><strong>'+value+'</strong><small>'+sub+'</small>'+(bar===null?'':'<div class="bar"><span style="width:'+pct(bar)+'%"></span></div>')+'</div>'}
async function home(){
 const version=rev;
 try{
  const d=await json("/api/projects");if(version!==rev||page!=="home")return;
  const list=d.projects,active=list.filter(v=>!stopped(v)).length,ram=list.reduce((s,v)=>s+v.ram,0),cpu=list.reduce((s,v)=>s+v.cpu,0),disk=list.reduce((s,v)=>s+v.disk,0);
  if(!$("#homeMetrics"))screen.innerHTML='<section class="panel pool"><div class="panel-head"><h2>Пул ресурсов</h2><span class="muted">Локальный хост</span></div><div class="metric-grid" id="homeMetrics"></div></section><section class="panel"><div class="panel-head"><h2>Развёртывания <span class="count" id="projectCount"></span></h2>'+button("+ Новое развёртывание","new","primary")+'</div><div id="projectTable"></div></section>';
  $("#homeMetrics").innerHTML=metric("Память приложений",fmt(ram),"RAM компьютера: "+fmt(d.hostRam)+" / "+fmt(d.hostTotal),d.hostTotal?ram/d.hostTotal*100:0)+metric("CPU приложений",cpu.toFixed(1)+"%","Доля всех "+d.cores+" логических ядер",cpu)+metric("Хранилище проектов",fmt(disk),"Размер файлов проекта",null)+metric("Развёртывания",active+" / "+list.length,"Активно / всего",list.length?active/list.length*100:0);
  $("#projectCount").textContent=list.length;
  $("#projectTable").innerHTML=list.length?'<div class="table-wrap"><table><thead><tr><th>Название</th><th>Статус</th><th>Время работы</th><th>Память</th><th>CPU</th><th>Хранилище</th><th></th></tr></thead><tbody>'+list.map(v=>'<tr><td><button class="project-name" data-action="open" data-id="'+v.id+'">'+runtimeIcon(v.runtime)+'<span>'+esc(v.name)+'<small>'+esc(runtimeName(v.runtime))+'</small></span></button></td><td>'+status(v)+'</td><td class="num">'+duration(v.uptime)+'</td><td class="num">'+fmt(v.ram)+'</td><td class="num">'+v.cpu.toFixed(1)+'%</td><td class="num">'+fmt(v.disk)+'</td><td>'+button(stopped(v)?"▶":"■",stopped(v)?"quick-start":"quick-stop","small",'data-id="'+v.id+'" title="'+(stopped(v)?"Запустить":"Остановить")+'"')+' '+button("→","open","small ghost",'data-id="'+v.id+'" aria-label="Открыть проект"')+'</td></tr>').join("")+'</tbody></table></div>':'<div class="empty"><span class="empty-symbol">'+runtimeIcon("custom")+'</span><strong>Добавьте первое приложение</strong><p>Выберите среду выполнения и загрузите файлы проекта.</p></div>';
 }catch(e){if(version===rev)toast(e.message,true);}
}
async function settings(){
 const version=rev;try{
 const s=await json("/api/settings");if(version!==rev)return;
 screen.innerHTML='<div class="page-head"><div><h1>Настройки GoHost</h1><p>Параметры локального менеджера.</p></div></div><section class="panel"><div class="panel-head"><h2>Запуск системы</h2></div><form class="panel-body" id="systemForm"><label class="check"><input type="checkbox" name="autoRun" '+(s.autoRun?"checked":"")+(s.windows?"":" disabled")+'><div><strong>Запускать GoHost вместе с Windows</strong><small>'+(s.windows?"При входе в систему приложение запустится в трее без открытия окна.":"Этот параметр доступен на Windows.")+'</small></div></label><div class="form-actions"><button class="primary" '+(s.windows?"":"disabled")+' type="submit">Сохранить</button></div></form></section><section class="panel"><div class="panel-head"><h2>Данные приложения</h2></div><div class="panel-body"><label class="field">Рабочая папка<input readonly value="'+esc(s.dataDir)+'"></label><p class="hint">Файлы, переменные и настройки хранятся на вашем компьютере. Закрытие окна не останавливает приложения; для полного выхода используйте значок GoHost в трее (Windows).</p><div class="alert">Запускайте только доверенные проекты. GoHost не использует контейнеры, и приложения выполняются с вашими правами.</div></div></section>';
 $("#systemForm").onsubmit=async e=>{e.preventDefault();try{await json("/api/settings",{method:"PUT",json:{autoRun:e.target.autoRun.checked}});toast("Настройки сохранены");}catch(err){toast(err.message,true);}};
 }catch(e){toast(e.message,true);}
}
function initConfig(){return {id:"",name:"",runtime:"python",entry:"bot.py",command:"",args:[],env:{},autoStart:false,restart:false};}
function runtimeForm(c){
 return '<div class="runtime-grid">'+Object.entries(R).map(([id,a])=>'<button type="button" class="runtime '+(id===c.runtime?"selected":"")+'" data-runtime="'+id+'">'+runtimeIcon(id)+''+esc(a[0])+'</button>').join("")+'</div><input type="hidden" name="runtime" value="'+esc(c.runtime)+'"><label class="field entry-field" '+(c.runtime==="custom"?"hidden":"")+'>Файл запуска<input name="entry" value="'+esc(c.entry)+'" placeholder="bot.py"><small>Путь относительно папки проекта. Для C++ / Rust укажите скомпилированный файл.</small></label><label class="field command-field" '+(c.runtime==="custom"?"":"hidden")+'>Исполняемый файл или путь<input name="command" value="'+esc(c.command)+'" placeholder="python.exe"></label><label class="field">Аргументы запуска<textarea name="args" rows="2" placeholder="Один аргумент в строке">'+esc(c.args?.join("\n")||"")+'</textarea></label>';
}
function configForm(c,create){
 return '<form id="configForm" class="stack"><label class="field">Название<input name="name" required maxlength="100" placeholder="telegram-bot" value="'+esc(c.name)+'"></label><label class="field">Среда выполнения</label>'+runtimeForm(c)+'<label class="check"><input type="checkbox" name="autoStart" '+(c.autoStart?"checked":"")+'><div><strong>Запускать приложение вместе с GoHost</strong></div></label><label class="check"><input type="checkbox" name="restart" '+(c.restart?"checked":"")+'><div><strong>Автоперезапуск</strong><small>После неожиданного завершения; с задержкой и ограничением попыток.</small></div></label><div class="form-actions">'+(create?button("Отмена","close-modal","ghost",'type="button"'):"")+'<button type="submit" class="primary">'+(create?"Создать развёртывание":"Сохранить изменения")+'</button></div></form>';
}
function wireConfig(form,c,create){
 form.querySelectorAll("[data-runtime]").forEach(b=>b.onclick=()=>{
  form.querySelectorAll("[data-runtime]").forEach(x=>x.classList.toggle("selected",x===b));
  form.elements.namedItem("runtime").value=b.dataset.runtime;form.querySelector(".entry-field").hidden=b.dataset.runtime==="custom";form.querySelector(".command-field").hidden=b.dataset.runtime!=="custom";
  if(b.dataset.runtime!=="custom")form.elements.namedItem("entry").value=R[b.dataset.runtime][2];
 });
 form.onsubmit=async e=>{
  e.preventDefault();const f=e.target,rt=f.elements.namedItem("runtime").value;
  const v={...c,name:f.elements.namedItem("name").value.trim(),runtime:rt,entry:f.elements.namedItem("entry").value.trim(),command:f.elements.namedItem("command").value.trim(),args:f.elements.namedItem("args").value.split("\n").filter(x=>x.length),autoStart:f.elements.namedItem("autoStart").checked,restart:f.elements.namedItem("restart").checked};
  const submit=f.querySelector("[type=submit]");submit.disabled=true;
  try{
   if(create){const created=await json("/api/projects",{method:"POST",json:v});modal.close();await openProject(created.id,"files");toast("Развёртывание создано");}
   else{await json(apiPath(),{method:"PUT",json:v});config=v;$(".project-title .runtime-icon").outerHTML=runtimeIcon(v.runtime);toast("Настройки сохранены");await refreshProject();}
  }catch(err){toast(err.message,true);}finally{submit.disabled=false;}
 };
}
function showModal(title,body){$("#modalContent").innerHTML='<div class="modal-head"><h2>'+esc(title)+'</h2>'+button("✕","close-modal","ghost small",'aria-label="Закрыть"')+'</div><div class="modal-body">'+body+'</div>';if(!modal.open)modal.showModal();}
function createModal(){const c=initConfig();showModal("Новое развёртывание",configForm(c,true));wireConfig($("#configForm"),c,true);}
async function openProject(id,newTab="console"){
 rev++;page="project";project=id;tab=newTab;folder="";logCursor=0;editing=false;$("#homeNav").classList.add("active");$("#settingsNav").classList.remove("active");$("#crumb").textContent="Развёртывания / Загрузка";
 screen.innerHTML='<div class="empty"><strong>Загрузка…</strong></div>';
 const version=rev;
 try{const p=await json(apiPath());if(rev!==version)return;config=p.config;view=p.status;renderProject();}catch(e){toast(e.message,true);nav("home");}
}
function renderProject(){
 $("#crumb").textContent="Развёртывания / "+config.name;
 screen.innerHTML='<div class="page-head"><div class="project-title">'+runtimeIcon(config.runtime)+'<div><h1 id="projectTitle">'+esc(config.name)+'</h1><div id="projectState">'+status(view)+' <span class="muted"> · '+esc(runtimeName(config.runtime))+'</span></div></div></div><div class="actions" id="processActions"></div></div><nav class="tabs">'+[["console","Консоль"],["files","Файлы"],["env","Окружение"],["backup","Резервная копия"],["project-settings","Настройки"]].map(([id,title])=>'<button class="tab '+(tab===id?"active":"")+'" data-action="tab" data-tab="'+id+'">'+title+'</button>').join("")+'</nav><div class="metric-grid" id="projectMetrics"></div><div class="tab-content" id="tabContent"></div>';
 updateStatus();renderTab();
}
function updateStatus(){
 if(!view||!$("#projectMetrics"))return;
 $("#projectTitle").textContent=view.name;$("#projectState").innerHTML=status(view)+' <span class="muted"> · '+esc(runtimeName(view.runtime))+(view.pid?" · PID "+view.pid:"")+'</span>';
 $("#projectMetrics").innerHTML=metric("CPU",view.cpu.toFixed(1)+"%","Доля всех ядер",view.cpu)+metric("Память",fmt(view.ram),"Рабочий набор процессов",null)+metric("Хранилище",fmt(view.disk),"Файлы развёртывания",null)+metric("Время работы",duration(view.uptime),view.pid?"PID "+view.pid:"Нет активного процесса",null);
 const a=$("#processActions");const key=view.state;if(a.dataset.state!==key){
 a.dataset.state=key;a.innerHTML=button("↻ Перезапустить","restart","",stopped(view)||view.state==="stopping"||view.state==="installing"?"disabled":"")+ (stopped(view)?button("▶ Запустить","start","primary"):button("■ Остановить","stop","danger",view.state==="stopping"?"disabled":""));
 }
 const inp=$("#consoleInput");if(inp)inp.disabled=stopped(view)||view.state==="waiting"||view.state==="stopping";
}
async function refreshProject(){
 const version=rev;const p=await json(apiPath());if(version!==rev||page!=="project")return;
 view=p.status;updateStatus();if(tab==="console")await refreshLogs();
}
function selectTab(name){
 tab=name;folder="";editing=false;logCursor=0;
 $$(".tab").forEach(b=>b.classList.toggle("active",b.dataset.tab===name));renderTab();
}
const consoleTools = [
 ["copy-logs","Копировать",'<rect x="7" y="7" width="11" height="12" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2v1"/>'],
 ["download-logs","Скачать",'<path d="M10 2v11m-4-4 4 4 4-4M3 15v3h14v-3"/>'],
 ["clear-logs","Очистить",'<path d="M3 5h14M7 5V3h6v2M5 5l1 13h8l1-13M8 8v7m4-7v7"/>']
];
function consoleToolbar(){
 return consoleTools.map(([action,label,shape])=>button('<svg viewBox="0 0 20 20" aria-hidden="true">'+shape+'</svg>',action,"console-tool ghost",'title="'+label+'" aria-label="'+label+'"')).join("");
}
function renderTab(){
 const dest=$("#tabContent");if(!dest)return;dest.classList.toggle("settings-layout",tab==="project-settings");
 $("#projectMetrics").hidden=tab!=="console";
 if(tab==="console"){dest.innerHTML='<section class="panel console-panel"><div class="panel-head"><h2>Консоль <span class="muted">· '+new Date().toLocaleDateString("ru-RU",{day:"numeric",month:"short",year:"numeric"})+'</span></h2><div class="actions">'+consoleToolbar()+'</div></div><pre class="console" id="logs"></pre><form class="console-foot" id="consoleForm"><label for="consoleInput">Ввод в приложение</label><input id="consoleInput" placeholder="Введите строку для stdin" maxlength="8192" autocomplete="off"><button type="submit">Отправить</button></form></section>';
  $("#consoleForm").onsubmit=async e=>{e.preventDefault();const i=$("#consoleInput");try{await json(apiPath("input"),{method:"POST",json:{text:i.value}});i.value="";}catch(err){toast(err.message,true);}};logCursor=0;updateStatus();refreshLogs().catch(e=>toast(e.message,true));return;
 }
 if(tab==="files"){renderFiles();return;}
 if(tab==="env"){renderEnv();return;}
 if(tab==="backup"){
  dest.innerHTML='<section class="panel"><div class="panel-head"><h2>Резервная копия проекта</h2></div><div class="panel-body"><p class="hint">Скачайте ZIP со всеми файлами развёртывания. Настройки запуска и переменные окружения не включаются. Для восстановления создайте пустой проект и импортируйте архив во вкладке «Файлы».</p><div class="actions">'+button("Скачать ZIP","backup","primary")+'</div><div class="alert">Перед созданием резервной копии остановите приложение, если файлы изменяются во время работы.</div></div></section>';return;
 }
 if(tab==="project-settings"){
  dest.innerHTML='<section class="panel"><div class="panel-head"><h2>Основные параметры и запуск</h2></div><div class="panel-body"><p class="hint">Изменения можно сохранять после остановки приложения.</p>'+configForm(config,false)+'</div></section><div class="split"><section class="panel"><div class="panel-head"><h2>Пакеты</h2></div><div class="panel-body"><p class="hint">Python — отдельное venv и requirements.txt; Node.js — npm install; Bun — bun install; Go — go mod download. Нужна установленная среда исполнения.</p>'+button("Установить зависимости","packages")+'</div></section><section class="panel"><div class="panel-head"><h2>GitHub</h2></div><form class="panel-body" id="gitForm"><label class="field">URL репозитория<input name="url" required type="url" placeholder="https://github.com/user/repo.git"></label><small class="hint">Клонирование через установленный Git в пустую папку проекта.</small><button type="submit">Клонировать</button></form></section></div><section class="panel danger-zone"><div class="panel-head"><h2>Удаление развёртывания</h2></div><div class="panel-body"><div class="page-head"><span class="hint">Удаляет настройки и все файлы проекта безвозвратно.</span>'+button("Удалить проект","delete-project","danger")+'</div></div></section>';
  const form=$("#configForm");
  const [general,launchPackages,danger]=dest.children;
  const [packages,git]=launchPackages.children;
  const menu=document.createElement("nav"),content=document.createElement("div");
  menu.className="settings-menu";menu.setAttribute("aria-label","Настройки развёртывания");
  content.className="settings-content";dest.innerHTML="";dest.append(menu,content);
  content.append(general,packages,git,danger);
  const title=general.querySelector("h2");
  const fields=[...form.children];
  const ident=document.createElement("label");
  ident.className="field";ident.innerHTML='ID развёртывания<input readonly value="'+esc(config.id)+'">';
  form.insertBefore(ident,fields[1]);
  const panels=["Общие","Запуск","Пакеты","GitHub"];
  function switchSection(index){
   title.textContent=index===1?"Среда выполнения":"Общие";
   general.hidden=index>1;packages.hidden=index!==2;git.hidden=index!==3;danger.hidden=index!==0;
   ident.hidden=index!==0;
   fields[0].hidden=index!==0;
   fields.slice(1,-1).forEach(field=>field.hidden=index!==1);
   if(index===1){
    const custom=form.elements.runtime.value==="custom";
    form.querySelector(".entry-field").hidden=custom;
    form.querySelector(".command-field").hidden=!custom;
   }
   [...menu.children].forEach((item,i)=>item.setAttribute("aria-pressed",i===index));
  }
  panels.forEach((name,index)=>{
   const item=document.createElement("button");item.textContent=name;item.onclick=()=>switchSection(index);menu.append(item);
  });
  switchSection(0);
  wireConfig($("#configForm"),config,false);
  $("#gitForm").onsubmit=async e=>{e.preventDefault();await command("git",{url:e.target.url.value},true);};return;
 }
}
async function refreshLogs(){
 const node=$("#logs");if(!node)return;const version=rev,id=project;
 const d=await json(apiPath("logs?since="+logCursor));if(rev!==version||project!==id||node!==$("#logs"))return;
 const atBottom=node.scrollHeight-node.scrollTop-node.clientHeight<70;
 if(d.reset)node.textContent="";node.textContent+=d.text;
 if(node.textContent.length>300000)node.textContent=node.textContent.slice(-260000);
 logCursor=d.next;if(atBottom||d.reset)node.scrollTop=node.scrollHeight;
}
function joinPath(name){return folder?folder+"/"+name:name;}
async function renderFiles(){
 const dest=$("#tabContent"),version=rev,here=folder;
 dest.innerHTML='<section class="panel"><div class="panel-head"><div class="pathbar">'+button("↑","up","small",folder?"":"disabled")+'<code>/'+esc(folder)+'</code></div><div class="actions">'+button("+ Файл","new-file","small")+button("+ Папка","new-folder","small")+button("Импорт ZIP","import","small") +button("Загрузить","upload","primary small")+'</div></div><div id="filesList"><div class="empty">Чтение файлов…</div></div></section>';
 try{
 const list=await json(apiPath("files?path="+encodeURIComponent(folder)));if(rev!==version||tab!=="files"||folder!==here)return;fileList=list;
 $("#filesList").innerHTML=list.length?'<div class="table-wrap"><table><thead><tr><th>Имя</th><th>Размер</th><th>Изменён</th><th></th></tr></thead><tbody>'+list.map(f=>'<tr><td><button class="file-name" data-action="'+(f.directory?"directory":"edit-file")+'" data-name="'+esc(f.name)+'"><span class="file-icon">'+(f.directory?"▰":"▤")+'</span>'+esc(f.name)+'</button></td><td class="num">'+(f.directory?"—":fmt(f.size))+'</td><td class="muted">'+esc(new Date(f.modified).toLocaleString("ru-RU"))+'</td><td><div class="file-actions">'+(f.directory?"":button("↓","download-file","small ghost",'data-name="'+esc(f.name)+'" title="Скачать"'))+button("Удалить","delete-file","small ghost",'data-name="'+esc(f.name)+'"')+'</div></td></tr>').join("")+'</tbody></table></div>':'<div class="empty"><strong>Папка пуста</strong><p>Загрузите файлы проекта или импортируйте ZIP-архив.</p></div>';
 }catch(e){if(rev===version&&tab==="files")$("#filesList").textContent=e.message;}
}
function envRow(key="",value=""){
 const row=document.createElement("div");row.className="env-row";row.innerHTML='<input aria-label="Имя переменной" placeholder="BOT_TOKEN" value="'+esc(key)+'"><input aria-label="Значение" type="password" placeholder="Значение" value="'+esc(value)+'"><button type="button" data-action="toggle-secret" class="small">Показать</button><button type="button" data-action="remove-env" class="small ghost">✕</button>';return row;
}
function renderEnv(){
 $("#tabContent").innerHTML='<section class="panel"><div class="panel-head"><h2>Переменные окружения</h2>'+button("+ Добавить","add-env","small")+'</div><form id="envForm" class="panel-body"><p class="hint">Переменные передаются только процессу при запуске. Они сохраняются локально в конфигурации GoHost; не передавайте её другим людям.</p><div class="stack" id="envRows"></div><div class="form-actions"><button class="primary" type="submit">Сохранить</button></div></form></section>';
 const rows=$("#envRows");Object.entries(config.env||{}).forEach(([k,v])=>rows.append(envRow(k,v)));
 if(!rows.children.length)rows.append(envRow());
 $("#envForm").onsubmit=async e=>{e.preventDefault();const env=Object.create(null);for(const row of rows.children){const [k,v]=row.querySelectorAll("input");if(!k.value.trim()&&!v.value)continue;if(!k.value.trim()){toast("Укажите имя переменной",true);return;}env[k.value.trim()]=v.value;}
 try{await json(apiPath(),{method:"PUT",json:{...config,env}});config.env=env;toast("Переменные сохранены");}catch(err){toast(err.message,true);}};
}
async function command(action,data,showConsole=false){
 try{await json(apiPath(action),{method:"POST",...(data?{json:data}:{})});toast("Операция выполнена");if(showConsole)selectTab("console");await refreshProject();}catch(e){toast(e.message,true);if(showConsole)selectTab("console");}
}
async function download(url,name){
 const r=await api(url);const blob=await r.blob();const link=document.createElement("a");const u=URL.createObjectURL(blob);link.href=u;link.download=name;link.click();setTimeout(()=>URL.revokeObjectURL(u),1500);
}
function downloadText(text,name){const u=URL.createObjectURL(new Blob([text],{type:"text/plain;charset=utf-8"}));const a=document.createElement("a");a.href=u;a.download=name;a.click();setTimeout(()=>URL.revokeObjectURL(u),1500);}
async function textFile(name=null){
 const file=name?joinPath(name):"";
 let text="";if(name)text=(await json(apiPath("file?path="+encodeURIComponent(file)))).text;
 showModal(name?"Редактор: "+name:"Новый файл",'<form class="stack" id="editorForm">'+(name?"":'<label class="field">Имя файла<input required name="filename" placeholder="bot.py"></label>')+'<textarea class="editor" name="content" spellcheck="false" aria-label="Содержимое файла">'+esc(text)+'</textarea><div class="form-actions"><button type="submit" class="primary">Сохранить</button></div></form>');
 editing=true;
 $("#editorForm").onsubmit=async e=>{e.preventDefault();const f=e.target;const p=file||joinPath(f.filename.value.trim());if(!p)return;
 try{await json(apiPath("file?path="+encodeURIComponent(p)+(name?"&overwrite=1":"")),{method:"PUT",body:f.content.value});modal.close();toast("Файл сохранён");renderFiles();}catch(err){toast(err.message,true);}};
}
function folderModal(){
 showModal("Новая папка",'<form id="mkdirForm" class="stack"><label class="field">Название<input required name="folder" placeholder="src"></label><div class="form-actions"><button type="submit" class="primary">Создать</button></div></form>');
 $("#mkdirForm").onsubmit=async e=>{e.preventDefault();try{await json(apiPath("mkdir?path="+encodeURIComponent(joinPath(e.target.folder.value.trim()))),{method:"POST"});modal.close();await renderFiles();}catch(err){toast(err.message,true);}};
}
$("#homeNav").onclick=()=>nav("home");$("#settingsNav").onclick=()=>nav("settings");modal.addEventListener("close",()=>editing=false);
document.addEventListener("click",async e=>{
 const b=e.target.closest("[data-action]");if(!b||b.disabled)return;
 const a=b.dataset.action,name=b.dataset.name;
 try{
 switch(a){
 case "new":createModal();break;
 case "close-modal":modal.close();break;
 case "open":await openProject(b.dataset.id);break;
 case "quick-start":case "quick-stop":b.disabled=true;await json("/api/projects/"+b.dataset.id+"/"+a.slice(6),{method:"POST"});await home();break;
 case "tab":selectTab(b.dataset.tab);break;
 case "start":case "stop":case "restart":b.disabled=true;await command(a);break;
 case "packages":await command("packages",null,true);break;
 case "copy-logs":await navigator.clipboard.writeText($("#logs").textContent);toast("Логи скопированы");break;
 case "download-logs":downloadText($("#logs").textContent,config.name+".log");break;
 case "clear-logs":await json(apiPath("logs"),{method:"DELETE"});$("#logs").textContent="";logCursor=0;break;
 case "up":folder=folder.split("/").slice(0,-1).join("/");await renderFiles();break;
 case "directory":folder=joinPath(name);await renderFiles();break;
 case "edit-file":await textFile(name);break;
 case "new-file":await textFile();break;
 case "new-folder":folderModal();break;
 case "download-file":await download(apiPath("file?download=1&path="+encodeURIComponent(joinPath(name))),name);break;
 case "delete-file":if(confirm("Безвозвратно удалить «"+name+"»?")){await json(apiPath("file?path="+encodeURIComponent(joinPath(name))),{method:"DELETE"});await renderFiles();}break;
 case "upload":$("#fileUpload").click();break;
 case "import":if(confirm("Импорт в пустое и остановленное развёртывание. ZIP до 128 МиБ, содержимое до 512 МиБ. Продолжить?"))$("#zipUpload").click();break;
 case "backup":b.disabled=true;toast("Создание резервной копии…");await download(apiPath("backup"),config.name+".zip");toast("Архив готов");break;
 case "add-env":$("#envRows").append(envRow());break;
 case "remove-env":b.closest(".env-row").remove();break;
 case "toggle-secret":{const i=b.closest(".env-row").querySelectorAll("input")[1];i.type=i.type==="password"?"text":"password";b.textContent=i.type==="password"?"Показать":"Скрыть";break;}
 case "delete-project":if(confirm("Удалить «"+config.name+"» и все его файлы?")){await json(apiPath(),{method:"DELETE"});nav("home");toast("Проект удалён");}break;
 }
 }catch(err){toast(err.message,true);}finally{b.disabled=false;}
});
$("#fileUpload").onchange=async e=>{
 const files=[...e.target.files];e.target.value="";const id=project,base=folder;
 for(const f of files){try{if(project!==id)break;const p=base?base+"/"+f.name:f.name;const exists=fileList.some(x=>x.name===f.name);
 if(exists&&!confirm("Заменить «"+f.name+"»?"))continue;
 await json("/api/projects/"+id+"/file?path="+encodeURIComponent(p)+(exists?"&overwrite=1":""),{method:"PUT",body:f});
 }catch(err){toast(f.name+": "+err.message,true);return;}}
 if(project===id&&tab==="files"){toast("Загрузка завершена");await renderFiles();}
};
$("#zipUpload").onchange=async e=>{const f=e.target.files[0];e.target.value="";if(!f)return;try{toast("Импорт архива…");await json(apiPath("import"),{method:"POST",body:f});folder="";await renderFiles();toast("Архив распакован");}catch(err){toast(err.message,true);}};
async function poll(){if(document.hidden||pollBusy)return;pollBusy=true;try{if(page==="home")await home();if(page==="project")await refreshProject();$("#serviceStatus").textContent="Подключено";}catch(e){$("#serviceStatus").textContent="Нет соединения";}finally{pollBusy=false;}}
setInterval(poll,3000);document.addEventListener("visibilitychange",()=>{if(!document.hidden)poll();});
nav("home");
