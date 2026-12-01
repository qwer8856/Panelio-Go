'use strict';
let catalogData = {libraries:[],sources:[]};
let catalogFolder={source:0,directory:''},catalogFolderData=null;
let catalogOffset = 0, strmOffset = 0, catalogAction = null, catalogBusy = false, catalogDialogVersion = 0;
const catalogStatuses = {queued:'排队',running:'运行中',paused:'暂停',completed:'已完成',failed:'失败',cancelled:'已取消'};
const metadataStatuses = {unmatched:'未匹配',pending:'处理中',matched:'已匹配',review:'待人工确认',failed:'失败'};
const catalogKinds = {scan_full:'全量扫描',scan_incremental:'增量扫描',scrape:'元数据刮削'};
const scanErrorMessages={scan_execution_failed:'扫描失败，请查看错误代码与容器日志',scan_source_unavailable:'媒体库或来源已停用、移除',source_directory_invalid:'云盘文件夹 ID 无效',scan_directory_missing:'本地来源目录不存在',scan_directory_denied:'没有读取本地目录的权限',scan_timeout:'扫描请求超时',scan_interrupted:'扫描被中断',scan_database_failed:'媒体索引写入或数据库事务失败',drive_access_denied:'Google 拒绝读取目录，请检查授权与目录权限',drive_folder_not_found:'Google 目录不存在或账号无权访问',drive_rate_limited:'Google API 限流，稍后自动重试',drive_connection_failed:'无法连接 Google Drive，请检查服务器网络或代理',drive_incomplete_search:'Google 返回的目录不完整，已保留原索引',drive_invalid_response:'Google 返回的目录数据无效',drive_pagination_loop:'Google 目录分页异常',google_drive_not_configured:'Google Drive 尚未启用',google_oauth_token_rejected:'Google 刷新令牌失效，请重新授权',google_oauth_client_rejected:'Google OAuth Client ID 或 Secret 被拒绝',google_oauth_authorization_rejected:'Google OAuth 授权被拒绝',google_oauth_quota_limited:'Google OAuth 请求受限'};
Object.assign(errorMessages,{
    invalid_scrape_concurrency:'刮削并发数必须为 1–20 的整数',invalid_catalog_folder:'目录无效，请重新选择媒体来源或上级目录',
    catalog_state_conflict:'记录已变化、任务已存在或当前状态不允许操作，请刷新后重试',
    invalid_library:'请检查媒体库名称与类型',invalid_source:'请填写媒体根目录内的规范相对路径',
    source_directory_unavailable:'本地子目录不存在或无法读取',tmdb_not_configured:'请先配置 TMDB 读取令牌',
    strm_not_configured:'请先配置公开 HTTPS 地址',invalid_metadata_match:'请检查 TMDB ID、类型及季集信息',
    invalid_strm_export:'请检查媒体库、普通账号 ID 与有效天数（1–30 天）',
    strm_library_empty:'媒体库没有可用文件',strm_export_too_large:'单次最多导出 10000 个文件，请拆分媒体库',
    strm_metadata_too_large:'NFO 总大小超过 16 MiB，请拆分媒体库或关闭附带 NFO',
    strm_encryption_not_configured:'请先配置稳定的传输加密密钥，以加密保存 STRM 播放地址',strm_content_unavailable:'STRM 内容无法读取，请检查传输加密密钥是否与生成时一致'
});
function clearCatalogUI() {
    catalogFolder={source:0,directory:''};catalogFolderData=null;
    catalogDialogVersion++;catalogAction = null;catalogOffset = 0;strmOffset = 0;catalogData = {libraries:[],sources:[]};
    for (const id of ['library-list','catalog-job-list','strm-list','catalog-fields']) byId(id).replaceChildren();
    byId('catalog-dialog').close();byId('catalog-form-error').textContent = '';
    byId('media-library').replaceChildren(new Option('全部媒体库',''));delete byId('media-library').dataset.options;
    for (const id of ['media-state','catalog-job-status','catalog-job-kind']) byId(id).value = '';
}
function catalogButton(title,key,action) {
    const button = element('button','button small',title);button.type = 'button';button.dataset.catalogFocus = key;button.addEventListener('click',action);return button;
}
function catalogFocus() { return document.activeElement?.dataset.catalogFocus; }
function restoreCatalogFocus(key) { if (key) [...document.querySelectorAll('[data-catalog-focus]')].find(node => node.dataset.catalogFocus === key)?.focus({preventScroll:true}); }
function libraryOptions() { return catalogData.libraries.filter(item => item.enabled).map(item => [String(item.id),item.name]); }
function catalogCards(cards) { byId('summary').replaceChildren(...cards.map(summaryCard)); }
function renderLibraryOverview() {
    byId('catalog-overview').replaceChildren(...catalogData.libraries.map(item => {
        const tile = element('a','library-tile');tile.href = '#media';
        tile.append(icon('disk'),element('strong','',item.name),element('p','muted',item.item_count + ' 个关联文件'),element('span','badge ' + (item.enabled ? 'success' : ''),item.enabled ? '启用' : '停用'));return tile;
    }));
}
function renderCatalogMedia(counters) {
    const focus = catalogFocus();const select = byId('media-library');const previous = select.value;
    const options = [['','全部媒体库'],...catalogData.libraries.map(item => [String(item.id),item.name])];
    if (select.dataset.options !== JSON.stringify(options)) { select.replaceChildren(...options.map(([value,title]) => new Option(title,value)));select.value = options.some(([value]) => value === previous) ? previous : '';select.dataset.options = JSON.stringify(options); }
    byId('library-list').replaceChildren(...catalogData.libraries.filter(library=>!byId('media-library').value||String(library.id)===byId('media-library').value).map(library => {
        const card = element('article','catalog-library');const heading = element('div','catalog-row-heading');
        heading.append(element('h3','',library.name),element('span','badge ' + (library.enabled ? 'success' : ''),library.enabled ? '启用' : '停用'));
        card.append(heading,element('p','muted',({mixed:'混合媒体',movie:'电影',tv:'剧集'})[library.media_type] + ' · ' + library.item_count + ' 个关联文件'),catalogButton('编辑媒体库','library-' + library.id,() => openLibraryForm(library)));
        const scanActions=element('div','inline-actions library-scan-actions');
        for(const kind of ['scan_full','scan_incremental']){const button=catalogButton(kind==='scan_full'?'扫描此媒体库':'增量扫库',kind+'-library-'+library.id,()=>scanMediaLibraries(library.id,kind));button.disabled=!library.enabled;scanActions.append(button);}
        const generate=catalogButton('生成 STRM','library-strm-'+library.id,()=>openLibrarySTRM(library.id));generate.disabled=!library.enabled||!library.item_count||!catalogData.strm_configured||!catalogData.strm_database_ready;scanActions.append(generate);
        const scrape=catalogButton('刮削媒体库','library-scrape-'+library.id,()=>openLibraryScrape(library.id));scrape.disabled=!library.enabled||!library.item_count;scanActions.append(scrape);
        scanActions.append(catalogButton('添加来源','add-source-'+library.id,()=>openSourceForm(null,library.id)));card.append(scanActions,element('p','muted','Emby 客户端通过面板节点线路访问此媒体库。'));
        const sources = catalogData.sources.filter(item => item.library_id === library.id);
        for (const source of sources) {
            const row = element('div','catalog-source');row.append(element('strong','',source.name),element('p','muted',(source.kind==='google_drive'?'Google Drive · ':'本地磁盘 · ')+source.root_path + ' · ' + (source.enabled ? '启用' : '停用')),element('p','muted','最近扫描：' + dateText(source.last_scan_at)));
            const actions = element('div','inline-actions');
            for (const kind of ['scan_full','scan_incremental']) { const button = catalogButton(catalogKinds[kind],kind + '-' + source.id,() => catalogMutate('/api/v1/admin/catalog/jobs','POST',{kind,source_id:source.id}));button.disabled = !library.enabled || !source.enabled;actions.append(button); }
            actions.append(catalogButton('编辑','source-' + source.id,() => openSourceForm(source)));row.append(actions);card.append(row);
        }
        if (!sources.length) card.append(element('p','muted','尚未添加来源目录'));return card;
    }));
    byId('media-count').textContent = '本页 ' + media.length + ' 个文件';
    byId('media-list').replaceChildren(...media.map(item => {
        const tile = element('article','media-tile');tile.append(icon('media'),element('h3','',item.matched_title || item.title));
        if (/^\/[a-zA-Z0-9_.-]+$/.test(item.poster_path || '')) { const poster = element('img','catalog-poster');poster.src = 'https://image.tmdb.org/t/p/w342' + item.poster_path;poster.loading = 'lazy';poster.alt = item.matched_title || item.title;tile.prepend(poster); }
        if (item.matched_title) tile.append(element('p','muted',item.title));
        for(const location of item.locations||[])tile.append(element('p','media-location',location.source_name+' / '+(location.directory||'根目录')));
        tile.append(element('p','',formatBytes(item.size_bytes)),element('span','badge ' + (item.metadata_state === 'matched' ? 'success' : ''),metadataStatuses[item.metadata_state]));
        const actions = element('div','inline-actions');actions.append(catalogButton('查看资料','details-' + item.id,() => showMetadata(item)));
        const match = catalogButton('指定 TMDB','match-' + item.id,() => openMatchForm(item));match.disabled = !catalogData.tmdb_configured;actions.append(match);tile.append(actions);return tile;
    }));
    if (!media.length) byId('media-list').append(element('p','empty','暂无匹配的媒体文件'));
    byId('media-page').textContent = '第 ' + (offsets.media/pageSize+1) + ' 页';byId('media-prev').disabled = offsets.media === 0;byId('media-next').disabled = media.length < pageSize;
    catalogCards([['媒体库 / 来源',counters.libraries + ' / ' + counters.sources,'按实际配置统计','disk'],['可用文件',summary.item_count,'重叠来源共享文件身份','media'],['已匹配 / 待确认',counters.matched + ' / ' + counters.review,'TMDB 元数据状态','search','#scraping'],['扫描排队 / 运行',summary.pending_scans,'目录扫描任务','tasks','#scraping']]);restoreCatalogFocus(focus);
}
function resultText(job) {
    const result = job.result || {};
    return job.kind === 'scrape' ? '处理 ' + (result.processed || 0) + ' · 匹配 ' + (result.matched || 0) + ' · 待确认 ' + (result.review || 0) + ' · 跳过 ' + (result.skipped || 0) :
        '发现 ' + (result.seen || 0) + ' · 新增 ' + (result.added || 0) + ' · 变化 ' + (result.changed || 0) + ' · 消失 ' + (result.missing || 0) + ' · 未变化 ' + (result.unchanged || 0);
}
function renderCatalogJobs(data,counters) {
    const focus = catalogFocus();byId('tmdb-caption').textContent = '支持 TMDB / TVDB / 豆瓣 / 本地 NFO；按选定顺序回退，歧义保留待确认';
    byId('scrape-add').disabled = !(catalogData.metadata_providers||[]).some(p=>p.configured) || !libraryOptions().length;
    byId('catalog-job-list').replaceChildren(...data.jobs.map(job => {
        const row = element('article','catalog-job');const heading = element('div','catalog-row-heading');const badge = element('span','badge ' + ({completed:'success',failed:'danger',running:'blue'}[job.status] || ''),catalogStatuses[job.status]);
        if (job.status === 'running') { badge.prepend(icon('refresh'));badge.classList.add('is-loading'); }
        heading.append(element('strong','', '#' + job.id + ' ' + catalogKinds[job.kind]),badge);
        const source = catalogData.sources.find(item => item.id === job.payload.source_id);const library = catalogData.libraries.find(item => item.id === job.payload.library_id);
        row.append(heading,element('p','muted',source?.name || library?.name || '媒体项 #' + job.payload.item_id),element('p','',resultText(job)),element('p','muted',dateText(job.created_at) + ' · 已尝试 ' + job.attempts + ' 次'));
        if(job.kind==='scrape')row.append(element('p','muted','并发 '+(job.payload.concurrency||1)+' · 来源顺序 '+(job.payload.providers||['tmdb']).map(p=>metadataProviderNames[p]||p).join(' → ')));
        if(job.kind!=='scrape'&&job.result_code&&job.result_code!=='completed'){row.append(element('p','error-message',scanErrorMessages[job.result_code]||'旧任务未保存具体异常，请新建扫描任务获取详细原因'));const detail=job.result?.error;if(detail)row.append(element('p','muted','错误代码：'+job.result_code+' · 阶段：'+({read_root:'读取根目录',read_directory:'读取子目录',stage_files:'暂存索引',apply_index:'更新索引'}[detail.stage]||detail.stage)+(detail.folder_id?' · 目录 ID：'+detail.folder_id:'')+(detail.database_code?' · 数据库代码：'+detail.database_code:'')));}
        if (job.kind==='scrape' && job.result_code && job.result_code !== 'completed') row.append(element('p','error-message',({tvdb_rate_limited:'TVDB 限流，等待后重试',douban_rate_limited:'豆瓣接口限流，等待后重试',tvdb_access_denied:'TVDB 授权失败，请检查 Key / PIN',douban_access_denied:'豆瓣兼容接口授权失败',tvdb_connection_failed:'TVDB 连接失败',douban_connection_failed:'豆瓣兼容接口连接失败',nfo_invalid_response:'NFO 格式无效或含不支持的 XML 声明',nfo_read_failed:'NFO 无法读取',tmdb_rate_limited:'TMDB 限流，等待后重试',tmdb_access_denied:'TMDB 拒绝访问，请核对读取令牌',tmdb_connection_failed:'TMDB 连接失败',tmdb_not_found:'TMDB 未找到指定作品',worker_interrupted:'任务中断，重试次数已耗尽'})[job.result_code] || '执行失败，请核对来源与配置'));
        if (job.status === 'queued') row.append(element('p','muted','最早执行：' + dateText(job.available_at)));
        const actions = element('div','inline-actions');
        for (const action of ({queued:['pause','cancel'],running:['pause','cancel'],paused:['resume','cancel'],failed:['retry']}[job.status] || [])) actions.append(catalogButton(({pause:'暂停',cancel:'取消',resume:'继续',retry:'重试'})[action],job.id + '-' + action,() => catalogMutate('/api/v1/admin/catalog/jobs/' + job.id + '/control','POST',{action})));
        row.append(actions);return row;
    }));
    if (!data.jobs.length) byId('catalog-job-list').append(element('p','empty','暂无符合条件的任务'));
    byId('catalog-job-page').textContent = '第 ' + (catalogOffset/pageSize+1) + ' 页';byId('catalog-job-prev').disabled = catalogOffset === 0;byId('catalog-job-next').disabled = data.jobs.length < pageSize;
    catalogCards([['已匹配文件',counters.matched,'结构化资料存 PostgreSQL','media'],['待人工确认',counters.review,'无唯一匹配时保留原资料','search','#media'],['刮削排队 / 运行',counters.scrape_active,'支持暂停和断点继续','tasks'],['刮削失败',counters.scrape_failed,'最终失败的任务','shield']]);restoreCatalogFocus(focus);
}
function renderSTRM(data,counters) {
    const focus = catalogFocus();byId('strm-add').disabled = !catalogData.strm_configured||!catalogData.strm_database_ready;
    const preparations=(data.jobs||[]).map(job=>{
        const row=element('article','catalog-job');const heading=element('div','catalog-row-heading');heading.append(element('strong','',(job.payload.strm_export.skip_scrape?'生成 STRM #':'刮削并生成 STRM #')+job.id+' · '+job.library_name),element('span','badge '+(job.status==='completed'?'success':''),job.status==='completed'?'已生成并入库':catalogStatuses[job.status]));
        row.append(heading,element('p','',job.username+' · '+(job.payload.providers||[]).map(p=>metadataProviderNames[p]||p).join(' → ')),element('p','muted',resultText(job)),element('p','muted',dateText(job.created_at)));
        if(job.status==='queued')row.append(element('p','muted','最早执行：'+dateText(job.available_at)));
        if(job.result_code && job.result_code!=='completed')row.append(element('p','notice','任务暂未完成，可在刮削任务查看具体原因；上游限流会等待后重试。'));
        const actions=element('div','inline-actions');
        if(job.status==='completed')row.append(element('p','success-message','已保存 '+(job.result.generated||0)+' 个 STRM 到 PostgreSQL，记录 #'+job.result.export_id));
        for(const action of ({queued:['pause','cancel'],running:['pause','cancel'],paused:['resume','cancel'],failed:['retry']}[job.status]||[]))actions.append(catalogButton(({pause:'暂停',cancel:'取消',resume:'继续',retry:'重试'})[action],'strm-job-'+job.id+'-'+action,()=>catalogMutate('/api/v1/admin/catalog/jobs/'+job.id+'/control','POST',{action})));
        row.append(actions);return row;
    });
    byId('strm-list').replaceChildren(...preparations,...data.exports.map(item => {
        const row = element('article','catalog-job');const heading = element('div','catalog-row-heading');heading.append(element('strong','', '#' + item.id + ' ' + item.library_name),element('span','badge ' + (item.inactive ? '' : 'success'),item.revoked ? '已撤销' : item.inactive ? '已失效' : '有效'));
        row.append(heading,element('p','',item.username + ' · 到期：' + dateText(item.expires_at)),element('p','muted','创建：' + dateText(item.created_at)));
        if(item.job_id){row.append(element('p','muted','数据库已保存 '+item.generated_count+' 个 STRM'));row.append(catalogButton('查看文件','strm-files-'+item.id,()=>showSTRMFiles(item)));if(!item.inactive)row.append(catalogButton('可选导出 ZIP','strm-download-'+item.id,()=>exportStoredSTRM(item.id)));}
        if (!item.revoked) row.append(catalogButton('撤销播放授权','revoke-' + item.id,() => catalogMutate('/api/v1/admin/strm/exports/' + item.id,'DELETE')));return row;
    }));
    if (!catalogData.strm_configured) byId('strm-list').prepend(element('p','notice','请在系统配置保存公开 HTTPS 地址后创建 STRM 导出。'));
    if (!catalogData.strm_database_ready) byId('strm-list').prepend(element('p','notice','保存 STRM 需要配置稳定的 PANELIO_MEDIA_TRANSFER_KEY 加密密钥。'));
    if (!data.exports.length&&!preparations.length) byId('strm-list').append(element('p','empty','暂无导出记录'));
    byId('strm-page').textContent = '第 ' + (strmOffset/pageSize+1) + ' 页';byId('strm-prev').disabled = strmOffset === 0;byId('strm-next').disabled = data.exports.length < pageSize&&preparations.length < pageSize;
    catalogCards([['有效期内授权',counters.exports_valid,'账号与媒体库访问仍实时核验','shield'],['已到期',counters.exports_expired,'重新导出后替换原文件','clock'],['已撤销',counters.exports_revoked,'后续请求将被拒绝','tasks'],['可用文件',summary.item_count,'单次导出最多 10000 个文件','media']]);restoreCatalogFocus(focus);
}
function openCatalogForm(title,fields,action,hint) {
    if (catalogBusy) return;byId('catalog-dialog').classList.remove('media-details-dialog','media-editor-dialog');catalogDialogVersion++;catalogAction = action;byId('catalog-dialog-title').textContent = title;byId('catalog-form-error').textContent = '';
    byId('catalog-fields').replaceChildren(...fields.map(field => {
        const label = element('label','',field.label);const input = element(field.options ? 'select' : 'input');input.name = field.key;
        if (field.options) input.append(...field.options.map(([value,title]) => new Option(title,value)));
        else { input.type = field.type || 'text';input.maxLength = field.maxLength || 128;if (field.min !== undefined) input.min = field.min;if (field.max !== undefined) input.max = field.max; }
        input.required = field.required !== false;
        if (field.type === 'checkbox') { label.classList.add('catalog-checkbox');input.required = false;input.checked = Boolean(field.value); }
        else if (field.value !== undefined) input.value = field.value;
        label.append(input);return label;
    }));
    if (hint) byId('catalog-fields').append(element('p','muted full-width',hint));
    byId('catalog-save').hidden = false;byId('catalog-save').disabled = false;byId('catalog-dialog').showModal();
}
const catalogJSON = (method,body) => ({method,headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});
function openLibraryForm(item) {
    const fields = [{key:'name',label:'媒体库名称',value:item?.name || ''}];
    fields.push(item ? {key:'enabled',label:'启用媒体库',type:'checkbox',value:item.enabled} : {key:'media_type',label:'媒体类型',options:[['mixed','混合媒体'],['movie','电影'],['tv','剧集']]});
    if(!item)fields.push({key:'kind',label:'存储来源',options:[['local','本地目录'],['google_drive','Google Drive 文件夹']]},{key:'root_path',label:'目录路径 / 云盘文件夹 ID',value:'.',required:false,maxLength:2048});
    openCatalogForm(item ? '编辑媒体库' : '新建媒体库',fields,data => request('/api/v1/admin/libraries' + (item ? '/' + item.id : ''),catalogJSON(item ? 'PATCH' : 'POST',{name:data.get('name'),...(item ? {enabled:data.has('enabled'),revision:item.revision} : {media_type:data.get('media_type'),source:{kind:data.get('kind'),root_path:data.get('root_path')}})})), '启用的媒体库会显示在 Emby 客户端中。创建后可单库扫描，或一次扫描所有媒体库。');
    if(!item){const kind=byId('catalog-fields').querySelector('[name=kind]'),root=byId('catalog-fields').querySelector('[name=root_path]');kind.addEventListener('change',()=>{root.value=kind.value==='local'?'.':'';root.placeholder=kind.value==='local'?'媒体根目录内的相对路径':'留空使用 Google Drive 默认文件夹';});}
    if(!item)attachLibrarySourcePicker(true);
    if(typeof styleMediaEditor==='function')styleMediaEditor('library',item);
}
function openSourceForm(item,libraryID) {
    const fields = [{key:'name',label:'来源名称',value:item?.name || ''}];
    if (item) fields.push({key:'enabled',label:'启用来源',type:'checkbox',value:item.enabled});else fields.push({key:'library_id',label:'所属媒体库',options:libraryOptions()},{key:'kind',label:'存储来源',options:[['local','本地目录'],['google_drive','Google Drive 文件夹']]},{key:'root_path',label:'目录路径 / Drive 文件夹 ID',value:'.',maxLength:2048,required:false});
    openCatalogForm(item ? '编辑来源' : '添加媒体来源',fields,data => request('/api/v1/admin/sources' + (item ? '/' + item.id : ''),catalogJSON(item ? 'PATCH' : 'POST',{name:data.get('name'),...(item ? {enabled:data.has('enabled'),revision:item.revision} : {library_id:Number(data.get('library_id')),kind:data.get('kind'),root_path:data.get('root_path')})})),item ? '更换来源类型请添加新来源，确认扫描完成后停用旧来源。' : '本地目录填挂载根目录内的相对路径；Google Drive 留空使用已配置的默认文件夹，或填写文件夹 ID。文件夹扫描递归到子目录，支持分页与分批入库。');
    if(!item){const kind=byId('catalog-fields').querySelector('[name=kind]'),root=byId('catalog-fields').querySelector('[name=root_path]');const update=()=>{if(kind.value==='google_drive'){root.value='';root.placeholder='留空使用 Google Drive 默认文件夹，或填文件夹 ID';root.closest('label').firstChild.textContent='Drive 文件夹 ID';}else{root.value='.';root.placeholder='例如 .、Movies 或 TV';root.closest('label').firstChild.textContent='媒体根目录内的相对路径';}};kind.addEventListener('change',update);update();}
    if(!item&&libraryID)byId('catalog-fields').querySelector('[name=library_id]').value=String(libraryID);
    if(!item)attachLibrarySourcePicker(true);
    if(typeof styleMediaEditor==='function')styleMediaEditor('source',item);
}

