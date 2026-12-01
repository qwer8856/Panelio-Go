'use strict';

let storageOffset = 0;
let driveFiles = [];
let drivePageToken = '';
let driveNextToken = '';
let driveQuery = '';
let drivePageStack = [''];
let integrationData = null;
let integrationCheck = null;
let accessData = null;
let accessChecks = {};
let accessDirty = {google_drive:false,qbittorrent:false};
let accessDraftRevision = {};
let accessVersion = 0;
let accessBusy = false;
let storageBusy = false;
const storageStates = {queued:'排队',running:'传输中',paused:'已暂停',completed:'已完成',failed:'失败',cancelled:'已取消'};
const storageKinds = {drive_download:'Drive 下载',qb_upload:'qB 上传'};
const storageCheckErrors={
    oauth_token_rejected:'Refresh Token 已失效、被撤销或与当前 Client ID 不匹配，请重新授权获取',
    oauth_client_rejected:'OAuth Client ID 或 Client Secret 无效，请核对同一客户端的凭据',
    authorization_failed:'授权或访问权限无效，请检查 Drive API、授权范围及账号权限',
    quota_limited:'请求额度或频率受限，请稍后再试',
    connection_failed:'服务器无法连接上游，请检查 DNS、代理和出站网络',
    not_found:'目录不存在或当前 Google 账号无权访问'
};
const storageErrors = {
    integration_not_configured:'集成尚未配置',integration_file_not_found:'文件或目录不存在',
    integration_quota_limited:'云端额度或请求频率受限',integration_authorization_failed:'授权或访问权限无效',
    integration_invalid_response:'上游返回了无效数据',integration_request_failed:'集成请求失败',
    telegram_not_configured:'请先配置 Telegram Bot',telegram_public_url_required:'请先配置公开 HTTPS 地址',
    telegram_webhook_registration_failed:'Telegram Webhook 注册失败，请检查域名、代理和 Bot 权限',
    invalid_transfer_path:'目标路径必须是传输目录内的相对路径',storage_job_state_conflict:'任务状态已改变，请刷新后重试',
    qbittorrent_not_configured:'请先配置 qBittorrent 完成目录',qb_source_unavailable:'qB 完成文件当前不可读取，请恢复文件后重试',
    google_upload_session_expired:'Google Drive 上传会话已失效，任务将重新恢复上传',
    google_drive_not_configured:'请先配置 Google Drive OAuth 与传输目录',drive_media_file_unsupported:'此类 Google Workspace 文件暂不支持原始下载',
    file_verification_failed:'文件校验失败，任务保留供排查',
    storage_config_key_required:'请先在部署环境配置 32 字节传输密钥并重启服务',
    storage_transfer_root_unavailable:'传输目录未挂载或不可写',storage_disable_qb_first:'请先停用 qBittorrent 再停用 Google Drive',
    qb_completed_root_unavailable:'qB 完成目录未挂载，请检查 Compose 目录映射',
    storage_provider_enabled_required:'请选择是否启用该连接',invalid_storage_provider_config:'配置格式无效，请检查地址、凭据和目标目录',
    storage_config_encryption_failed:'凭据加密失败，请检查部署密钥',storage_config_save_failed:'配置保存失败，请稍后重试',
    storage_provider_not_found:'存储接入类型不存在',storage_config_load_failed:'无法读取存储接入配置，请稍后重试',
    storage_config_conflict:'配置已被更新，请点击刷新后核对，再重新提交',storage_config_jobs_pending:'存在未完成的传输任务，请先完成或取消任务再修改连接'
};
Object.assign(errorMessages,storageErrors);

