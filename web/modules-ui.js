'use strict';

let moduleState = null;
let moduleEpoch = 0;
let moduleDirty = false;
let moduleBusy = false;
let moduleOffset = 0;
let logFilters = {};
let fileFilters = {root:'media',path:'.'};
let resolvedShare = null;
let subtitleVersion = 0;
let subtitleBusy = false;
for(const [value,label] of [['module_configured','修改模块配置'],['integration_configured','修改集成配置'],['subtitle_created','关联字幕'],['subtitle_deleted','移除字幕'],['telegram_webhook_registered','注册 Telegram Webhook']])byId('audit-action').append(new Option(label,value));
function confirmAction(title,description,handler) {
    byId('confirm-title').textContent=title;byId('confirm-description').textContent=description;byId('confirm-error').textContent='';
    action=handler;byId('confirm-dialog').showModal();
}
Object.assign(errorMessages, {
    module_config_conflict:'配置已更新，请刷新后核对再保存',invalid_module_config:'请检查配置内容、地址和数值范围',
    invalid_subtitle:'字幕格式或内容无效，请使用 1 MiB 以内的 UTF-8 SRT / VTT / ASS',subtitle_not_found:'字幕不存在或媒体已下架',
    invalid_log_filter:'请检查日志筛选条件',stream_concurrency_limited:'当前账号同时传输数量已达限制',media_access_denied:'当前请求不符合访问策略',
    invalid_google_share:'请输入 Google Drive 单个文件分享链接或文件 ID，暂不支持文件夹和 Workspace 文档',invalid_file_path:'目录路径必须位于挂载范围内',file_root_unavailable:'目录尚未挂载',file_directory_unavailable:'目录不可读取或路径超出挂载范围'
});
function modulePageURL(name) {
    return ({settings:'/api/v1/admin/settings/system',control:'/api/v1/admin/settings/access',
        organization:'/api/v1/admin/organization?'+new URLSearchParams({library_id:byId('organizer-library')?.value||''}),
        files:'/api/v1/admin/files?'+new URLSearchParams({limit:pageSize,offset:moduleOffset,...fileFilters}),
        subtitles:'/api/v1/admin/subtitles?'+new URLSearchParams({limit:pageSize,offset:moduleOffset}),
        logs:'/api/v1/admin/logs?'+new URLSearchParams({limit:pageSize,offset:moduleOffset,...logFilters})})[name] || '';
}
function leaveModulePage() {
    moduleEpoch++;moduleDirty=false;moduleBusy=false;moduleState=null;moduleOffset=0;
    for(const id of ['system-form','tmdb-form','tvdb-form','douban-form','telegram-form','control-form'])byId(id)?.replaceChildren();
    byId('subtitle-dialog').close();byId('subtitle-form').reset();byId('subtitle-error').textContent='';
    resolvedShare=null;byId('share-link').value='';byId('share-result').replaceChildren();
    for(const input of document.querySelectorAll('#settings-section input[type=password],#telegram-section input[type=password]'))input.value='';
}
function clearModuleUI() {
    clearSettingsDrafts();leaveModulePage();logFilters={};byId('logs-filter').reset();
    for(const id of ['organization-duplicates','organization-gaps','subtitle-list','system-log-list','operation-file-list'])byId(id).replaceChildren();
    fileFilters={root:'media',path:'.'};byId('files-filter').reset();
    document.querySelector('.brand strong').textContent='Panelio';
}
function moduleField(form,key,label,value,type='text',hint='') {
    const wrapper=element('label','',label);
    const input=element(type==='textarea'?'textarea':'input');input.name=key;
    if(type!=='textarea')input.type=type;
    if(type==='checkbox')input.checked=!!value;else input.value=value??'';
    if(type==='password'){input.autocomplete='new-password';input.placeholder=hint;input.maxLength=2048;}
    if(type==='number'){input.min='0';input.max='365';}
    if(type==='text')input.maxLength=2048;
    input.addEventListener('input',()=>{moduleDirty=true;});
    wrapper.append(input);form.append(wrapper);return input;
}
function moduleActions(form,onSave,extra=[]) {
    const actions=element('div','access-actions');const save=element('button','button primary','保存配置');save.type='submit';
    const right=element('div','inline-actions');
    for(const [label,handler] of extra)right.append(integrationButton(label,handler));
    const reload=integrationButton('重新读取',()=>{if(moduleBusy)return;moduleDirty=false;moduleState=null;loadPage();});right.append(reload);
    actions.append(save,right);form.append(actions,element('p','muted module-message','保存后即时用于后续请求，密钥留空保留已保存值。'));
    form.onsubmit=onSave;
}
function moduleCards(cards){byId('summary').replaceChildren(...cards.map(summaryCard));}
function renderModulePage(data,access,view=page) {
    if(typeof sidebarLayout!=='undefined')sidebarLayout.payloads[view]=data;
    if(page==='shares'){
        moduleCards([['分享来源','Google Drive','单个可访问文件','cloud','#shares'],['保存目标','本地传输目录','复用可恢复下载队列','disk','#storage'],['账号权限','OAuth 授权','不修改原文件分享设置','shield','#access'],['完成核验','大小 / MD5','可在存储任务追踪进度','tasks','#storage']]);return;
    }
    if(page==='files'){
        byId('operation-file-list').replaceChildren(...data.files.map(file=>{
            const row=element('article','catalog-job');row.append(element('strong','',file.name),element('p','muted',(file.symlink?'符号链接':file.directory?'文件夹':formatBytes(file.size_bytes))+' · '+dateText(file.modified_at)));
            if(file.directory&&!file.symlink)row.append(integrationButton('打开目录',()=>{fileFilters.path=file.path;byId('files-path').value=file.path;moduleOffset=0;loadPage();}));
            return row;
        }));
        if(!data.files.length)byId('operation-file-list').append(element('p','empty','当前目录为空'));
        byId('files-up').disabled=data.path==='.';setModulePagination('files',data.files.length);
        moduleCards([['当前目录',data.path,'限定在容器挂载范围内','disk','#files'],['目录条目',data.total+(data.truncated?' +':''),'单次检查最多 10000 条','tasks','#files'],['访问方式','只读','保留原文件与目录','shield','#files'],['文件任务','存储队列','下载 / 上传进度与重试','cloud','#storage']]);return;
    }
    if(['settings','telegram','control'].includes(view)) {
        if(moduleDirty||moduleBusy)return;
        moduleState={data,access};
        if(view==='settings') {
            if(settingsCategory==='system'){
            const config=data.data,form=byId('system-form');form.replaceChildren();
            document.querySelector('.brand strong').textContent=config.brand;
            moduleField(form,'brand','站点名称',config.brand);
            moduleField(form,'public_url','公开 HTTPS 地址',config.public_url,'url');
            const days=moduleField(form,'log_days','系统日志留存天数',config.log_days,'number');days.min='1';days.max='365';
            moduleActions(form,event=>saveModuleForm(event,'system'));
            }else{
            providerForm('tmdb',access.tmdb);renderMetadataSettings(access);
            }
        } else if(view==='telegram') {
            providerForm('telegram',access.telegram);
            if(page!=='settings')moduleCards([['Telegram Bot',access.telegram.configured?'已配置':'未配置','加密保存 Bot 凭据','users','#telegram'],['通知对象',(access.telegram.chat_ids||[]).length+' 个','仅允许的群组 / 私聊','shield','#telegram'],['文件联动','完成 / 失败','通知通过持久发件箱发送','cloud','#storage'],['只读命令','/status · /jobs','不提供文件删除或账号控制','tasks','#telegram']]);
        } else {
            const config=data.data,form=byId('control-form');form.replaceChildren();
            moduleField(form,'blocked_clients','禁止客户端（每行一个匹配片段）',(config.blocked_clients||[]).join('\n'),'textarea');
            moduleField(form,'allowed_lines','允许线路标识（每行一个，留空允许所有）',(config.allowed_lines||[]).join('\n'),'textarea');
            moduleField(form,'blocked_networks','禁止来源网段（每行一个 CIDR）',(config.blocked_networks||[]).join('\n'),'textarea');
            const count=moduleField(form,'max_concurrent','每用户同时传输上限（0 表示不限）',config.max_concurrent,'number');count.max='100';
            moduleField(form,'require_range','播放 GET 请求必须携带 Range',config.require_range,'checkbox');
            moduleActions(form,event=>saveModuleForm(event,'access'));
            form.append(element('p','muted module-message','客户端按 User-Agent 片段匹配；并发按活动文件传输计数，多个分段请求分别计数。已有连接继续传输，新请求执行规则。'));
            if(page!=='settings')moduleCards([['客户端限制',(config.blocked_clients||[]).length+' 项','大小写不敏感片段匹配','shield','#control'],['允许线路',(config.allowed_lines||[]).length||'全部','按当前服务线路标识核验','node','#nodes'],['来源网段',(config.blocked_networks||[]).length+' 项','使用已配置的可信代理规则解析来源','shield','#security'],['并发上限',config.max_concurrent||'不限','每普通用户活动文件传输','signal','#control']]);
        }
        return;
    }
    if(page==='organization') {organizerReportData=data;
        byId('organization-duplicates').replaceChildren(...data.duplicates.map(group=>{
            const row=element('article','catalog-job');row.append(element('strong','',group.title+' · '+group.copies+' 个版本'));
            for(const file of group.files)row.append(element('p','muted','#'+file.id+' · '+file.path+' · '+formatBytes(file.size_bytes)));
            return row;
        }));
        byId('organization-gaps').replaceChildren(...data.gaps.map(group=>{const row=element('article','catalog-job');row.append(element('strong','',group.title+' · 第 '+group.season+' 季'),element('p','','缺少 '+group.missing.join('、')+' 集'),element('p','muted','检查到已收录第 '+group.through_episode+' 集'));return row;}));
        if(!data.duplicates.length)byId('organization-duplicates').append(element('p','empty','当前已匹配媒体中未发现重复版本候选'));
        if(!data.gaps.length)byId('organization-gaps').append(element('p','empty','当前已匹配剧集的已收录范围内未发现缺集'));
        moduleCards([['重复候选',data.duplicates.length+' 组','最多显示 100 组','media','#organization'],['缺集分组',data.gaps.length+' 组','最多检查 500 季','tasks','#organization'],['检测模式','只读检查','未修改或删除媒体文件','shield','#organization'],['数据来源','已匹配资料','未匹配媒体请先刮削','search','#scraping']]);
    }
    if(page==='subtitles') {
        byId('subtitle-list').replaceChildren(...data.subtitles.map(subtitle=>{
            const row=element('article','catalog-job'),actions=element('div','inline-actions');
            const download=element('a','button small','下载字幕');download.href='/api/v1/subtitles/'+subtitle.id+'/download';
            actions.append(download,integrationButton('移除关联',()=>confirmAction('移除字幕','移除 '+subtitle.name+' 的字幕记录，不删除媒体文件。',async()=>{await request('/api/v1/admin/subtitles/'+subtitle.id,{method:'DELETE'});await loadPage();})));
            row.append(element('strong','',subtitle.title+' · #'+subtitle.item_id),element('p','',subtitle.name),element('p','muted',subtitle.language+' · '+subtitle.format.toUpperCase()+' · '+formatBytes(subtitle.size_bytes)),actions);return row;
        }));
        if(!data.subtitles.length)byId('subtitle-list').append(element('p','empty','暂无已关联字幕，可上传本地字幕并指定媒体 ID'));
        setModulePagination('subtitle',data.subtitles.length);
        moduleCards([['本页字幕',data.subtitles.length+' 条','已关联的媒体字幕','media','#subtitles'],['字幕格式','SRT / VTT / ASS','UTF-8 文本','tasks','#subtitles'],['字幕保存','关联媒体','可下载并核对原文','disk','#subtitles'],['单文件限制','1 MiB','重复内容自动去重','shield','#subtitles']]);
    }
    if(page==='logs') {
        byId('system-log-list').replaceChildren(...data.logs.map(log=>{const row=element('article','catalog-job');row.append(element('strong','',log.component+' · '+log.code),element('p','muted',({info:'信息',warning:'警告',error:'错误'})[log.level]+' · '+dateText(log.created_at)+' · #'+log.id));return row;}));
        if(!data.logs.length)byId('system-log-list').append(element('p','empty','当前筛选下暂无运行事件'));
        setModulePagination('logs',data.logs.length);
        moduleCards([['本页事件',data.logs.length+' 条','支持级别、组件与代码查询','tasks','#logs'],['日志内容','固定事件代码','不记录凭据或完整请求地址','shield','#logs'],['留存策略','自动执行','在系统配置调整天数','clock','#settings'],['操作与登录','安全审计','保留独立的事件记录','shield','#security']]);
    }
}
function providerForm(provider,status) {
    const form=byId(provider+'-form');form.replaceChildren();
    form.classList.toggle('metadata-provider-form',['tmdb','tvdb','douban'].includes(provider));
    moduleField(form,'enabled','启用连接',status.enabled??status.configured,'checkbox').closest('label').classList.add('provider-enabled-switch');
    const secret=moduleField(form,'token',({tmdb:'TMDB API Key / API Read Access Token',tvdb:'TVDB API Key',douban:'豆瓣兼容接口 Token（可选）'})[provider]||'Bot Token','','password',status.has_token?'已保存，留空保留':'尚未配置');
    if(provider==='tmdb'){const label=element('label','','密钥来源'),select=element('select');select.name='key_source';select.append(new Option('使用部署默认密钥','default'),new Option('使用自定义密钥','custom'));select.value=status.using_default_token===false?'custom':'default';label.append(select);form.prepend(label);const update=()=>{secret.closest('label').hidden=select.value==='default';};select.addEventListener('change',()=>{moduleDirty=true;update();});update();const hint=element('p','metadata-default-state',status.default_token_available?'部署默认密钥已配置，用户无需重复填写。':'部署默认密钥尚未配置，请在 .env 设置 PANELIO_MEDIA_TMDB_TOKEN 后重建容器。');form.append(hint);}
    if(['tmdb','tvdb','douban'].includes(provider)){const address=moduleField(form,'api_url',provider==='tmdb'?'官方 API 地址':'HTTPS API 地址',provider==='tmdb'?'https://api.themoviedb.org/3':status.api_url||'','url');if(provider==='tmdb')address.readOnly=true;}
    if(provider==='tvdb')moduleField(form,'pin','订阅 PIN（按 TVDB 授权要求填写）','','password',status.has_pin?'已保存，留空保留':'可选');
    if(provider==='telegram'){
        moduleField(form,'secret','Webhook Secret','','password',status.has_secret?'已保存，留空保留':'至少 16 位字母、数字、下划线或连字符');
        moduleField(form,'chat_ids','允许的 Chat ID（每行一个）',(status.chat_ids||[]).join('\n'),'textarea');
    }
    const checks=[['测试已保存配置',()=>checkModuleProvider(provider)]];
    if(provider==='telegram')checks.push(['注册 Webhook',()=>{if(moduleDirty){notify('请先保存配置，再注册 Webhook');return;}confirmTelegramWebhook();}]);
    moduleActions(form,event=>saveProviderForm(event,provider),checks);
    if(['tmdb','tvdb','douban'].includes(provider)){const result=element('p','provider-test-result');result.id=provider+'-test-result';result.setAttribute('role','status');form.append(result);}
    if(!moduleState.access.encryption_available)form.append(element('p','error-message module-message','部署环境尚未配置传输加密密钥，启用前需配置 PANELIO_MEDIA_TRANSFER_KEY。'));
}
function splitModuleLines(value){return String(value||'').split(/[\r\n,]+/).map(value=>value.trim()).filter(Boolean);}
async function submitModule(form,url,body) {
    if(moduleBusy||!currentUser)return;
    const identity=currentUser,epoch=++moduleEpoch,currentPage=page;moduleBusy=true;
    for(const control of form.querySelectorAll('input,button,textarea'))control.disabled=true;
    try {
        await request(url,{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});
        if(currentUser!==identity||page!==currentPage||moduleEpoch!==epoch)return;
        moduleDirty=false;moduleBusy=false;moduleState=null;await loadPage();notify('配置已保存，并用于后续请求');
    }catch(error){if(currentUser===identity&&page===currentPage&&moduleEpoch===epoch)notify(error.message);}
    finally{for(const input of form.querySelectorAll('input[type=password]'))input.value='';if(moduleEpoch===epoch){moduleBusy=false;for(const control of form.querySelectorAll('input,button,textarea'))control.disabled=false;if(page==='settings'&&typeof renderParitySettings==='function')renderParitySettings();}}
}
function saveModuleForm(event,module) {
    event.preventDefault();if(!moduleState)return;
    const form=event.currentTarget,values=Object.fromEntries(new FormData(form));
    const data=module==='system'?{brand:values.brand,public_url:values.public_url,log_days:Number(values.log_days)}:
        {blocked_clients:splitModuleLines(values.blocked_clients),allowed_lines:splitModuleLines(values.allowed_lines),blocked_networks:splitModuleLines(values.blocked_networks),require_range:form.elements.require_range.checked,max_concurrent:Number(values.max_concurrent)};
    submitModule(form,'/api/v1/admin/settings/'+module,{revision:moduleState.data.revision,data});
}
function saveProviderForm(event,provider){
    event.preventDefault();if(!moduleState)return;
    const form=event.currentTarget,values=Object.fromEntries(new FormData(form));
    const body={revision:moduleState.access.revision,enabled:form.elements.enabled.checked,token:values.token};
    if(provider==='tmdb')body.use_default_token=values.key_source==='default';
    if(['tmdb','tvdb','douban'].includes(provider))body.api_url=values.api_url;
    if(provider==='tvdb')body.pin=values.pin;
    if(provider==='telegram'){body.secret=values.secret;body.chat_ids=splitModuleLines(values.chat_ids);}
    submitModule(form,'/api/v1/admin/storage/access/'+provider,body);
}
async function checkModuleProvider(provider){
    if(moduleBusy||!currentUser)return;if(moduleDirty){notify('请先保存配置，再测试已保存连接');return;}
    const identity=currentUser,epoch=++moduleEpoch,currentPage=page;moduleBusy=true;
    const target=byId(provider+'-test-result');if(target){target.className='provider-test-result';target.textContent='正在测试已保存的配置…';}
    try{const result=await request('/api/v1/admin/storage/access/'+provider+'/check',{method:'POST'});if(identity===currentUser&&epoch===moduleEpoch&&page===currentPage){const message=result.connected?'连接正常'+(result.bot_name?' · @'+result.bot_name:''):!result.configured?'没有可用密钥，请配置部署默认值或自定义密钥':({tmdb_dns_failed:'无法解析 TMDB 官方域名，请检查服务器 DNS',tmdb_timeout:'连接 TMDB 超时，请检查服务器网络或代理',tmdb_tls_failed:'TMDB HTTPS 证书校验失败',tmdb_access_denied:'TMDB 拒绝认证，请核对 API Key 或 API Read Access Token',tmdb_not_found:'TMDB API 路径不存在，请使用官方 /3 地址',tmdb_rate_limited:'TMDB 正在限流，请稍后重试',tmdb_connection_failed:'无法连接 TMDB，请检查服务器到官方 API 的网络',tmdb_invalid_response:'TMDB 返回的数据无效',tmdb_response_failed:'TMDB 服务返回异常状态'})[result.error]||'连接未通过，请检查凭据和网络';if(target){target.className='provider-test-result '+(result.connected?'success':'error-message');target.textContent=message;}else notify(message);}}
    catch(error){if(identity===currentUser&&epoch===moduleEpoch)notify(error.message);}
    finally{if(epoch===moduleEpoch)moduleBusy=false;}
}
function setModulePagination(prefix,length){byId(prefix+'-page').textContent='第 '+(moduleOffset/pageSize+1)+' 页';byId(prefix+'-prev').disabled=moduleOffset===0;byId(prefix+'-next').disabled=length<pageSize;}
for(const prefix of ['logs','subtitle','files'])for(const direction of ['prev','next'])byId(prefix+'-'+direction).addEventListener('click',()=>{moduleOffset+=direction==='prev'?-pageSize:pageSize;loadPage();});
byId('files-filter').addEventListener('submit',event=>{event.preventDefault();fileFilters={root:byId('files-root').value,path:byId('files-path').value};moduleOffset=0;loadPage();});
byId('files-up').addEventListener('click',()=>{const parts=fileFilters.path.split('/');parts.pop();fileFilters.path=parts.join('/')||'.';byId('files-path').value=fileFilters.path;moduleOffset=0;loadPage();});
byId('share-form').addEventListener('submit',async event=>{
    event.preventDefault();if(moduleBusy||!currentUser)return;const epoch=++moduleEpoch,identity=currentUser;moduleBusy=true;byId('share-resolve').disabled=true;
    try{const result=await request('/api/v1/admin/shares/resolve',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({link:byId('share-link').value})});
        if(epoch!==moduleEpoch||identity!==currentUser||page!=='shares')return;resolvedShare=result.file;
        byId('share-result').replaceChildren(element('strong','',result.file.name),element('p','muted',formatBytes(result.file.size_bytes)+' · '+result.file.id),integrationButton('加入本地下载队列',()=>queueDriveDownload(resolvedShare)));
        if(typeof recordSidebarShare==='function')recordSidebarShare(result.file);
    }catch(error){if(epoch===moduleEpoch&&identity===currentUser)notify(error.message);}
    finally{if(epoch===moduleEpoch)moduleBusy=false;byId('share-resolve').disabled=false;}
});
byId('logs-filter').addEventListener('submit',event=>{event.preventDefault();logFilters=Object.fromEntries(new FormData(event.currentTarget));moduleOffset=0;loadPage();});
byId('logs-cleanup').addEventListener('click',()=>confirmAction('清理过期系统日志','按已保存的留存天数清理运行日志。安全审计和流量记录继续保留。',async()=>{const result=await request('/api/v1/admin/logs/cleanup',{method:'POST'});await loadPage();notify('已清理 '+result.removed+' 条过期日志');}));
byId('subtitle-add').addEventListener('click',()=>{byId('subtitle-form').reset();byId('subtitle-error').textContent='';byId('subtitle-dialog').showModal();});
for(const id of ['subtitle-close','subtitle-cancel'])byId(id).addEventListener('click',()=>byId('subtitle-dialog').close());
byId('subtitle-dialog').addEventListener('close',()=>{byId('subtitle-form').reset();byId('subtitle-error').textContent='';});
byId('subtitle-form').addEventListener('submit',async event=>{
    event.preventDefault();if(subtitleBusy)return;const file=byId('subtitle-file').files[0];if(!file||file.size>1048576){byId('subtitle-error').textContent='请选择 1 MiB 以内的字幕文件';return;}
    const identity=currentUser,epoch=moduleEpoch,version=++subtitleVersion;subtitleBusy=true;const itemId=byId('subtitle-item').value,language=byId('subtitle-language').value;
    byId('subtitle-save').disabled=true;
    try{const buffer=await file.arrayBuffer();const content=new TextDecoder('utf-8',{fatal:true}).decode(buffer);if(identity!==currentUser||epoch!==moduleEpoch||version!==subtitleVersion||!byId('subtitle-dialog').open)return;
        await request('/api/v1/admin/items/'+itemId+'/subtitles',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({name:file.name,language,content})});
        if(identity===currentUser&&epoch===moduleEpoch&&version===subtitleVersion){byId('subtitle-dialog').close();await loadPage();notify('字幕已保存并关联');}
    }catch(error){if(identity===currentUser&&epoch===moduleEpoch&&version===subtitleVersion)byId('subtitle-error').textContent=error.message;}
    finally{if(version===subtitleVersion){subtitleBusy=false;byId('subtitle-save').disabled=false;}}
});
byId('subtitle-dialog').addEventListener('close',()=>{subtitleVersion++;subtitleBusy=false;byId('subtitle-save').disabled=false;});