async function scanMediaLibraries(libraryID,kind='scan_full'){
    if(catalogBusy)return;catalogBusy=true;const identity=currentUser;
    try{const result=await request('/api/v1/admin/libraries/'+(libraryID?libraryID+'/':'')+'scan',catalogJSON('POST',{kind}));if(currentUser!==identity)return;await loadPage();notify('已加入 '+result.queued+' 个来源扫描任务'+(result.already_active?'，'+result.already_active+' 个来源已有扫描任务':'')+(result.sources===0?'。请先添加启用的来源目录。':''));}
    catch(error){if(currentUser===identity)notify(error.message);}
    finally{catalogBusy=false;}
}
function openMatchForm(item) {
    openCatalogForm('指定 TMDB 匹配',[{key:'tmdb_id',label:'TMDB 作品 ID',type:'number',min:1,value:item.tmdb_id || ''},{key:'media_type',label:'类型',options:[['movie','电影'],['tv','剧集']],value:item.media_type || 'movie'},{key:'season',label:'季（特别篇为 0）',type:'number',min:0,max:999,required:false,value:item.season ?? ''},{key:'episode',label:'集',type:'number',min:1,max:9999,required:false,value:item.episode ?? ''}],data => {
        const input = {tmdb_id:Number(data.get('tmdb_id')),media_type:data.get('media_type'),revision:item.metadata_revision};
        if (data.get('season') !== '' || data.get('episode') !== '') { if (data.get('season') === '' || data.get('episode') === '') throw new Error('季和集需要一起填写');input.season = Number(data.get('season'));input.episode = Number(data.get('episode')); }
        return request('/api/v1/admin/items/' + item.id + '/match',catalogJSON('POST',input));
    },'人工匹配将锁定，自动刮削不会覆盖。原媒体文件保持原状。');
}
async function showMetadata(item) {
    const identity = currentUser, version = ++catalogDialogVersion, requestedPage = page;
    try {
        const data = await request('/api/v1/items/' + item.id + '/metadata');if (identity !== currentUser || version !== catalogDialogVersion || requestedPage !== page) return;
        catalogAction = null;byId('catalog-dialog-title').textContent = item.matched_title || item.title;
        if(typeof renderMediaDetails==='function'){renderMediaDetails(item,data);return;}
        const nodes = [element('p','full-width','状态：' + metadataStatuses[data.state])];const doc = data.metadata;
        if (doc) { nodes.push(element('p','full-width',(data.provider||'tmdb').toUpperCase()+' #' + doc.id + ' · ' + (doc.release_date || doc.first_air_date || '日期未知')),element('p','full-width',doc.overview || '暂无简介'),element('p','full-width',(doc.genres || []).map(item => item.name).join(' / ')),element('p','full-width',(doc.credits?.cast || []).slice(0,12).map(item => item.name).join('、')));if (data.episode) nodes.push(element('p','full-width',data.episode.name + '：' + (data.episode.overview || '暂无单集简介'))); } else nodes.push(element('p','muted full-width','尚未保存匹配资料'));
        byId('catalog-fields').replaceChildren(...nodes);byId('catalog-form-error').textContent = '';byId('catalog-save').hidden = true;byId('catalog-dialog').showModal();
    } catch (error) { if (identity === currentUser) notify(error.message); }
}
async function catalogMutate(url,method,body) {
    if (catalogBusy) return;catalogBusy = true;const identity = currentUser;
    try { await request(url,body ? catalogJSON(method,body) : {method});if (identity === currentUser) await loadPage(); }
    catch (error) { if (identity === currentUser) { if (error.status === 401) showLogin(error.message);else notify(error.message); } }
    finally { catalogBusy = false; }
}
byId('catalog-form').addEventListener('submit',async event => {
    event.preventDefault();if (catalogBusy || !catalogAction) return;catalogBusy = true;const identity = currentUser, action = catalogAction;const data = new FormData(event.currentTarget);
    byId('catalog-save').disabled = true;byId('catalog-form-error').textContent = '';
    try { await action(data);if (identity === currentUser) { byId('catalog-dialog').close();await loadPage(); } }
    catch (error) { if (identity === currentUser) { if (error.status === 401) showLogin(error.message);else byId('catalog-form-error').textContent = error.message; } }
    finally { catalogBusy = false;byId('catalog-save').disabled = false; }
});
function closeCatalogDialog() { if (!catalogBusy) { catalogDialogVersion++;catalogAction = null;byId('catalog-dialog').close(); } }
for (const id of ['catalog-dialog-close','catalog-dialog-cancel']) byId(id).addEventListener('click',closeCatalogDialog);
byId('catalog-dialog').addEventListener('cancel',event => { if (catalogBusy) event.preventDefault();else catalogDialogVersion++; });
byId('library-add').addEventListener('click',() => openLibraryForm());byId('source-add').addEventListener('click',() => openSourceForm());
function openLibraryScrape(libraryID){openCatalogForm('新建刮削任务',[{key:'library_id',label:'媒体库',options:libraryOptions()},{key:'concurrency',label:'刮削并发数（1–20）',type:'number',min:1,max:20,value:catalogData.scrape_concurrency||1}],data=>request('/api/v1/admin/catalog/jobs',catalogJSON('POST',{kind:'scrape',library_id:Number(data.get('library_id')),providers:data.getAll('providers'),concurrency:Number(data.get('concurrency'))})),'选择一个或多个来源，多源按列表顺序回退。匹配结果存入 PostgreSQL。');byId('catalog-fields').append(metadataProviderChoices(catalogData.scrape_providers||['tmdb']));if(libraryID)byId('catalog-fields').querySelector('[name=library_id]').value=String(libraryID);}
byId('scrape-add').addEventListener('click',()=>openLibraryScrape());
async function downloadSTRM(url,body) {
    const identity = currentUser;const response = await fetch(url,{...catalogJSON('POST',body||{}),credentials:'same-origin',headers:{'X-Panelio-CSRF':'1','Content-Type':'application/json'}});
    if (!response.ok) { let result;try { result = await response.json(); } catch {}const error = new Error(errorMessages[result?.error] || 'STRM 生成失败');error.status = response.status;throw error; }
    if(response.status===202){const result=await response.json();if(identity===currentUser)notify('任务 #'+result.id+' 已加入队列，完成后 STRM 自动保存到数据库。');return;}
    const blob = await response.blob();if (identity !== currentUser) return;const objectURL = URL.createObjectURL(blob);const link = element('a');link.href = objectURL;link.download = 'panelio-strm.zip';document.body.append(link);link.click();link.remove();setTimeout(() => URL.revokeObjectURL(objectURL),1000);
    notify('STRM 已下载，附带 '+(response.headers.get('X-Panelio-STRM-NFO-Count')||'0')+' 个 NFO；未匹配文件保留原名。');
}
function openLibrarySTRM(libraryID){
    const defaults=catalogData.scrape_providers||['tmdb'];const configured=defaults.every(key=>catalogData.metadata_providers?.find(p=>p.id===key)?.configured);
    openCatalogForm('生成 STRM 并保存数据库',[{key:'library_id',label:'媒体库',options:libraryOptions()},{key:'user_id',label:'普通播放账号 ID',type:'number',min:1},{key:'days',label:'有效天数',type:'number',min:1,max:30,value:7},{key:'concurrency',label:'刮削并发数（1–20）',type:'number',min:1,max:20,value:catalogData.scrape_concurrency||1},{key:'scrape_before_export',label:'生成前同步刮削',type:'checkbox',value:false},{key:'include_nfo',label:'同时保存可选导出的 NFO 快照',type:'checkbox',value:false}],data=>request('/api/v1/admin/strm/exports',catalogJSON('POST',{library_id:Number(data.get('library_id')),user_id:Number(data.get('user_id')),days:Number(data.get('days')),store_in_database:true,include_nfo:data.has('include_nfo'),scrape_before_export:data.has('scrape_before_export'),...(data.has('scrape_before_export')?{providers:data.getAll('providers'),concurrency:Number(data.get('concurrency'))}:{})})).then(result=>notify('任务 #'+result.id+' 已加入队列，STRM 将自动保存数据库。')),'刮削资料与生成的 STRM 均存 PostgreSQL，无需下载。复用已有匹配，未匹配文件保留原名。有效期从生成完成时计算；ZIP 只是可选导出。');
    const choices=metadataProviderChoices(defaults);const toggle=byId('catalog-fields').querySelector('[name=scrape_before_export]');const update=()=>{choices.hidden=!toggle.checked;};toggle.addEventListener('change',update);update();byId('catalog-fields').append(choices);if(libraryID)byId('catalog-fields').querySelector('[name=library_id]').value=String(libraryID);
}
byId('strm-add').addEventListener('click',()=>openLibrarySTRM());
async function exportStoredSTRM(id){if(catalogBusy)return;catalogBusy=true;const identity=currentUser;try{await downloadSTRM('/api/v1/admin/strm/exports/'+id+'/download');}catch(error){if(identity===currentUser){if(error.status===401)showLogin(error.message);else notify(error.message);}}finally{catalogBusy=false;}}
async function showSTRMFiles(item,offset=0,directory=''){
    if(catalogBusy)return;const identity=currentUser,version=++catalogDialogVersion,pageAtRequest=page;
    try{const result=await request('/api/v1/admin/strm/exports/'+item.id+'/files?'+new URLSearchParams({limit:20,offset,directory}));if(identity!==currentUser||version!==catalogDialogVersion||page!==pageAtRequest)return;
        catalogAction=null;byId('catalog-dialog-title').textContent='STRM 文件 · '+item.library_name;byId('catalog-form-error').textContent='';byId('catalog-save').hidden=true;
        const nodes=[element('p','muted full-width','目录：'+(directory||'根目录')+' · STRM 保存在 PostgreSQL')];
        if(directory){const nav=element('div','inline-actions full-width');nav.append(catalogButton('根目录','strm-root',()=>showSTRMFiles(item)),catalogButton('上级目录','strm-parent',()=>showSTRMFiles(item,0,directory.split('/').slice(0,-1).join('/'))));nodes.push(nav);}
        for(const folder of result.folders||[]){const button=catalogButton(folder.name+' · '+folder.count+' 个文件','strm-folder-'+folder.path,()=>showSTRMFiles(item,0,folder.path));button.classList.add('folder-choice','full-width');button.prepend(icon('folder'));nodes.push(button);}
        for(const file of result.files)nodes.push(element('p','full-width',(directory?file.filename.slice(directory.length+1):file.filename)+(file.has_nfo?' · 含 NFO':'')));
        if(!result.files.length&&!result.folders?.length)nodes.push(element('p','muted full-width','此目录暂无文件'));
        const nav=element('div','inline-actions full-width');if(offset>0)nav.append(catalogButton('上一页','strm-files-prev',()=>showSTRMFiles(item,Math.max(0,offset-20),directory)));if(offset+result.files.length<result.total)nav.append(catalogButton('下一页','strm-files-next',()=>showSTRMFiles(item,offset+20,directory)));nodes.push(nav);byId('catalog-fields').replaceChildren(...nodes);if(!byId('catalog-dialog').open)byId('catalog-dialog').showModal();
    }catch(error){if(identity===currentUser){if(error.status===401)showLogin(error.message);else notify(error.message);}}
}
for (const id of ['media-state']) byId(id).addEventListener('change',() => { offsets.media = 0;loadPage(); });
byId('media-library').addEventListener('change',()=>{const library=Number(byId('media-library').value),sources=catalogData.sources.filter(s=>s.enabled&&s.library_id===library);catalogFolder={source:sources.length===1?sources[0].id:0,directory:''};catalogFolderData=null;offsets.media=0;loadPage();});
for (const id of ['catalog-job-status','catalog-job-kind']) byId(id).addEventListener('change',() => { catalogOffset = 0;loadPage(); });
for (const direction of ['prev','next']) {
    byId('catalog-job-' + direction).addEventListener('click',() => { catalogOffset = Math.max(0,catalogOffset + (direction === 'prev' ? -pageSize : pageSize));loadPage(); });
    byId('strm-' + direction).addEventListener('click',() => { strmOffset = Math.max(0,strmOffset + (direction === 'prev' ? -pageSize : pageSize));loadPage(); });
}

