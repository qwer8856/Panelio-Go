'use strict';

const catalogConsole={job:0,version:0,timer:0,events:[],loading:false,exporting:false};
Object.assign(scrapePhases,{strm_preparing:'开始准备 STRM 文件',strm_file_preparing:'准备生成 STRM（尚未入库）',strm_saved:'STRM 已成功入库',nfo_saved:'NFO 快照已成功入库'});

function consoleEventLevel(event){if(event.code||['failed','job_failed'].includes(event.phase))return 'ERROR';if(['provider_failed','no_unique_match','review','retry_pending','skipped'].includes(event.phase))return 'WARN';if(['completed','strm_saved','nfo_saved','job_completed'].includes(event.phase))return 'SUCCESS';return 'INFO';}
function consoleEventText(event){
    const time=new Date(event.created_at),stamp=Number.isNaN(time.getTime())?String(event.created_at||''):new Intl.DateTimeFormat('sv-SE',{year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false}).format(time);
    const head='['+stamp+'] ['+consoleEventLevel(event)+']'+(event.item_id?' [媒体 #'+event.item_id+']':'')+(event.provider?' ['+(metadataProviderNames[event.provider]||event.provider)+']':'')+' '+(scrapePhases[event.phase]||event.phase);
    return head+(event.filename?'\n  源文件：'+event.filename:'')+(event.destination_path?'\n  生成路径：'+event.destination_path:'')+(event.code?'\n  原因：'+scrapeErrorText(event.code)+' ('+event.code+')':'');
}
function fillCatalogTerminal(target,events){
    const scroll=target.scrollTop;
    target.classList.add('catalog-terminal');target.setAttribute('role','log');target.setAttribute('aria-live','off');target.setAttribute('aria-label','任务执行控制台');
    target.replaceChildren(...[...events].sort((a,b)=>a.id-b.id).map(event=>{const line=element('div','console-line '+consoleEventLevel(event).toLowerCase());line.dataset.eventId=event.id;line.textContent=consoleEventText(event);return line;}));
    if(!events.length)target.append(element('p','console-empty','等待任务日志…\n旧版本没有记录的日志无法补回。'));
    target.scrollTop=scroll;
}
function consoleDownload(text,jobID){const blob=new Blob([text+'\n'],{type:'text/plain;charset=utf-8'}),url=URL.createObjectURL(blob),link=element('a');link.href=url;link.download='panelio-task-'+jobID+'.log';link.click();setTimeout(()=>URL.revokeObjectURL(url),1000);}
async function copyConsoleText(events){try{await navigator.clipboard.writeText([...events].sort((a,b)=>a.id-b.id).map(consoleEventText).join('\n'));notify('日志已复制');}catch{notify('复制失败，可在控制台选中文字后复制');}}
async function exportCatalogConsole(jobID){
    if(catalogConsole.exporting)return;catalogConsole.exporting=true;const identity=currentUser;let before=0,events=[];
    try{for(;;){const data=await request('/api/v1/admin/catalog/jobs/'+jobID+'/events?'+new URLSearchParams({limit:100,...(before?{before}:{})}));if(identity!==currentUser)return;events.push(...data.events);if(data.events.length<100)break;before=data.events.at(-1).id;}consoleDownload(events.reverse().map(consoleEventText).join('\n'),jobID);}catch(error){if(identity===currentUser)notify('日志导出失败：'+error.message);}finally{catalogConsole.exporting=false;}
}
function setupCatalogConsole(){
    const dialog=element('dialog','catalog-console-dialog');dialog.id='catalog-console-dialog';dialog.innerHTML=`<header class="dialog-header"><div><h2 id="catalog-console-title">任务控制台</h2><p id="catalog-console-caption" class="muted"></p></div><button id="catalog-console-close" type="button" class="icon-button" aria-label="关闭任务控制台">×</button></header><div class="console-toolbar"><label><input id="catalog-console-follow" type="checkbox" checked> 实时跟随</label><button id="catalog-console-refresh" type="button">刷新</button><button id="catalog-console-older" type="button">加载更早</button><button id="catalog-console-copy" type="button">复制已加载</button><button id="catalog-console-export" type="button">导出完整日志</button><input id="catalog-console-search" type="search" aria-label="筛选已加载日志" placeholder="筛选已加载日志中的路径、名称或错误…"><span id="catalog-console-count"></span></div><p id="catalog-console-error" class="error-message" role="alert" hidden></p><div id="catalog-console-screen" class="catalog-terminal" tabindex="0"></div><footer class="console-footer">源文件显示容器内路径或 Google Drive 来源路径；生成路径为数据库中的 STRM / NFO 目录。</footer>`;
    document.body.append(dialog);byId('catalog-console-close').addEventListener('click',()=>dialog.close());dialog.addEventListener('close',closeCatalogConsole);dialog.addEventListener('click',event=>{if(event.target!==dialog)return;const rect=dialog.getBoundingClientRect();if(event.clientX<rect.left||event.clientX>rect.right||event.clientY<rect.top||event.clientY>rect.bottom)dialog.close();});
    byId('catalog-console-refresh').addEventListener('click',()=>refreshCatalogConsole());byId('catalog-console-older').addEventListener('click',()=>refreshCatalogConsole(true));
    byId('catalog-console-copy').addEventListener('click',()=>copyConsoleText(catalogConsole.events));byId('catalog-console-export').addEventListener('click',()=>exportCatalogConsole(catalogConsole.job));
    byId('catalog-console-search').addEventListener('input',renderCatalogConsole);byId('catalog-console-follow').addEventListener('change',()=>{if(byId('catalog-console-follow').checked)refreshCatalogConsole();else clearTimeout(catalogConsole.timer);});
    byId('catalog-console-screen').addEventListener('wheel',event=>{if(event.deltaY<0){byId('catalog-console-follow').checked=false;clearTimeout(catalogConsole.timer);}},{passive:true});
    const toolbar=element('div','console-toolbar console-sidebar-tools');toolbar.id='scrape-console-tools';toolbar.hidden=true;toolbar.innerHTML=`<label><input id="scrape-console-follow" type="checkbox" checked> 跟随最新</label><button id="scrape-console-open" type="button">展开控制台</button><button id="scrape-console-copy" type="button">复制</button><button id="scrape-console-export" type="button">导出日志</button>`;byId('scrape-item-list').before(toolbar);
    byId('scrape-console-open').addEventListener('click',()=>openCatalogConsole(scrapeView.detail||{id:scrapeView.selected}));byId('scrape-console-copy').addEventListener('click',()=>copyConsoleText(scrapeView.events));byId('scrape-console-export').addEventListener('click',()=>exportCatalogConsole(scrapeView.selected));
    byId('scrape-item-list').addEventListener('wheel',event=>{if(scrapeView.mode==='logs'&&event.deltaY<0)byId('scrape-console-follow').checked=false;},{passive:true});
    document.addEventListener('visibilitychange',()=>{if(document.hidden)clearTimeout(catalogConsole.timer);else if(dialog.open&&byId('catalog-console-follow').checked)refreshCatalogConsole();});
}
function openCatalogConsole(job){
    closeCatalogConsole();catalogConsole.job=job.id;byId('catalog-console-title').textContent=(job.payload?.strm_export?'刮削 / STRM':'任务')+'控制台 · #'+job.id;byId('catalog-console-caption').textContent=job.library_name||job.source_name||'按时间显示实际处理阶段、源路径与生成路径';byId('catalog-console-follow').checked=true;byId('catalog-console-search').value='';byId('catalog-console-error').hidden=true;fillCatalogTerminal(byId('catalog-console-screen'),[]);byId('catalog-console-dialog').showModal();refreshCatalogConsole();
}
function renderCatalogConsole(){const screen=byId('catalog-console-screen'),previous=screen.scrollTop,q=byId('catalog-console-search').value.trim().toLowerCase(),events=catalogConsole.events.filter(e=>!q||consoleEventText(e).toLowerCase().includes(q));fillCatalogTerminal(screen,events);byId('catalog-console-count').textContent=events.length+' / '+catalogConsole.events.length+' 条';screen.scrollTop=byId('catalog-console-follow').checked?screen.scrollHeight:previous;}
async function refreshCatalogConsole(older=false){
    clearTimeout(catalogConsole.timer);if(!currentUser||!catalogConsole.job||!byId('catalog-console-dialog').open||document.hidden||catalogConsole.loading)return;
    const version=++catalogConsole.version,id=catalogConsole.job,identity=currentUser;catalogConsole.loading=true;
    const before=older?Math.min(...catalogConsole.events.map(e=>e.id)):0;
    try{const data=await request('/api/v1/admin/catalog/jobs/'+id+'/events?'+new URLSearchParams({limit:100,...(older&&Number.isFinite(before)?{before}:{})}));if(version!==catalogConsole.version||id!==catalogConsole.job||identity!==currentUser)return;
        if(older){byId('catalog-console-follow').checked=false;const existing=new Set(catalogConsole.events.map(e=>e.id));catalogConsole.events.push(...data.events.filter(e=>!existing.has(e.id)));}else catalogConsole.events=data.events;
        byId('catalog-console-error').hidden=true;byId('catalog-console-older').disabled=data.events.length<100;renderCatalogConsole();
    }catch(error){if(version===catalogConsole.version&&identity===currentUser){if(error.status===401||error.status===403)showLogin(error.message);else{byId('catalog-console-error').hidden=false;byId('catalog-console-error').textContent='日志暂未更新：'+error.message;}}}
    finally{if(version===catalogConsole.version){catalogConsole.loading=false;if(byId('catalog-console-dialog').open&&byId('catalog-console-follow').checked&&!document.hidden)catalogConsole.timer=setTimeout(refreshCatalogConsole,2000);}}
}
function closeCatalogConsole(){clearTimeout(catalogConsole.timer);catalogConsole.version++;catalogConsole.loading=false;catalogConsole.job=0;catalogConsole.events=[];}
setupCatalogConsole();
