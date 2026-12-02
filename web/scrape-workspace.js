'use strict';

const scrapeView={selected:0,checked:new Set(),jobs:[],detail:null,mode:'items',itemStatus:'',itemQuery:'',itemOffset:0,itemLimit:30,jobLimit:30,auto:2,version:0,expanded:new Set(),events:[],before:0};
const scrapePhases={queued:'任务已排队',started:'开始执行',waiting:'等待并发名额',identifying:'识别文件名',searching:'查询元数据',loading:'读取影视及季集资料',provider_failed:'此来源请求失败，按顺序回退',no_unique_match:'此来源没有唯一匹配',saving:'等待按顺序入库',completed:'匹配完成并已入库',review:'没有唯一匹配，待人工确认',skipped:'文件已变化或已被锁定，跳过',failed:'本次文件处理失败',retry_pending:'等待自动重试',job_failed:'重试次数已耗尽',job_completed:'任务已完成',paused:'任务已暂停',resumed:'任务已恢复',retry_requested:'已请求重试',cancelled:'任务已取消'};
const scrapeItemStates={queued:'排队',running:'处理中',completed:'完成',review:'待确认',skipped:'跳过',failed:'失败'};
const scrapeErrors={...scanErrorMessages,execution_failed:'执行失败，请查看服务器日志',worker_interrupted:'任务中断，重试次数已耗尽',scrape_timeout:'元数据请求超时',scrape_interrupted:'刮削被中断',tmdb_dns_failed:'TMDB 域名解析失败',tmdb_tls_failed:'TMDB HTTPS 证书校验失败',tmdb_timeout:'TMDB 请求超时',tmdb_access_denied:'TMDB 认证失败，请检查密钥',tmdb_rate_limited:'TMDB 限流，等待后重试',tmdb_connection_failed:'无法连接 TMDB',tmdb_not_found:'TMDB 未找到作品',tmdb_not_configured:'TMDB 尚未配置密钥',tmdb_invalid_response:'TMDB 返回数据无效',tvdb_rate_limited:'TVDB 限流',tvdb_access_denied:'TVDB 授权失败',tvdb_connection_failed:'无法连接 TVDB',douban_rate_limited:'豆瓣兼容接口限流',douban_access_denied:'豆瓣兼容接口授权失败',douban_connection_failed:'无法连接豆瓣兼容接口',nfo_invalid_response:'NFO 格式无效',nfo_read_failed:'无法读取 NFO'};
Object.assign(errorMessages,{catalog_job_not_found:'任务已被清理或不属于当前服务器',invalid_catalog_filter:'请检查任务筛选条件'});