const metadataProviderNames={tmdb:'TMDB',tvdb:'TVDB',douban:'豆瓣（自备接口）',nfo:'本地 NFO'};
function metadataProviderChoices(selected,settings=false){
 const fieldset=element('fieldset','metadata-provider-choices full-width');fieldset.append(element('legend','','刮削来源（可多选，按从上至下顺序查询）'));
 const keys=[...selected,...Object.keys(metadataProviderNames).filter(key=>!selected.includes(key))];
 for(const key of keys){if(!Object.hasOwn(metadataProviderNames,key))continue;const row=element('div','metadata-provider-choice');const label=element('label');const input=element('input');input.type='checkbox';input.name='providers';input.value=key;input.checked=selected.includes(key);const available=settings||catalogData.metadata_providers?.find(p=>p.id===key)?.configured;input.disabled=!available;label.append(input,element('span','',metadataProviderNames[key]+(!available?' · 未配置':'')));input.addEventListener('change',()=>{if(settings)moduleDirty=true;});
 const up=catalogButton('↑','provider-up-'+key,()=>{const before=row.previousElementSibling;if(before?.classList.contains('metadata-provider-choice'))fieldset.insertBefore(row,before);if(settings)moduleDirty=true;});up.setAttribute('aria-label','上移 '+metadataProviderNames[key]);const down=catalogButton('↓','provider-down-'+key,()=>{const next=row.nextElementSibling;if(next)fieldset.insertBefore(next,row);if(settings)moduleDirty=true;});down.setAttribute('aria-label','下移 '+metadataProviderNames[key]);row.append(label,up,down);fieldset.append(row);}
 return fieldset;
}