function clearIntegrationUI() {
    storageOffset=0;driveFiles=[];drivePageToken='';driveNextToken='';driveQuery='';drivePageStack=[''];integrationData=null;integrationCheck=null;accessData=null;accessChecks={};storageBusy=false;
    for(const id of ['storage-list','drive-file-list','integration-cards','integration-checks','telegram-details','qb-details']) byId(id).replaceChildren();
    byId('drive-search').value='';byId('storage-status').value='';byId('storage-kind').value='';
    byId('drive-access-form').reset();byId('qb-access-form').reset();
    accessVersion++;accessDirty={google_drive:false,qbittorrent:false};accessDraftRevision={};setAccessBusy(false);
    for(const id of ['access-media-root','access-transfer-root','access-qb-root','access-encryption','access-local-status','access-drive-status','access-qb-status','drive-access-message','qb-access-message'])byId(id).textContent='';
    for(const formId of ['drive-access-form','qb-access-form'])for(const input of byId(formId).querySelectorAll('input'))input.placeholder='';
}
function integrationButton(label,action,disabled=false){const button=element('button','button small',label);button.type='button';button.disabled=disabled;button.addEventListener('click',action);return button;}
function integrationError(error){return storageErrors[error.error]||errorMessages[error.error]||'请求未完成，请刷新后重试';}
function statusBadge(status){return element('span','badge '+({completed:'success',failed:'danger',running:'blue',paused:''})[status],storageStates[status]||status);}