function setupScrapeWorkspace(){
    const section=byId('scraping-section'),keep={};
    for(const id of ['scrape-add','catalog-job-status','catalog-job-kind','catalog-job-prev','catalog-job-next','catalog-job-page'])keep[id]=byId(id);
    section.className='scrape-workspace';
    section.innerHTML=`<article class="scrape-center card">
      <header class="scrape-heading"><div><h2>刮削任务</h2><p id="tmdb-caption" class="muted">监控目录任务与逐个文件的处理进度</p></div><div id="scrape-heading-actions" class="inline-actions"><button id="scrape-refresh-toggle" type="button" class="button small"></button><button id="scrape-refresh" type="button" class="button small">刷新</button></div></header>
      <div class="scrape-toolbar"><form id="scrape-search-form" role="search"><input id="scrape-search" type="search" maxlength="256" aria-label="搜索任务目录、媒体库或任务号" placeholder="搜索目录、媒体库或 #任务号…"><button class="button small" type="submit">搜索</button></form><select id="scrape-source" aria-label="按存储来源筛选"><option value="">全部存储来源</option></select><span id="scrape-kind-slot"></span><label class="scrape-page-size">每页 <select id="scrape-job-limit" aria-label="任务每页条数"><option>30</option><option>50</option><option>100</option></select> 条</label><details class="scrape-settings"><summary>刷新设置</summary><label>自动刷新<select id="scrape-auto"><option value="0">关闭</option><option value="1">1 秒</option><option value="2" selected>2 秒</option><option value="3">3 秒</option><option value="5">5 秒</option><option value="10">10 秒</option><option value="15">15 秒</option><option value="30">30 秒</option></select></label></details></div>
      <div id="scrape-status-tabs" class="scrape-status-tabs" aria-label="任务状态"></div><div id="scrape-native-status" hidden></div><div id="scrape-bulk" class="scrape-bulk" hidden><span id="scrape-bulk-count"></span><button type="button" data-scrape-bulk="pause">暂停选中</button><button type="button" data-scrape-bulk="resume">恢复 / 重试选中</button><button type="button" data-scrape-bulk="delete">清理已结束记录</button><button type="button" data-scrape-bulk="clear">取消选择</button></div>
      <div class="scrape-columns"><div class="scrape-task-pane"><div id="scrape-task-scroll" class="scrape-task-scroll"><table class="scrape-task-table"><thead><tr><th class="scrape-select-cell"><input id="scrape-check-page" type="checkbox" aria-label="选择本页任务"></th><th>存储来源</th><th>目录 / 类型</th><th>状态</th><th>进度</th><th>时间</th><th>说明</th><th>操作</th></tr></thead><tbody id="catalog-job-list"></tbody></table></div><div id="scrape-job-footer" class="scrape-pagination"></div></div>
      <aside id="scrape-detail-pane" class="scrape-detail-pane" aria-label="任务文件明细"><header class="scrape-detail-header"><div class="scrape-detail-title"><button id="scrape-back" type="button" class="button small">‹ 列表</button><strong id="scrape-detail-title">子项进度</strong><span id="scrape-detail-badge"></span></div><p id="scrape-detail-path" class="muted">在左侧选择任务，查看逐个文件的处理阶段与报错</p><div id="scrape-detail-actions" class="inline-actions"></div><div id="scrape-detail-summary" class="scrape-detail-summary"></div><div class="scrape-mode-tabs"><button id="scrape-mode-items" type="button" aria-pressed="true">文件明细</button><button id="scrape-mode-logs" type="button" aria-pressed="false">执行日志</button></div></header>
      <div id="scrape-item-tools" hidden><div id="scrape-item-tabs" class="scrape-item-tabs"></div><form id="scrape-item-search-form" class="scrape-item-search" role="search"><input id="scrape-item-search" type="search" maxlength="256" placeholder="搜索文件名、匹配标题或错误代码…" aria-label="搜索任务文件明细"><button type="submit" class="button small">搜索</button></form><div class="scrape-item-options"><label>每页 <select id="scrape-item-limit" aria-label="文件明细每页条数"><option>30</option><option>50</option><option>100</option></select> 条</label><label><input id="scrape-follow" type="checkbox" checked> 跟随最新</label></div></div>
      <p id="scrape-detail-error" class="error-message" role="alert" hidden></p><div id="scrape-item-list" class="scrape-item-list"><p class="scrape-empty">尚未选择任务</p></div><div id="scrape-item-footer" class="scrape-pagination" hidden><button id="scrape-item-prev" type="button" class="button small">上一页</button><span id="scrape-item-page"></span><button id="scrape-item-next" type="button" class="button small">下一页</button></div><div id="scrape-log-footer" class="scrape-pagination" hidden><button id="scrape-log-latest" type="button" class="button small">最新日志</button><button id="scrape-log-older" type="button" class="button small">更早日志</button></div></aside></div></article>`;
    byId('scrape-heading-actions').append(keep['scrape-add']);byId('scrape-native-status').append(keep['catalog-job-status']);byId('scrape-kind-slot').append(keep['catalog-job-kind']);
    byId('catalog-job-kind').setAttribute('aria-label','任务类型');byId('scrape-job-footer').append(keep['catalog-job-prev'],keep['catalog-job-page'],keep['catalog-job-next']);
    byId('scrape-search-form').addEventListener('submit',event=>{event.preventDefault();catalogOffset=0;loadPage();});
    byId('scrape-search').addEventListener('search',()=>{if(!byId('scrape-search').value){catalogOffset=0;loadPage();}});
    byId('scrape-source').addEventListener('change',()=>{catalogOffset=0;loadPage();});
    byId('scrape-job-limit').addEventListener('change',()=>{scrapeView.jobLimit=Number(byId('scrape-job-limit').value);catalogOffset=0;loadPage();});
    byId('scrape-refresh').addEventListener('click',()=>loadPage());
    byId('scrape-refresh-toggle').addEventListener('click',()=>setScrapeAuto(scrapeView.auto?0:2));byId('scrape-auto').addEventListener('change',()=>setScrapeAuto(Number(byId('scrape-auto').value)));
    byId('scrape-back').addEventListener('click',()=>section.classList.remove('show-detail'));
    byId('scrape-item-search-form').addEventListener('submit',event=>{event.preventDefault();scrapeView.itemQuery=byId('scrape-item-search').value.trim();scrapeView.itemOffset=0;loadScrapeDetail();});
    byId('scrape-item-limit').addEventListener('change',()=>{scrapeView.itemLimit=Number(byId('scrape-item-limit').value);scrapeView.itemOffset=0;loadScrapeDetail();});
    for(const mode of ['items','logs'])byId('scrape-mode-'+mode).addEventListener('click',()=>{scrapeView.mode=mode;scrapeView.before=0;loadScrapeDetail();});
    byId('scrape-item-prev').addEventListener('click',()=>{scrapeView.itemOffset=Math.max(0,scrapeView.itemOffset-scrapeView.itemLimit);byId('scrape-follow').checked=false;loadScrapeDetail();});
    byId('scrape-item-next').addEventListener('click',()=>{scrapeView.itemOffset+=scrapeView.itemLimit;byId('scrape-follow').checked=false;loadScrapeDetail();});
    byId('scrape-log-latest').addEventListener('click',()=>{scrapeView.before=0;loadScrapeDetail();});
    byId('scrape-log-older').addEventListener('click',()=>{scrapeView.before=scrapeView.events.at(-1)?.id||0;loadScrapeDetail();});
    byId('scrape-check-page').addEventListener('change',event=>{for(const job of scrapeView.jobs){if(event.target.checked)scrapeView.checked.add(job.id);else scrapeView.checked.delete(job.id);}syncScrapeSelection();});
    for(const button of document.querySelectorAll('[data-scrape-bulk]'))button.addEventListener('click',()=>scrapeBulkAction(button.dataset.scrapeBulk));
    setScrapeAuto(2,false);
}
function setScrapeAuto(seconds,reload=true){scrapeView.auto=seconds;byId('scrape-auto').value=String(seconds);const button=byId('scrape-refresh-toggle');button.textContent=seconds?'每 '+seconds+' 秒刷新':'刷新已暂停';button.classList.toggle('active',seconds>0);if(reload&&page==='scraping')loadPage();}
function scrapeJobQuery(){return new URLSearchParams({limit:scrapeView.jobLimit,offset:catalogOffset,kind:byId('catalog-job-kind').value,status:byId('catalog-job-status').value,q:byId('scrape-search').value.trim(),source_id:byId('scrape-source').value});}
function syncScrapeSelection(){
    for(const input of byId('catalog-job-list').querySelectorAll('[data-check-job]'))input.checked=scrapeView.checked.has(Number(input.dataset.checkJob));
    const selected=scrapeView.jobs.filter(j=>scrapeView.checked.has(j.id)).length,all=byId('scrape-check-page');all.checked=selected>0&&selected===scrapeView.jobs.length;all.indeterminate=selected>0&&selected<scrapeView.jobs.length;all.disabled=!scrapeView.jobs.length;
    byId('scrape-bulk').hidden=!scrapeView.checked.size;byId('scrape-bulk-count').textContent='已选 '+scrapeView.checked.size+' 个任务';
}
function scrapeBulkAction(kind){
    if(kind==='clear'){scrapeView.checked.clear();syncScrapeSelection();return;}
    const ids=[...scrapeView.checked];
    confirmAction(({pause:'暂停选中任务',resume:'恢复 / 重试选中任务',delete:'清理已结束任务记录'})[kind],'处理已选 '+ids.length+' 个任务，仅操作状态符合条件的记录。'+(kind==='delete'?'任务日志会被清理，已入库的媒体资料和 STRM 保留。':''),async()=>{
        let updated=0,skipped=0;const failures=[];
        for(const id of ids){try{const {job}=await request('/api/v1/admin/catalog/jobs/'+id);let action='';if(kind==='pause'&&['queued','running'].includes(job.status))action='pause';if(kind==='resume'&&['paused','failed'].includes(job.status))action=job.status==='paused'?'resume':'retry';if(kind==='delete'&&['completed','failed','cancelled'].includes(job.status))action='delete';if(!action){skipped++;continue;}await request('/api/v1/admin/catalog/jobs/'+id+(action==='delete'?'':'/control'),action==='delete'?{method:'DELETE'}:catalogJSON('POST',{action}));updated++;scrapeView.checked.delete(id);if(action==='delete'&&scrapeView.selected===id){scrapeView.selected=0;scrapeView.version++;}}catch(error){failures.push('#'+id+' '+error.message);}}
        syncScrapeSelection();if(failures.length)throw new Error('已处理 '+updated+' 个，跳过 '+skipped+' 个；'+failures.join('；'));
    });
}
function scrapeBadge(status,item=false){const badge=element('span','scrape-badge '+status,(item?scrapeItemStates:catalogStatuses)[status]||status);if(status==='running')badge.prepend(icon('refresh'));return badge;}
function scrapeDescription(job){return job.payload.scope_name||job.root_path||job.library_name||catalogData.libraries.find(l=>l.id===job.payload.library_id)?.name||catalogData.sources.find(s=>s.id===job.payload.source_id)?.root_path||('媒体项 #'+(job.payload.item_id||job.id));}
function scrapeErrorText(code){return scrapeErrors[code]||('错误代码：'+code);}
function scrapeJobActions(job,compact=false){
    const actions=element('div','scrape-row-actions');
    if(job.kind==='scrape'&&['completed','failed','cancelled'].includes(job.status)&&(job.result?.failed||job.status==='failed'))actions.append(catalogButton('重试失败文件','retry-files-'+job.id,()=>catalogMutate('/api/v1/admin/catalog/jobs/'+job.id+'/retry-items','POST',{item_ids:[]})));
    for(const control of ({queued:['pause','cancel'],running:['pause','cancel'],paused:['resume','cancel'],failed:['retry']}[job.status]||[])){
        const button=catalogButton(({pause:'暂停',cancel:'取消',resume:'继续',retry:'重试'})[control],job.id+'-'+control,()=>{
            if(control==='cancel')confirmAction('取消任务','取消任务 #'+job.id+'，已经入库的媒体资料将保留。',()=>request('/api/v1/admin/catalog/jobs/'+job.id+'/control',catalogJSON('POST',{action:control})));
            else catalogMutate('/api/v1/admin/catalog/jobs/'+job.id+'/control','POST',{action:control});
        });button.addEventListener('click',event=>event.stopPropagation());actions.append(button);
    }
    if(['completed','failed','cancelled'].includes(job.status)){const button=catalogButton(compact?'清理':'清理任务记录','delete-job-'+job.id,()=>confirmAction('清理任务记录','清理任务 #'+job.id+' 的任务与日志记录，已入库的媒体资料将保留。',async()=>{await request('/api/v1/admin/catalog/jobs/'+job.id,{method:'DELETE'});if(scrapeView.selected===job.id){scrapeView.selected=0;scrapeView.detail=null;scrapeView.version++;} }));button.addEventListener('click',event=>event.stopPropagation());actions.append(button);}
    return actions;
}
function renderScrapeWorkspace(data,counters){
    const focus=catalogFocus(),scroll=byId('scrape-task-scroll').scrollTop;byId('summary').hidden=true;
    scrapeView.jobs=data.jobs;byId('scrape-add').disabled=!(catalogData.metadata_providers||[]).some(p=>p.configured)||!libraryOptions().length;
    const sources=byId('scrape-source'),options=JSON.stringify(catalogData.sources.map(s=>[s.id,s.name]));if(sources.dataset.options!==options){const selected=sources.value;sources.replaceChildren(new Option('全部存储来源',''),...catalogData.sources.map(s=>new Option(s.name,String(s.id))));sources.value=selected;sources.dataset.options=options;}
    const count=Object.fromEntries((data.counts||[]).map(c=>[c.status,Number(c.count)])),status=byId('catalog-job-status').value;
    const total=Object.values(count).reduce((n,x)=>n+x,0);
    byId('scrape-status-tabs').replaceChildren(...[['','全部',total],['running','进行中',count.running],['queued','排队中',count.queued],['completed','已完成',count.completed],['failed','失败',count.failed],['paused','已暂停',count.paused],['cancelled','已取消',count.cancelled]].map(([key,label,n])=>{const button=element('button',key||'all');button.type='button';button.setAttribute('aria-pressed',String(status===key));button.append(element('span','status-dot'),document.createTextNode(label),element('small','',String(n||0)));button.addEventListener('click',()=>{byId('catalog-job-status').value=key;catalogOffset=0;loadPage();});return button;}));
    byId('catalog-job-list').replaceChildren(...data.jobs.map(job=>{
        const tr=element('tr',scrapeView.selected===job.id?'selected':'');tr.dataset.jobId=job.id;tr.tabIndex=0;tr.setAttribute('aria-label','查看任务 #'+job.id+' '+scrapeDescription(job));tr.setAttribute('aria-selected',String(scrapeView.selected===job.id));const select=()=>selectScrapeJob(job);tr.addEventListener('click',select);tr.addEventListener('keydown',event=>{if(event.target!==tr)return;if(event.key==='Enter'||event.key===' '){event.preventDefault();select();}});
        const checkCell=element('td','scrape-select-cell'),check=element('input');check.type='checkbox';check.dataset.checkJob=job.id;check.setAttribute('aria-label','选择任务 #'+job.id);check.addEventListener('click',event=>event.stopPropagation());check.addEventListener('change',()=>{if(check.checked)scrapeView.checked.add(job.id);else scrapeView.checked.delete(job.id);syncScrapeSelection();});checkCell.append(check);
        const source=element('td','scrape-source-cell');source.append(element('span','scrape-source-icon',job.storage_kind==='google_drive'?'G':'▣'),element('span','',job.source_name||job.library_name||'媒体库'));
        const path=element('td','scrape-path-cell');path.append(element('strong','',scrapeDescription(job)),element('small','','#'+job.id+' · '+catalogKinds[job.kind]));if(job.library_name&&job.library_name!==scrapeDescription(job))path.append(element('small','muted',job.library_name));
        const status=element('td','scrape-status-cell');status.append(scrapeBadge(job.status));
        const progress=element('td','scrape-progress-cell'),result=job.result||{};
        if(job.kind==='scrape'){
            const track=element('progress');track.max=Math.max(1,result.total||result.processed||1);track.value=result.processed||0;track.setAttribute('aria-label','已处理文件进度');progress.append(element('span','',(result.processed||0)+' / '+(result.total??'—')),track,element('small','','匹配 '+(result.matched||0)+' · 待确认 '+(result.review||0)+' · 跳过 '+(result.skipped||0)+' · 失败 '+(result.failed||0)));
        }else progress.append(element('small','',resultText(job)));
        const time=element('td','scrape-time-cell',dateText(job.created_at));time.title=dateText(job.created_at);
        const note=element('td','scrape-note-cell');if(job.result_code&&job.result_code!=='completed')note.append(element('span','error-message',job.result_code==='execution_failed'&&job.kind!=='scrape'?'旧任务未保存具体异常':scrapeErrorText(job.result_code)));
        else note.append(element('span','',job.kind==='scrape'?'并发 '+(job.payload.concurrency||1)+' · '+(job.payload.providers||['tmdb']).map(p=>metadataProviderNames[p]||p).join(' → '):job.status==='running'?'正在遍历目录':'目录索引任务'));
        if(job.status==='queued')note.append(element('small','muted','最早执行 '+dateText(job.available_at)));
        const actions=element('td','scrape-actions-cell');actions.append(scrapeJobActions(job,true));tr.append(checkCell,source,path,status,progress,time,note,actions);return tr;
    }));
    if(!data.jobs.length){const tr=element('tr'),td=element('td','scrape-empty','当前筛选条件下暂无任务');td.colSpan=8;tr.append(td);byId('catalog-job-list').append(tr);}
    const filteredTotal=data.total??data.jobs.length;byId('catalog-job-page').textContent='第 '+(Math.floor(catalogOffset/scrapeView.jobLimit)+1)+' 页 · 共 '+filteredTotal+' 个任务';byId('catalog-job-prev').disabled=catalogOffset===0;byId('catalog-job-next').disabled=catalogOffset+data.jobs.length>=filteredTotal;
    syncScrapeSelection();byId('scrape-task-scroll').scrollTop=scroll;restoreCatalogFocus(focus);
    if(!scrapeView.selected&&data.jobs.length)return selectScrapeJob(data.jobs[0],false);if(scrapeView.selected)return loadScrapeDetail(true);resetScrapeDetail();
}
function selectScrapeJob(job,open=true){const changed=scrapeView.selected!==job.id;scrapeView.selected=job.id;if(changed){scrapeView.detail=null;scrapeView.itemStatus='';scrapeView.itemQuery='';scrapeView.itemOffset=0;scrapeView.before=0;scrapeView.events=[];scrapeView.expanded.clear();byId('scrape-item-search').value='';byId('scrape-follow').checked=true;byId('scrape-item-list').replaceChildren(element('p','scrape-empty','正在读取明细…'));}if(open)byId('scraping-section').classList.add('show-detail');for(const row of byId('catalog-job-list').querySelectorAll('[data-job-id]')){const selected=Number(row.dataset.jobId)===job.id;row.classList.toggle('selected',selected);row.setAttribute('aria-selected',String(selected));}return loadScrapeDetail();}
function resetScrapeDetail(){byId('scrape-item-list').classList.remove('catalog-terminal');if(byId('scrape-console-tools'))byId('scrape-console-tools').hidden=true;byId('scrape-detail-title').textContent='子项进度';byId('scrape-detail-path').textContent='在左侧选择任务，查看逐个文件的处理阶段与报错';for(const id of ['scrape-detail-badge','scrape-detail-actions','scrape-detail-summary'])byId(id).replaceChildren();for(const id of ['scrape-item-tools','scrape-item-footer','scrape-log-footer'])byId(id).hidden=true;byId('scrape-detail-error').hidden=true;byId('scrape-item-list').replaceChildren(element('p','scrape-empty','尚未选择任务'));}
async function loadScrapeDetail(silent=false){
    if(page!=='scraping'||!currentUser||!scrapeView.selected||document.hidden)return;
    const id=scrapeView.selected,identity=currentUser,version=++scrapeView.version,mode=scrapeView.mode;
    if(silent&&byId('scrape-follow').checked&&mode==='items')scrapeView.itemOffset=0;
    const params=mode==='items'?new URLSearchParams({limit:scrapeView.itemLimit,offset:scrapeView.itemOffset,status:scrapeView.itemStatus,q:scrapeView.itemQuery}):new URLSearchParams({limit:50,...(scrapeView.before?{before:scrapeView.before}:{})});
    try{
        const [detail,data]=await Promise.all([request('/api/v1/admin/catalog/jobs/'+id),request('/api/v1/admin/catalog/jobs/'+id+'/'+(mode==='items'?'items':'events')+'?'+params)]);
        if(version!==scrapeView.version||id!==scrapeView.selected||identity!==currentUser||page!=='scraping')return;
        const focused=catalogFocus();
        scrapeView.detail=detail.job;const job={...scrapeView.jobs.find(j=>j.id===id),...detail.job},scroll=byId('scrape-detail-pane').scrollTop;byId('scrape-detail-error').hidden=true;
        byId('scrape-detail-title').textContent='子项进度 · #'+id;byId('scrape-detail-badge').replaceChildren(scrapeBadge(job.status));byId('scrape-detail-path').textContent=scrapeDescription(job);byId('scrape-detail-path').title=scrapeDescription(job);byId('scrape-detail-actions').replaceChildren(scrapeJobActions(job));
        const summary=byId('scrape-detail-summary');summary.replaceChildren(element('p','',resultText(job)));
        if(job.kind==='scrape')summary.append(element('small','muted','并发 '+(job.payload.concurrency||1)+' · 第 '+(job.attempts||0)+' 次执行 · '+(job.payload.providers||['tmdb']).map(p=>metadataProviderNames[p]||p).join(' → ')));
        if(job.result_code&&job.result_code!=='completed')summary.append(element('p','error-message',scrapeErrorText(job.result_code)));
        const scan=job.result?.error;if(scan)summary.append(element('p','muted','阶段 '+({read_root:'读取根目录',read_directory:'读取子目录',stage_files:'暂存索引',apply_index:'更新索引'}[scan.stage]||scan.stage)+(scan.folder_id?' · 目录 ID '+scan.folder_id:'')+(scan.database_code?' · 数据库代码 '+scan.database_code:'')));
        for(const key of ['items','logs'])byId('scrape-mode-'+key).setAttribute('aria-pressed',String(key===mode));
        byId('scrape-item-tools').hidden=mode!=='items'||job.kind!=='scrape';byId('scrape-item-footer').hidden=mode!=='items'||job.kind!=='scrape';byId('scrape-log-footer').hidden=mode!=='logs';
        byId('scrape-console-tools').hidden=mode!=='logs';byId('scrape-item-list').classList.toggle('catalog-terminal',mode==='logs');
        if(mode==='items')renderScrapeItems(data,detail.counts,job);else renderScrapeEvents(data);
        if(mode==='logs'&&byId('scrape-console-follow').checked&&!scrapeView.before){byId('scrape-item-list').scrollTop=byId('scrape-item-list').scrollHeight;}byId('scrape-detail-pane').scrollTop=scroll;restoreCatalogFocus(focused);
    }catch(error){if(version!==scrapeView.version||identity!==currentUser||page!=='scraping')return;if(error.status===401||error.status===403){showLogin(error.message);return;}byId('scrape-detail-error').hidden=false;byId('scrape-detail-error').textContent='明细暂未更新：'+error.message;}
}
function renderScrapeItems(data,rawCounts,job){
    const counts=Object.fromEntries((rawCounts||[]).map(c=>[c.status,Number(c.count)]));byId('scrape-item-tabs').replaceChildren(...[['','全部'],['running','处理中'],['queued','排队'],['completed','完成'],['review','待确认'],['failed','失败'],['skipped','跳过']].map(([value,label])=>{const button=element('button','',label+' '+(value?counts[value]||0:Object.values(counts).reduce((n,x)=>n+x,0)));button.type='button';button.setAttribute('aria-pressed',String(scrapeView.itemStatus===value));button.addEventListener('click',()=>{scrapeView.itemStatus=value;scrapeView.itemOffset=0;loadScrapeDetail();});return button;}));
    byId('scrape-item-list').replaceChildren(...data.items.map(item=>{
        const card=element('article','scrape-file '+item.status),heading=element('div','scrape-file-heading');heading.append(scrapeBadge(item.status,true),element('time','',dateText(item.updated_at)));
        const path=element('strong','scrape-file-name',item.filename.split(/[\\/]/).at(-1)||item.filename);path.title=item.filename;
        const stage=element('p','scrape-file-stage',(item.provider?(metadataProviderNames[item.provider]||item.provider)+' · ':'')+(scrapePhases[item.phase]||item.phase));card.append(heading,path,stage);
        if(item.matched_title)card.append(element('p','scrape-match-title',item.matched_title));if(item.error_code)card.append(element('p','error-message',scrapeErrorText(item.error_code)));
        const extra=element('details','scrape-file-extra');extra.open=scrapeView.expanded.has(item.item_id);extra.addEventListener('toggle',()=>{if(extra.open)scrapeView.expanded.add(item.item_id);else scrapeView.expanded.delete(item.item_id);});extra.append(element('summary','','详情'),element('p','',item.filename),element('p','muted','媒体 #'+item.item_id+' · 第 '+item.attempt+' 次执行'+(item.error_code?' · '+item.error_code:'')));
        const copy=catalogButton('复制详情','copy-item-'+item.item_id,async()=>{try{await navigator.clipboard.writeText([item.filename,scrapePhases[item.phase]||item.phase,item.error_code||''].filter(Boolean).join('\n'));notify('文件详情已复制');}catch{notify('复制失败，请展开详情后手动复制');}});extra.append(copy);card.append(extra);return card;
    }));
    if(!data.items.length)byId('scrape-item-list').append(element('p','scrape-empty',job.kind!=='scrape'?'目录扫描的执行情况请查看“执行日志”。':job.status==='queued'?'任务尚未分配文件，开始执行后显示逐文件进度。':job.attempts===0?'尚无文件处理记录。':'当前筛选下暂无文件记录。旧版本任务未记录的明细无法补回。'));
    byId('scrape-item-page').textContent='第 '+(Math.floor(scrapeView.itemOffset/scrapeView.itemLimit)+1)+' 页 · '+data.total+' 条';byId('scrape-item-prev').disabled=scrapeView.itemOffset===0;byId('scrape-item-next').disabled=scrapeView.itemOffset+data.items.length>=data.total;
}
function renderScrapeEvents(data){
    scrapeView.events=data.events;fillCatalogTerminal(byId('scrape-item-list'),data.events);byId('scrape-log-older').disabled=data.events.length<50;byId('scrape-log-latest').disabled=!scrapeView.before;
}
function clearScrapeWorkspace(){scrapeView.version++;scrapeView.selected=0;scrapeView.detail=null;scrapeView.jobs=[];scrapeView.events=[];scrapeView.expanded.clear();scrapeView.checked.clear();syncScrapeSelection();scrapeView.itemStatus='';scrapeView.itemQuery='';scrapeView.itemOffset=0;scrapeView.before=0;byId('scrape-search').value='';byId('scrape-item-search').value='';byId('scrape-source').value='';byId('scrape-status-tabs').replaceChildren();byId('scraping-section').classList.remove('show-detail');resetScrapeDetail();}
setupScrapeWorkspace();
