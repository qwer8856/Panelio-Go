'use strict';

let uploadState=null,uploadBusy=false;
byId('access-qb-root').hidden=true;byId('access-qb-root').previousElementSibling.hidden=true;
const organizedPathValue=element('dd');localAccount.querySelector('dl').append(element('dt','','MP 整理目录'),organizedPathValue);
Object.assign(errorMessages,{invalid_upload_settings:'上传并发须为 1–64 的整数，稳定等待为 5–3600 秒，目录须位于 MP 挂载范围内。',organized_root_unavailable:'请先把 MP 整理目录挂载到 /organized，并配置 PANELIO_MEDIA_ORGANIZED_ROOT 后重新创建容器。',organized_directory_unavailable:'MP 整理目录不存在或不可读取，请核对挂载和相对目录。',organized_source_changed:'源文件已经变化，请重新扫描整理目录，为新版本创建上传任务。'});
const uploadCard=element('article','card cloud-account-card upload-service-card');uploadCard.innerHTML=`<div class="card-header"><div class="cloud-account-identity"><div id="upload-service-logo"></div><div><h2>内置上传服务</h2><p class="muted">接收 MoviePilot 整理文件，保留目录结构上传</p></div></div><span id="upload-service-status" class="badge"></span></div><div id="upload-service-info" class="cloud-account-info"></div><div class="cloud-account-actions"><button type="button" class="button small" id="upload-settings-open">上传设置</button><button type="button" class="button small" id="upload-scan-now">扫描整理目录</button><a class="button small cloud-browse" href="#storage?kind=organized_upload">上传队列</a></div>`;
uploadCard.querySelector('#upload-service-logo').append(storageProviderImage('upload'));serviceSection.append(uploadCard);
const uploadDialog=addWorkspaceDialog('upload-settings-dialog','upload-settings-dialog',`<form id="upload-settings-form"><div class="dialog-header"><h2>内置上传设置</h2><button type="button" class="icon-button" aria-label="关闭上传设置">×</button></div><div class="dialog-body"><p class="upload-flow">MP 整理目录 <span>→</span> 内置上传服务 <span>→</span> Google Drive</p><p class="muted upload-settings-hint">选择整理完成的目录与目标云盘。上传会保留文件夹层级，同时处理视频、NFO、海报和字幕。</p><div class="config-grid"><label class="full-width">MP 整理目录<input name="directory" value="." maxlength="512" required placeholder="挂载目录下的相对路径，例如 Movies"></label><label class="full-width">目标云盘文件夹 ID<input name="folder_id" maxlength="200" placeholder="留空使用 Google Drive 默认目录"></label><label>同时上传文件数<input name="concurrency" type="number" min="1" max="64" step="1" value="4" required></label><label>文件稳定等待（秒）<input name="quiet_seconds" type="number" min="5" max="3600" step="1" value="60" required></label><label class="full-width upload-auto"><input name="enabled" type="checkbox">自动扫描并上传整理完成的文件</label></div><p class="muted upload-settings-hint">稳定等待期间文件大小或修改时间有变化会重新计时；已有上传记录会去重，上传成功保留本地原文件。</p><p id="upload-settings-message" role="status"></p></div><div class="dialog-footer"><button type="button" class="button" id="upload-settings-cancel">取消</button><button type="submit" class="button primary" id="upload-settings-save">保存设置</button></div></form>`);
uploadDialog.querySelector('[name=directory]').after(workspaceButton('选择整理目录','folder',()=>openSourcePicker('organized',(path)=>{uploadDialog.querySelector('[name=directory]').value=path;}),'button small'));
uploadDialog.querySelector('[name=folder_id]').after(workspaceButton('选择目标云盘目录','cloud',()=>openSourcePicker('google_drive',(id)=>{uploadDialog.querySelector('[name=folder_id]').value=id;}),'button small'));
uploadDialog.setAttribute('aria-label','内置上传设置');
byId('storage-transfer-options').replaceChildren(workspaceButton('内置上传服务','cloud',()=>{storagePicker.close();openUploadSettings();},'storage-picker-option'));
function renderUploadService(data){
    uploadState=data;const config=data.data,counts=data.counts||{};
    organizedPathValue.textContent=data.root_available?(data.root_path||'/organized'):'尚未挂载';
    const status=byId('upload-service-status');status.className='badge '+(data.root_available?'success':'');status.textContent=data.root_available?(config.enabled?'自动上传已启用':'已就绪'):'待挂载整理目录';
    byId('upload-service-info').replaceChildren(cloudInfoRow('来源目录',(data.root_path||'/organized')+(config.directory==='.'?'':'/'+config.directory)),cloudInfoRow('上传并发',config.concurrency+' 个文件'),cloudInfoRow('待上传 / 上传中',(counts.queued||0)+' / '+(counts.running||0)));
    byId('upload-scan-now').disabled=!data.root_available||uploadBusy;
    for(const button of storageTypeTabs.querySelectorAll('button'))button.setAttribute('aria-selected',String(button.dataset.tabKey===byId('storage-kind').value));
}
async function openUploadSettings(){
    if(uploadBusy)return;
    try{const identity=currentUser,requestedPage=page;const data=await request('/api/v1/admin/storage/upload');if(currentUser!==identity||!currentUser||page!==requestedPage)return;renderUploadService(data);const form=byId('upload-settings-form');for(const key of ['directory','folder_id','concurrency','quiet_seconds'])form.elements[key].value=data.data[key];form.elements.enabled.checked=data.data.enabled;byId('upload-settings-message').textContent=data.root_available?'':'尚未挂载 MP 整理目录，请先在部署中配置 /organized。';uploadDialog.showModal();}catch(error){notify(error.message);}
}
byId('upload-settings-open').addEventListener('click',openUploadSettings);
for(const node of [byId('upload-settings-cancel'),uploadDialog.querySelector('.icon-button')])node.addEventListener('click',()=>{if(!uploadBusy)uploadDialog.close();});
byId('upload-settings-form').addEventListener('submit',async event=>{
    event.preventDefault();if(uploadBusy||!uploadState)return;const form=event.currentTarget,identity=currentUser;const revision=uploadState.revision;
    const data={directory:form.elements.directory.value.trim(),folder_id:form.elements.folder_id.value.trim(),concurrency:Number(form.elements.concurrency.value),quiet_seconds:Number(form.elements.quiet_seconds.value),enabled:form.elements.enabled.checked};
    const message=byId('upload-settings-message');uploadBusy=true;byId('upload-settings-save').disabled=true;message.textContent='正在保存…';
    try{await request('/api/v1/admin/settings/upload',workspaceJSON('PUT',{revision,data}));if(currentUser!==identity)return;const updated=await request('/api/v1/admin/storage/upload');if(currentUser!==identity)return;renderUploadService(updated);message.className='muted';message.textContent='设置已保存，上传并发立即用于后续任务。';}
    catch(error){if(currentUser===identity){message.className='error-message';message.textContent=error.message;}}
    finally{uploadBusy=false;byId('upload-settings-save').disabled=false;}
});
byId('upload-scan-now').addEventListener('click',async()=>{
    if(uploadBusy)return;uploadBusy=true;byId('upload-scan-now').disabled=true;const identity=currentUser;
    try{const result=await request('/api/v1/admin/storage/upload/scan',{method:'POST'});if(currentUser!==identity)return;await loadPage();notify('扫描 '+result.seen+' 个文件 · 新增上传 '+result.queued+' · 等待稳定 '+result.waiting+' · 已有记录 '+result.existing+(result.truncated?'；本轮已到上限，下轮继续。':''));}
    catch(error){if(currentUser===identity)notify(error.message);}
    finally{uploadBusy=false;byId('upload-scan-now').disabled=!uploadState?.root_available;}
});
function clearUploadUI(){uploadState=null;uploadBusy=false;uploadDialog.close();byId('upload-settings-form').reset();byId('upload-settings-message').textContent='';}