function renderMetadataSettings(access){
 const panel=byId('tmdb-form').closest('article');panel.classList.add('metadata-settings-panel');panel.querySelector('h2').textContent='媒体刮削来源';let tabs=byId('metadata-provider-tabs');if(!tabs){tabs=element('div','metadata-provider-tabs');tabs.id='metadata-provider-tabs';panel.querySelector('.card-header').after(tabs);}tabs.replaceChildren();
 let extra=byId('metadata-extra-settings');if(!extra){extra=element('div','metadata-settings-extra');extra.id='metadata-extra-settings';panel.append(extra);}extra.replaceChildren();
 const selectProvider=key=>{for(const name of ['tmdb','tvdb','douban','nfo']){byId(name==='tmdb'?'tmdb-form':'metadata-'+name+'-section').hidden=key!==name;}for(const button of tabs.children)button.setAttribute('aria-selected',String(button.dataset.provider===key));};
 for(const [key,name]of [['tmdb','TMDB'],['tvdb','TVDB'],['douban','豆瓣'],['nfo','本地 NFO']]){const button=workspaceButton(name,'',()=>selectProvider(key),'');button.dataset.provider=key;button.setAttribute('role','tab');tabs.append(button);if(key!=='tmdb'){const section=element('section','metadata-provider-section');section.id='metadata-'+key+'-section';section.append(element('h3','',name));if(key==='nfo'){section.append(element('p','muted','读取本地媒体同名 NFO 或目录中的 movie.nfo，无需 API 地址和密钥。'));}else{const provider=element('form','access-form');provider.id=key+'-form';section.append(provider);extra.append(section);providerForm(key,access[key]||{});continue;}extra.append(section);}}
 tabs.setAttribute('role','tablist');selectProvider('tmdb');
 const form=element('form','access-form metadata-policy-form');form.append(element('h3','','默认来源与刮削并发'));form.append(metadataProviderChoices(access.scraping?.data?.providers||['tmdb'],true));
 const concurrency=moduleField(form,'concurrency','刮削并发数（1–20）',access.scraping?.data?.concurrency||1,'number');concurrency.min='1';concurrency.max='20';concurrency.step='1';concurrency.required=true;
 form.append(element('p','muted','仅勾选一个为单源；勾选多个按从上至下顺序回退。NFO 读取本地媒体同名文件或电影目录的 movie.nfo；豆瓣需要自备兼容接口。'));
 form.append(element('p','muted','默认并发为 1；新任务可单独调整。多个任务共享同服并发槽，网络来源仍遵守请求节流与限流冷却。'));
 moduleActions(form,event=>{event.preventDefault();const values=new FormData(form);submitModule(form,'/api/v1/admin/settings/scraping',{revision:access.scraping?.revision||0,data:{providers:values.getAll('providers'),concurrency:Number(values.get('concurrency'))}});});extra.append(form);
}