function renderStorageJobs(data,integrations,counters){
    integrationData=integrations;
    byId('storage-list').replaceChildren(...data.jobs.map(job=>{
        const row=element('article','catalog-job');const heading=element('div','catalog-row-heading');
        heading.append(element('strong','','#'+job.id+' '+storageKinds[job.kind]),statusBadge(job.status));
        row.append(heading,element('p','',job.file_name),element('p','muted',formatBytes(job.offset_bytes)+' / '+formatBytes(job.size_bytes)+' · '+job.attempts+' 次尝试 · '+dateText(job.created_at)));
        if(job.size_bytes>0){const progress=element('progress','usage-meter');progress.max=job.size_bytes;progress.value=job.offset_bytes;progress.setAttribute('aria-label','文件传输进度');row.append(progress);}
        if(job.result_code&&job.result_code!=='completed')row.append(element('p','error-message',({google_drive_error:'Google Drive 请求失败，任务会按退避策略重试',qbittorrent_error:'qBittorrent 请求失败，任务会按退避策略重试',file_verification_failed:'上传完成后的文件校验失败',worker_interrupted:'服务重启中断，任务正在恢复',local_file_error:'本地文件不可用或校验信息已变化'})[job.result_code]||'传输失败，可重试或查看配置'));
        const actions=element('div','inline-actions');
        for(const command of ({queued:['pause','cancel'],running:['pause','cancel'],paused:['resume','cancel'],failed:['retry','cancel']}[job.status]||[]))actions.append(integrationButton(({pause:'暂停',resume:'继续',cancel:'取消',retry:'重试'})[command],()=>controlStorageJob(job.id,command)));
        row.append(actions);return row;
    }));
    if(!data.jobs.length)byId('storage-list').append(element('p','empty','暂无存储任务'));
    byId('storage-page').textContent='第 '+(storageOffset/pageSize+1)+' 页';byId('storage-prev').disabled=storageOffset===0;byId('storage-next').disabled=data.jobs.length<pageSize;
    byId('summary').replaceChildren(...[
        ['排队 / 传输中',counters.queued+' / '+counters.running,'最多两路并发，支持分块续传','signal'],
        ['已暂停',counters.paused,'可继续后从已确认位置恢复','clock'],
        ['24 小时完成',counters.completed_24h+' 项','已校验的文件传输','cloud'],
        ['24 小时传输量',formatBytes(counters.bytes_24h),'qB 已完成上传待处理 '+counters.qb_pending,'disk']
    ].map(card=>summaryCard([...card,'#integrations'])));
}
function renderIntegrationPage(data){
    integrationData=data;
    byId('integration-cards').replaceChildren(...[
        ['Google Drive',data.google_drive_configured?'已配置':'未配置',data.google_drive_folder_configured?'默认目标目录已设':'使用默认云端目录','cloud','#integrations'],
        ['qBittorrent',data.qbittorrent_configured?'已配置':'未配置',data.qbittorrent_configured?'等待扫描已完成任务':'配置完成目录与 API','disk','#integrations'],
        ['Telegram Bot',data.telegram_configured?'已配置':'未配置',data.telegram_chat_count+' 个允许的群组/私聊','users','#integrations'],
        ['传输加密',data.google_drive_configured?'已启用':'等待 Drive 配置','断点会话加密后存 PostgreSQL','shield','#storage']
    ].map(summaryCard));
    const telegramCheck=integrationCheck?.integrations?.telegram;
    byId('telegram-caption').textContent=data.telegram_configured?'Bot 已配置 · '+data.telegram_chat_count+' 个 allowlist 收件人'+(telegramCheck?.connected?' · Webhook '+(telegramCheck.webhook_registered?'已注册':'未注册'):''):'配置 Bot Token、Webhook Secret 和允许的 Chat ID 后启用';
    const checks=integrationCheck?.integrations||{};
    byId('integration-checks').replaceChildren(...[
        ['google_drive','Google Drive'],['qbittorrent','qBittorrent'],['telegram','Telegram Bot']
    ].map(([key,label])=>{const status=checks[key];return element('p','',status?(status.connected?label+'：连接正常'+(status.count!==undefined?' · '+status.count+' 项/收件人':'')+(status.bot_name?' · @'+status.bot_name:'')+(key==='telegram'?' · Webhook '+(status.webhook_registered?'已注册':'未注册')+' · 待处理 '+(status.pending_updates||0):''):label+'：'+({not_configured:'未配置',authorization_failed:'授权失败',quota_limited:'额度受限',not_found:'目标不存在',connection_failed:'连接失败'})[status.error]||'连接失败'):label+'：尚未检查');}));
    const webhookActions=element('div','inline-actions');
    webhookActions.append(integrationButton('注册 Webhook',confirmTelegramWebhook,!data.telegram_webhook_ready));
    byId('telegram-details').replaceChildren(...[
        element('p','',data.telegram_configured?'Webhook 接口：'+data.telegram_webhook_url:'Webhook 接口：未启用'),
        webhookActions,
        element('p','muted','注册会将此 Bot 的接收入口切换到 Panelio，并保留尚未处理的更新。'),
        element('p','muted','只响应 allowlist 群组/私聊中的 /status、/jobs、/start；文件任务结果经持久发件箱通知。'),
        element('p','muted','Webhook 使用 X-Telegram-Bot-Api-Secret-Token 校验；不处理任意文本，不提供 Bot 直接控制文件或账号的命令。')
    ]);
    byId('qb-details').replaceChildren(...[
        element('p','',data.qbittorrent_configured?'已连接配置，将轮询已完成种子':'qBittorrent 未配置'),
        element('p','muted','每 30 秒扫描完成状态；仅读取挂载的完成目录。每个种子/文件去重，上传至 Google Drive 指定父目录。'),
        element('p','muted','上传成功后保留 qB 种子和本地文件。目标文件验证 ID、大小和 MD5 后才完成任务。')
    ]);
    if(!data.google_drive_configured){byId('drive-file-list').replaceChildren(element('p','notice','配置 OAuth Client ID、Client Secret、Refresh Token、32 字节传输密钥与可写传输目录后可浏览并下载。'));}
    byId('drive-prev').disabled=drivePageStack.length<=1;byId('drive-next').disabled=!driveNextToken;byId('drive-page').textContent=driveFiles.length?'每页最多 100 项':'尚未搜索';
}
function accessBadge(node,configured,check){
    node.className='badge '+(check?.connected?'success':check?.configured?'danger':configured?'blue':'');
    node.textContent=check?.connected?'连接正常'+(check.count?' · '+check.count+' 项':''):check?.configured?'连接失败':configured?'已配置':'未配置';
}
function storageAccessMessage(provider,text,error=false){
    const target=byId(provider==='google_drive'?'drive-access-message':'qb-access-message');
    target.textContent=text;target.className=error?'storage-form-message error-message':'storage-form-message muted';
}
function storageAccessReady(provider){
    if(!currentUser){storageAccessMessage(provider,'登录状态已失效，请重新登录。',true);return false;}
    if(!accessData){storageAccessMessage(provider,'配置尚未读取成功，请点击“重新读取”后重试。',true);return false;}
    if(accessBusy){storageAccessMessage(provider,'正在保存或检测，请稍候。');return false;}
    return true;
}
function renderStorageAccess(data){
    accessData=data;const local=data.local,drive=data.google_drive,qb=data.qbittorrent;
    if(page!=='settings')byId('summary').replaceChildren(...[
        ['本地磁盘',local.media_available?'可用':'未就绪','媒体目录 · '+(local.media_root||'未配置'),'disk','#media'],
        ['Google Drive',drive.configured?'已配置':'未配置',accessChecks.google_drive?.connected?'连接检查通过':'OAuth 存储连接','cloud','#access'],
        ['qBittorrent',qb.configured?'已配置':'未配置','完成文件上传至 Google Drive','tasks','#storage'],
        ['凭据加密',data.encryption_available?'已启用':'待配置','数据库保存加密凭据','shield','#access']
    ].map((values,index)=>{
        const card=summaryCard(values),provider=['local','google_drive','qbittorrent'][index];
        if(provider)card.querySelector('.summary-icon').replaceChildren(storageProviderImage(provider));
        return card;
    }));
    byId('access-local-status').className='badge '+(local.media_available&&local.transfer_available?'success':'danger');
    byId('access-local-status').textContent=local.media_available&&local.transfer_available?'挂载可用':'挂载未就绪';
    byId('access-media-root').textContent=local.media_root||'未配置';
    byId('access-transfer-root').textContent=(local.transfer_root||'未配置')+(local.transfer_available?' · 可用':' · 不可用');
    byId('access-qb-root').textContent=(local.qb_root||'未配置')+(local.qb_root_available?' · 可用':' · 不可用');
    byId('access-encryption').textContent=data.encryption_available?'已启用':'未配置';
    const setup=byId('drive-access-setup');
    setup.hidden=data.encryption_available&&local.transfer_available;
    setup.textContent=!data.encryption_available?'尚未设置凭据加密密钥。请在 /opt/panel-go/.env 填写 PANELIO_MEDIA_TRANSFER_KEY（32 字节随机 base64url 密钥），重新创建面板容器后再保存连接。':!local.transfer_available?'传输目录尚未就绪。请确认 PANELIO_MEDIA_TRANSFER_ROOT=/transfer 及该目录已挂载。':'';
    accessBadge(byId('access-drive-status'),drive.configured,accessChecks.google_drive);
    accessBadge(byId('access-qb-status'),qb.configured,accessChecks.qbittorrent);
    if(!accessDirty.google_drive){
    accessDraftRevision.google_drive=data.revision;
    byId('drive-access-client-id').value=drive.client_id||'';
    byId('drive-access-client-secret').value='';
    byId('drive-access-client-secret').placeholder=drive.has_client_secret?'已保存，留空则保留当前值':'';
    byId('drive-access-refresh-token').value='';
    byId('drive-access-refresh-token').placeholder=drive.has_refresh_token?'已保存，留空则保留当前值':'';
    byId('drive-access-folder-id').value=drive.folder_id||'';
    byId('drive-access-enabled').checked=drive.configured;
    }
    if(!accessDirty.qbittorrent){
    accessDraftRevision.qbittorrent=data.revision;
    byId('qb-access-url').value=qb.url||'';
    byId('qb-access-username').value=qb.username||'';
    byId('qb-access-password').value='';
    byId('qb-access-password').placeholder=qb.has_password?'已保存，留空则保留当前值':'';
    byId('qb-access-root').value=qb.completed_root||'';
    byId('qb-access-enabled').checked=qb.configured;
    }
    for(const provider of ['google_drive','qbittorrent']){
        const result=accessChecks[provider];const target=byId(provider==='google_drive'?'drive-access-message':'qb-access-message');
        storageAccessMessage(provider,result?(result.connected?'连接正常 · '+(result.count||0)+' 项':result.configured?'连接失败：'+(storageCheckErrors[result.error]||'请检查已保存的连接配置'):'尚未配置'):'',!!result&&!result.connected);
        if(provider==='google_drive'&&result?.connected&&result.space_kind)target.textContent+=' · '+({my_drive:'个人空间',shared_drive:'共享云端硬盘',shared_with_me:'他人共享目录',unknown:'空间类型待确认'})[result.space_kind]+(result.folder_name?' · '+result.folder_name:'');
        if(accessDirty[provider]&&accessDraftRevision[provider]!==data.revision)target.textContent='配置已被更新，当前输入为未提交草稿。可重新读取已保存配置后核对。';
    }
}
function setAccessBusy(busy){accessBusy=busy;for(const formId of ['drive-access-form','qb-access-form'])for(const control of byId(formId).querySelectorAll('input,button'))control.disabled=busy;}
function leaveStorageAccess(){for(const id of ['storage-picker-dialog','local-storage-dialog'])byId(id)?.close();byId('drive-spaces-result')?.replaceChildren();accessVersion++;accessChecks={};accessDirty={google_drive:false,qbittorrent:false};accessDraftRevision={};accessData=null;setAccessBusy(false);byId('drive-access-form').reset();byId('qb-access-form').reset();}
async function reloadStorageAccess(provider){
    if(accessBusy||!currentUser)return;
    const identity=currentUser,version=++accessVersion;setAccessBusy(true);
    try{const data=await request('/api/v1/admin/storage/access');if(currentUser===identity&&configurationSurface()==='access'&&accessVersion===version){accessDirty[provider]=false;accessChecks[provider]=null;renderStorageAccess(data);}}
    catch(error){if(identity===currentUser&&configurationSurface()==='access'&&version===accessVersion)notify(error.message);}
    finally{if(version===accessVersion)setAccessBusy(false);}
}
async function saveStorageAccess(provider,event){
    event.preventDefault();if(!storageAccessReady(provider))return;
    const identity=currentUser,version=++accessVersion,revision=accessDraftRevision[provider]??accessData.revision;
    const google=provider==='google_drive';const form=event.currentTarget;const button=form.querySelector('button[type="submit"]');
    const body=google?{
        revision,enabled:byId('drive-access-enabled').checked,client_id:byId('drive-access-client-id').value.trim(),
        client_secret:byId('drive-access-client-secret').value.trim(),refresh_token:byId('drive-access-refresh-token').value.trim(),
        folder_id:byId('drive-access-folder-id').value.trim()
    }:{
        revision,enabled:byId('qb-access-enabled').checked,url:byId('qb-access-url').value.trim(),
        username:byId('qb-access-username').value.trim(),password:byId('qb-access-password').value
    };
    if(body.enabled&&!accessData.encryption_available){storageAccessMessage(provider,'无法保存：未配置 PANELIO_MEDIA_TRANSFER_KEY。请按上方提示设置密钥并重新创建容器。',true);return;}
    if(google&&!body.enabled&&!accessData.google_drive.configured&&(body.client_id||body.client_secret||body.refresh_token)){
        storageAccessMessage(provider,'已填写授权信息，请勾选“启用连接”后再保存。',true);return;
    }
    button.disabled=true;button.classList.add('is-loading');let saved=false;
    storageAccessMessage(provider,'正在保存连接配置…');
    setAccessBusy(true);
    try{
        await request('/api/v1/admin/storage/access/'+provider,{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});
        if(currentUser!==identity||configurationSurface()!=='access'||version!==accessVersion)return;
        saved=true;accessDirty[provider]=false;accessChecks[provider]=null;await loadPage();
        if(currentUser===identity&&configurationSurface()==='access'&&version===accessVersion)storageAccessMessage(provider,body.enabled?'连接配置已保存，请点击“测试连接”。':'连接已停用。');
    }catch(error){if(currentUser===identity&&configurationSurface()==='access'&&version===accessVersion)storageAccessMessage(provider,error.message,true);}
    finally{if(currentUser===identity&&version===accessVersion){if(saved){if(google){byId('drive-access-client-secret').value='';byId('drive-access-refresh-token').value='';}else byId('qb-access-password').value='';}setAccessBusy(false);}button.classList.remove('is-loading');}
}
async function checkStorageAccess(provider){
    if(!storageAccessReady(provider))return;
    if(accessDirty[provider]){storageAccessMessage(provider,'请先保存当前配置，再测试连接。',true);return;}
    if(!accessData[provider].configured){storageAccessMessage(provider,'连接尚未启用，请填写配置并勾选“启用连接”后保存。',true);return;}
    storageAccessMessage(provider,'正在测试已保存的连接，请稍候…');
    setAccessBusy(true);const identity=currentUser,version=++accessVersion;
    const button=byId(provider==='google_drive'?'drive-access-check':'qb-access-check');button.disabled=true;button.classList.add('is-loading');
    try{const result=await request('/api/v1/admin/storage/access/'+provider+'/check',{method:'POST'});if(identity===currentUser&&configurationSurface()==='access'&&version===accessVersion){accessChecks[provider]=result;renderStorageAccess(accessData);}}
    catch(error){if(identity===currentUser&&configurationSurface()==='access'&&version===accessVersion)storageAccessMessage(provider,error.message,true);}
    finally{if(version===accessVersion)setAccessBusy(false);button.classList.remove('is-loading');}
}
function resetStorageAccess(provider){
    if(accessBusy||!accessData)return;
    const revision=accessData.revision,identity=currentUser;
    byId('confirm-title').textContent='恢复部署配置';
    byId('confirm-description').textContent='删除此连接的数据库覆盖配置，并使用当前服务启动时的环境配置。未完成的传输会阻止此操作。';
    byId('confirm-error').textContent='';
    action=async()=>{await request('/api/v1/admin/storage/access/'+provider+'/reset',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({revision})});if(currentUser===identity){accessDirty[provider]=false;accessChecks[provider]=null;}};
    byId('confirm-dialog').showModal();
}
async function searchDriveFiles(reset=true){
    if(!integrationData?.google_drive_configured){return;}
    if(reset){drivePageStack=[''];drivePageToken='';driveQuery=byId('drive-search').value.trim();}
    const params=new URLSearchParams({q:driveQuery});if(drivePageToken)params.set('page_token',drivePageToken);
    try{const data=await request('/api/v1/admin/drive/files?'+params);driveFiles=data.files;driveNextToken=data.next_page_token||'';renderDriveFiles();}
    catch(error){notify(error.message);}
}
function renderDriveFiles(){
    byId('drive-file-list').replaceChildren(...driveFiles.map(file=>{
        const row=element('article','catalog-job');const heading=element('div','catalog-row-heading');
        heading.append(element('strong','',file.name),element('span','badge',file.mimeType||'Google Drive 文件'));
        row.append(heading,element('p','muted',formatBytes(file.size_bytes||0)+(file.modified?' · '+dateText(file.modified):'')));
        const action=integrationButton('下载到传输目录',()=>queueDriveDownload(file),!integrationData?.google_drive_configured||String(file.mimeType).startsWith('application/vnd.google-apps.'));heading.append(element('span','badge',file.driveId?'共享盘文件':file.ownedByMe===true?'个人盘文件':file.ownedByMe===false?'共享给我':'空间待识别'));row.append(action);return row;
    }));
    if(!driveFiles.length)byId('drive-file-list').append(element('p','empty',integrationData?.google_drive_configured?'没有匹配文件':'Google Drive 尚未配置'));
    byId('drive-prev').disabled=drivePageStack.length<=1;byId('drive-next').disabled=!driveNextToken;byId('drive-page').textContent=driveFiles.length+' 项';
}
async function checkIntegrationConnections(){
    byId('integration-check').disabled=true;byId('integration-check').classList.add('is-loading');
    try{integrationCheck=await request('/api/v1/admin/integrations/check',{method:'POST'});if(page==='integrations')renderIntegrationPage(integrationData);}
    catch(error){notify(error.message);}
    finally{byId('integration-check').disabled=false;byId('integration-check').classList.remove('is-loading');}
}
function confirmTelegramWebhook(){
    byId('confirm-title').textContent='注册 Telegram Webhook';
    byId('confirm-description').textContent='这会把当前 Bot 的接收入口切换到 Panelio 的公开 HTTPS 地址，并保留尚未处理的更新。';
    byId('confirm-error').textContent='';
	action=async()=>{
		await request('/api/v1/admin/integrations/telegram/webhook/register',{method:'POST'});
		const checks=integrationCheck?.integrations||{};
		integrationCheck={...integrationCheck,integrations:{...checks,telegram:{...(checks.telegram||{}),connected:true,webhook_registered:true}}};
		notify('Telegram Webhook 已注册');
	};
    byId('confirm-dialog').showModal();
}
function queueDriveDownload(file){
    const safeName=String(file.name||'drive-file').replace(/[\\/:*?"<>|\u0000-\u001f]/g,'_').trim()||'drive-file';
    openCatalogForm('下载 Google Drive 文件',[{key:'target_path',label:'传输目录内的相对目标路径',value:safeName,maxLength:2048}],async form=>{
        const target=form.get('target_path');
        await request('/api/v1/admin/storage/jobs',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({kind:'drive_download',file_id:file.id,target_path:target})});
    },'下载写入配置的可写传输目录，完成后校验大小与 MD5。任务不会覆盖已有目标文件。');
}
async function controlStorageJob(id,action){
    if(storageBusy)return;storageBusy=true;
    try{await request('/api/v1/admin/storage/jobs/'+id+'/control',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action})});await loadPage();}
    catch(error){notify(error.message);}
    finally{storageBusy=false;}
}
async function renderStorageRefresh(){await loadPage();}
byId('storage-status').addEventListener('change',()=>{storageOffset=0;loadPage();});
byId('storage-kind').addEventListener('change',()=>{storageOffset=0;loadPage();});
byId('storage-refresh').addEventListener('click',renderStorageRefresh);
byId('integration-check').addEventListener('click',checkIntegrationConnections);
byId('drive-access-form').addEventListener('submit',event=>saveStorageAccess('google_drive',event));
byId('qb-access-form').addEventListener('submit',event=>saveStorageAccess('qbittorrent',event));
byId('drive-access-check').addEventListener('click',()=>checkStorageAccess('google_drive'));
byId('qb-access-check').addEventListener('click',()=>checkStorageAccess('qbittorrent'));
for(const [provider,prefix]of [['google_drive','drive'],['qbittorrent','qb']]){
    byId(prefix+'-access-form').addEventListener('input',()=>{accessDirty[provider]=true;});
    byId(prefix+'-access-reset').addEventListener('click',()=>resetStorageAccess(provider));
    byId(prefix+'-access-reload').addEventListener('click',()=>reloadStorageAccess(provider));
}
byId('drive-search-form').addEventListener('submit',event=>{event.preventDefault();searchDriveFiles(true);});
byId('drive-next').addEventListener('click',()=>{if(!driveNextToken)return;drivePageStack.push(driveNextToken);drivePageToken=driveNextToken;searchDriveFiles(false);});
byId('drive-prev').addEventListener('click',()=>{if(drivePageStack.length<=1)return;drivePageStack.pop();drivePageToken=drivePageStack[drivePageStack.length-1];searchDriveFiles(false);});
for(const direction of ['prev','next'])byId('storage-'+direction).addEventListener('click',()=>{storageOffset=Math.max(0,storageOffset+(direction==='prev'?-pageSize:pageSize));loadPage();});

const spaceButton=integrationButton('识别个人盘 / 共享盘',async()=>{if(accessBusy||!currentUser)return;const identity=currentUser,version=accessVersion;spaceButton.disabled=true;try{const data=await request('/api/v1/admin/drive/spaces');if(identity!==currentUser||configurationSurface()!=='access'||version!==accessVersion)return;const names={my_drive:'个人空间',shared_drive:'共享云端硬盘',shared_with_me:'他人共享目录',unknown:'空间类型待确认'};const target=byId('drive-spaces-result');target.replaceChildren(element('p','',names[data.space_kind]+' · '+data.folder_name));for(const drive of data.shared_drives||[]){const row=element('p','muted');row.append(element('strong','',drive.name),document.createTextNode(' · '+drive.id));target.append(row);}if(data.next_page_token)target.append(element('p','muted','仅展示前 100 个共享盘；可通过文件夹 ID 直接添加其他目录。'));}catch(error){if(identity===currentUser)notify(error.message);}finally{spaceButton.disabled=false;}});
const driveAccountCard=byId('access-drive-status').closest('article');const spacesResult=element('div','card-body');spacesResult.id='drive-spaces-result';driveAccountCard.append(spaceButton,spacesResult);
