'use strict';

Object.assign(errorMessages,{invalid_drive_query:'文件夹 ID、搜索条件或分页参数无效，请重新打开云盘。'});

const cloudSpaceNames = {my_drive:'个人云盘',shared_drive:'共享云端硬盘',shared_with_me:'他人共享目录',unknown:'Google Drive'};
let cloudSpaces = {data:null,error:'',pending:null,identity:null,revision:null,version:0};
const driveBrowser = {folder:'',query:'',space:'',tokens:[''],index:0,data:null,access:null,view:'list'};

// Keep account configuration in dialogs and use the page for actual storage sources.
const cloudSection = byId('access-section');
cloudSection.className = 'cloud-workspace';
const localAccount = byId('access-local-status').closest('article');
localAccount.classList.add('cloud-account-card','cloud-local-card');
localAccount.dataset.cloudProvider = 'local';
const localHeading = localAccount.querySelector('.card-header');
localHeading.querySelector('h2').classList.remove('storage-provider-heading');
const localLogo = localHeading.querySelector('img');
const localIdentity = localHeading.querySelector('div');
const localCopy = element('div');localCopy.append(...localIdentity.childNodes);
localIdentity.className = 'cloud-account-identity';localIdentity.append(localLogo,localCopy);
const localActions = element('div','cloud-account-actions');
localActions.append(workspaceButton('查看挂载','settings',openLocalStorage,'button small'));
const localManage = element('a','button small cloud-browse','管理媒体来源');localManage.href='#media';localActions.append(localManage);localAccount.append(localActions);
const cloudAccounts = element('div','cloud-account-grid');cloudAccounts.id='cloud-account-grid';
const sharedAccounts = element('div','cloud-shared-accounts');sharedAccounts.id='cloud-shared-accounts';
const cloudAddCard = workspaceButton('','',()=>storagePicker.showModal(),'cloud-add-card');cloudAddCard.setAttribute('aria-label','添加云盘连接');
cloudAddCard.append(icon('plus'),element('strong','','添加云盘'),element('span','','选择存储类型，接入新的连接'));
cloudAccounts.append(driveAccountCard,localAccount,cloudAddCard);
const serviceSection=element('section','cloud-service-section'),serviceHeading=element('div','cloud-service-heading');
serviceHeading.append(element('h2','','传输服务'),element('span','muted','MP 整理目录 → 内置上传服务 → 云盘'));
const legacyQB=byId('access-qb-status').closest('article');legacyQB.hidden=true;
serviceSection.append(serviceHeading,legacyQB);
cloudSection.append(cloudAccounts,serviceSection);
byId('google_drive-account-info').append(spacesResult);
driveAccountCard.querySelector('.cloud-account-actions').insertBefore(spaceButton,driveAccountCard.querySelector('.cloud-browse'));
const filterBar=element('div','cloud-filter-bar'),filterLabel=element('label','cloud-search');
const cloudSearch=element('input');cloudSearch.type='search';cloudSearch.placeholder='搜索云盘名称或类型';cloudSearch.setAttribute('aria-label','搜索云盘');
filterLabel.append(icon('search'),cloudSearch);
const cloudFilter=element('div','cloud-status-filters');cloudFilter.setAttribute('role','group');cloudFilter.setAttribute('aria-label','按状态筛选云盘');let cloudStatus='';
const cloudType=element('select');cloudType.setAttribute('aria-label','按网盘类型筛选');for(const [value,name]of [['','全部网盘类型'],['google_drive','Google Drive'],['local','本地磁盘']])cloudType.append(new Option(name,value));
const cloudCount=element('span','muted');cloudCount.id='cloud-source-count';
const cloudView=element('div','cloud-view-switch');cloudView.setAttribute('role','group');cloudView.setAttribute('aria-label','云盘视图');for(const [view,name,key]of [['grid','卡片','grid'],['list','列表','file']]){const button=workspaceButton(name,key,()=>{cloudAccounts.classList.toggle('cloud-account-list',view==='list');for(const b of cloudView.children)b.setAttribute('aria-pressed',String(b===button));},'button small');button.setAttribute('aria-pressed',String(view==='grid'));cloudView.append(button);}
filterBar.append(filterLabel,cloudFilter,cloudType,cloudCount,cloudView);cloudSection.prepend(filterBar);
const cloudEmpty=element('p','cloud-filter-empty','没有匹配的云盘，请调整搜索或筛选条件。');cloudEmpty.hidden=true;cloudAccounts.after(cloudEmpty);
cloudSearch.addEventListener('input',filterCloudAccounts);cloudType.addEventListener('change',filterCloudAccounts);

function cloudInfoRow(label,value){const row=element('div','cloud-info-row');row.append(element('span','',label),element('strong','',value||'—'));return row;}
function clearCloudSpaces(){cloudSpaces={data:null,error:'',pending:null,identity:null,revision:null,version:cloudSpaces.version+1};spacesResult.replaceChildren();sharedAccounts.replaceChildren();}
function filterCloudAccounts(){
    const query=cloudSearch.value.trim().toLowerCase(),cards=[driveAccountCard,localAccount];let visible=0;
    for(const card of cards){card.hidden=!!((query&&!card.textContent.toLowerCase().includes(query))||(cloudStatus&&card.dataset.cloudState!==cloudStatus)||(cloudType.value&&card.dataset.cloudProvider!==cloudType.value));if(!card.hidden)visible++;}
    cloudFilter.replaceChildren(...[['','全部',cards.length],['configured','已接入',cards.filter(c=>c.dataset.cloudState==='configured').length],['unconfigured','待配置',cards.filter(c=>c.dataset.cloudState==='unconfigured').length]].map(([value,name,count])=>{const b=workspaceButton('','',()=>{cloudStatus=value;filterCloudAccounts();},'');b.setAttribute('aria-pressed',String(value===cloudStatus));b.append(element('span','',name),element('small','',count));return b;}));
    cloudEmpty.hidden=visible>0;cloudCount.textContent=visible+' / '+cards.length+' 个挂载';
}
function renderCloudAccounts(data){
    const drive=data.google_drive,qb=data.qbittorrent;
    if(!drive.configured&&cloudSpaces.data)clearCloudSpaces();
    driveAccountCard.dataset.cloudState=drive.configured?'configured':'unconfigured';
    localAccount.dataset.cloudState=data.local.media_available?'configured':'unconfigured';
    const qbInfo=byId('qbittorrent-account-info');qbInfo.replaceChildren(cloudInfoRow('服务地址',qb.url||'尚未配置'),cloudInfoRow('完成目录',qb.completed_root||'尚未挂载'));
    renderCloudSpaceCards();filterCloudAccounts();
    if(drive.configured)void readCloudSpaces(data);
}
async function readCloudSpaces(config,force=false){
    if(!currentUser||!config?.google_drive.configured)return null;
    if(cloudSpaces.identity===currentUser&&cloudSpaces.revision===config.revision){
        if(cloudSpaces.pending)return cloudSpaces.pending;
        if(!force&&(cloudSpaces.data||cloudSpaces.error))return cloudSpaces.data;
    }
    const identity=currentUser,version=cloudSpaces.version+1;
    cloudSpaces={data:cloudSpaces.identity===identity&&cloudSpaces.revision===config.revision?cloudSpaces.data:null,error:'',identity,revision:config.revision,version,pending:null};
    const pending=(async()=>{
        try{
            const data=await request('/api/v1/admin/drive/spaces');
            if(currentUser!==identity||cloudSpaces.version!==version)return null;
            cloudSpaces.data=data;return data;
        }catch(error){if(currentUser===identity&&cloudSpaces.version===version)cloudSpaces.error=error.message;return null;}
        finally{if(cloudSpaces.version===version){cloudSpaces.pending=null;spaceButton.disabled=false;renderCloudSpaceCards();renderDriveNavigation();}}
    })();
    cloudSpaces.pending=pending;spaceButton.disabled=true;renderCloudSpaceCards();return pending;
}
function refreshCloudSpaceCards(){if(!accessBusy&&accessData?.google_drive.configured)return readCloudSpaces(accessData,true);}
function renderCloudSpaceCards(){
    const configured=accessData?.google_drive.configured??driveBrowser.access?.google_drive.configured;
    const data=cloudSpaces.data;spacesResult.replaceChildren();sharedAccounts.replaceChildren();
    if(!configured){spacesResult.append(element('p','cloud-account-hint','连接个人云盘与共享云端硬盘'),element('p','muted','填写 OAuth 授权后即可浏览文件。'));}
    else if(data){
        spacesResult.append(cloudInfoRow('授权账号','1 个 Google 连接'),cloudInfoRow('默认空间',data.folder_name),cloudInfoRow('可用共享空间',(data.shared_drives||[]).length+' 个'));
        const spaces=element('div','cloud-account-spaces');spaces.append(element('span','','个人空间与共享空间统一从“浏览文件”进入'));spacesResult.append(spaces);
        if(data.next_page_token)spacesResult.append(element('p','muted','已读取前 100 个共享盘。'));
    }else{spacesResult.append(element('p',cloudSpaces.error?'cloud-inline-error':'muted',cloudSpaces.error||'正在读取个人盘与共享盘…'));}
    filterCloudAccounts();
}

const driveSection=element('section','drive-browser');driveSection.id='drive-section';driveSection.hidden=true;
driveSection.innerHTML=`<aside class="drive-navigation"><div class="drive-navigation-heading"><strong>云盘导航</strong><a href="#access" title="管理云盘" aria-label="管理云盘">⚙</a></div><div id="drive-navigation-list"></div><a class="drive-manage-link" href="#access">管理云盘与连接</a></aside><div class="drive-main"><div class="drive-browser-toolbar"><div class="drive-path-row"><button type="button" class="icon-button" id="drive-folder-up" aria-label="返回上级目录">←</button><nav id="drive-breadcrumbs" aria-label="当前文件夹路径"></nav></div><div class="drive-browser-tools"><form id="drive-browser-search" class="drive-search"><label><span class="sr-only">搜索当前文件夹</span><input id="drive-browser-query" type="search" maxlength="200" placeholder="搜索当前文件夹"></label><button class="icon-button" aria-label="搜索文件" type="submit"></button></form><div class="drive-view-switch" role="group" aria-label="文件显示方式"><button type="button" id="drive-view-list" class="icon-button" aria-label="列表视图" aria-pressed="true">☰</button><button type="button" id="drive-view-grid" class="icon-button" aria-label="网格视图" aria-pressed="false"></button></div></div></div><div class="drive-folder-heading"><div><h2 id="drive-folder-title">Google Drive</h2><p id="drive-folder-subtitle" class="muted">读取云盘目录</p></div><button type="button" id="drive-browser-reload" class="button small"></button></div><div id="drive-browser-message" role="status" hidden></div><div id="drive-browser-files" class="drive-file-content"></div><div class="drive-browser-footer"><span id="drive-browser-count" class="muted"></span><div class="inline-actions"><button id="drive-browser-prev" class="button small" type="button">上一页</button><span id="drive-browser-page" class="muted"></span><button id="drive-browser-next" class="button small" type="button">下一页</button></div></div></div>`;
cloudSection.after(driveSection);
byId('drive-browser-search').querySelector('button').append(icon('search'));byId('drive-view-grid').append(icon('grid'));byId('drive-browser-reload').append(icon('refresh'),document.createTextNode('刷新目录'));
const cloudFileDialog=addWorkspaceDialog('cloud-file-dialog','cloud-file-dialog',`<div class="dialog-header"><h2>文件详情</h2><button type="button" class="icon-button" aria-label="关闭文件详情">×</button></div><dl id="cloud-file-details" class="dialog-body access-paths"></dl><div class="dialog-footer"><button type="button" class="button primary" id="cloud-file-download">下载到传输目录</button></div>`);
cloudFileDialog.querySelector('.icon-button').addEventListener('click',()=>cloudFileDialog.close());

function driveRoute(folder='',query='',space=driveBrowser.space){const params=new URLSearchParams();if(folder)params.set('folder_id',folder);if(query)params.set('q',query);if(folder&&space&&space!=='default')params.set('space_id',space);return adminPageURL('drive',params.toString());}
function navigateDrive(folder='',query='',space=driveBrowser.space){driveBrowser.space=space;const route=driveRoute(folder,query,space);if(location.hash===route)loadPage();else location.hash=route;}
function clearDriveBrowser(){clearCloudSpaces();driveBrowser.data=null;driveBrowser.access=null;driveBrowser.folder='';driveBrowser.query='';driveBrowser.space='';driveBrowser.tokens=[''];driveBrowser.index=0;cloudSearch.value='';cloudStatus='';cloudType.value='';cloudAccounts.classList.remove('cloud-account-list');byId('drive-browser-files').replaceChildren();byId('drive-navigation-list').replaceChildren();cloudFileDialog.close();}
function prepareDriveBrowser(route){
    const folder=route.get('folder_id')||'',query=route.get('q')||'';
    if(!folder)driveBrowser.space='default';else if(route.has('space_id'))driveBrowser.space=route.get('space_id');else if(cloudSpaces.data?.shared_drives?.some(s=>s.id===folder))driveBrowser.space=folder;
    if(folder!==driveBrowser.folder||query!==driveBrowser.query){cloudFileDialog.close();driveBrowser.data=null;driveBrowser.folder=folder;driveBrowser.query=query;driveBrowser.tokens=[''];driveBrowser.index=0;}
    byId('drive-browser-query').value=query;byId('breadcrumb-section').textContent='云盘管理';
    if(!driveBrowser.data){byId('drive-browser-files').replaceChildren(element('p','drive-feedback','正在读取文件夹…'));byId('drive-breadcrumbs').replaceChildren();byId('drive-folder-title').textContent='Google Drive';byId('drive-folder-subtitle').textContent='正在读取云端目录';}
}
async function loadDriveBrowser(config,options,version){
    driveBrowser.access=config;renderDriveNavigation();
    if(!config.google_drive.configured){
        clearCloudSpaces();driveBrowser.data=null;renderDriveNavigation();byId('drive-breadcrumbs').replaceChildren();byId('drive-folder-title').textContent='Google Drive';byId('drive-folder-subtitle').textContent='尚未连接';byId('drive-browser-message').hidden=true;byId('drive-browser-files').replaceChildren();const empty=element('div','drive-feedback');empty.append(icon('cloud'),element('strong','','尚未连接 Google Drive'),element('p','muted','先添加云盘并保存授权，即可浏览文件夹与文件。'));const link=element('a','button primary','前往云盘管理');link.href='#access';empty.append(link);byId('drive-browser-files').append(empty);renderDrivePagination();return;
    }
    const params=new URLSearchParams({folder_id:driveBrowser.folder,q:driveBrowser.query,page_token:driveBrowser.tokens[driveBrowser.index]||''});
    const identity=currentUser;byId('drive-browser-message').hidden=true;
    try{
        const data=await request('/api/v1/admin/drive/files?'+params,options);
        if(currentUser!==identity||version!==loadingVersion||page!=='drive')return;
        driveBrowser.data=data;driveBrowser.space=data.space_kind==='shared_drive'?(data.folder.driveId||data.breadcrumbs?.[0]?.id):'default';if(driveBrowser.space===cloudSpaces.data?.folder_id)driveBrowser.space='default';renderDriveFolder();void readCloudSpaces(config);
    }catch(error){
        if(error.name==='AbortError'||currentUser!==identity||version!==loadingVersion||page!=='drive')return;
        if(error.status===401||error.status===403)throw error;
        driveBrowser.data=null;byId('drive-browser-files').replaceChildren();byId('drive-folder-subtitle').textContent='目录读取失败';
        const message=byId('drive-browser-message');message.hidden=false;message.className='drive-feedback drive-error';message.replaceChildren(icon('cloud'),element('strong','','暂时无法读取此文件夹'),element('p','muted',error.message),workspaceButton('重新读取','refresh',loadPage,'button small'));renderDrivePagination();
    }
}
function renderDriveNavigation(){
    const target=byId('drive-navigation-list');target.replaceChildren();
    const data=cloudSpaces.data,root=data?.folder_id||'',current=driveBrowser.data?.folder;
    const heading=element('p','drive-navigation-label','Google Drive');target.append(heading);
    const inDefault=driveBrowser.space==='default'||driveBrowser.space===root;
    const add=(id,name,kind,personal=false)=>{const button=workspaceButton('','',()=>navigateDrive(personal?'':id,'',personal?'default':id),'drive-navigation-item');button.append(storageProviderImage('google_drive'),element('span','',name),element('small','',kind));const active=personal?inDefault:!inDefault&&driveBrowser.space===id;button.setAttribute('aria-current',String(active));target.append(button);};
    add(root,data?.folder_name||'默认云盘目录',cloudSpaceNames[data?.space_kind]||'已保存连接',true);
    if(data?.shared_drives?.length){target.append(element('p','drive-navigation-label','共享云端硬盘'));for(const shared of data.shared_drives)if(shared.id!==root)add(shared.id,shared.name,'共享盘');}
    if(cloudSpaces.error)target.append(element('p','drive-navigation-note',cloudSpaces.error));
}
function renderDrivePagination(){
    const files=driveBrowser.data?.files||[];byId('drive-browser-count').textContent=driveBrowser.data?'本页 '+files.length+' 项':'';
    byId('drive-browser-page').textContent=driveBrowser.data?'第 '+(driveBrowser.index+1)+' 页':'';
    byId('drive-browser-prev').disabled=!driveBrowser.data||driveBrowser.index===0;byId('drive-browser-next').disabled=!driveBrowser.data?.next_page_token;
    byId('drive-folder-up').disabled=!(driveBrowser.data?.breadcrumbs?.length>1);
}
function driveFileKind(file){if(file.mimeType==='application/vnd.google-apps.folder')return '文件夹';if(file.mimeType?.startsWith('video/'))return '视频';if(file.mimeType?.startsWith('audio/'))return '音频';if(file.mimeType?.startsWith('image/'))return '图片';return '文件';}
function driveFileIcon(file){const kind=driveFileKind(file),box=element('span','drive-file-icon '+(kind==='文件夹'?'is-folder':kind==='视频'?'is-video':''));box.append(icon(kind==='文件夹'?'folder':kind==='视频'?'media':'file'));return box;}
function openDriveFile(file){
    if(driveFileKind(file)==='文件夹'){navigateDrive(file.id);return;}
    const details=byId('cloud-file-details');details.replaceChildren();
    for(const [label,value]of [['文件名',file.name],['类型',file.mimeType],['大小',formatBytes(file.size_bytes||0)],['修改时间',dateText(file.modifiedTime||file.modified)],['文件 ID',file.id]])details.append(element('dt','',label),element('dd','',value));
    const download=byId('cloud-file-download');download.disabled=String(file.mimeType).startsWith('application/vnd.google-apps.');download.onclick=()=>{cloudFileDialog.close();queueDriveDownload(file);};cloudFileDialog.showModal();
}
function renderDriveFolder(){
    const data=driveBrowser.data;if(!data)return;
    byId('drive-folder-title').textContent=data.folder.name;byId('drive-folder-subtitle').textContent=(cloudSpaceNames[data.space_kind]||'Google Drive')+(driveBrowser.query?' · 搜索“'+driveBrowser.query+'”':'');
    const trail=byId('drive-breadcrumbs');trail.replaceChildren();
    const root=workspaceButton('Google Drive','cloud',()=>navigateDrive(),'drive-breadcrumb');trail.append(root);
    (data.breadcrumbs||[]).forEach((crumb,index,all)=>{trail.append(element('span','drive-path-separator','›'));const button=workspaceButton(crumb.name,'',()=>navigateDrive(crumb.id),'drive-breadcrumb');button.disabled=index===all.length-1;trail.append(button);});
    const target=byId('drive-browser-files');target.replaceChildren();target.className='drive-file-content '+(driveBrowser.view==='grid'?'drive-grid-view':'');
    const files=[...(data.files||[])].sort((a,b)=>(driveFileKind(b)==='文件夹')-(driveFileKind(a)==='文件夹')||a.name.localeCompare(b.name,'zh-CN',{numeric:true}));
    if(!files.length){const empty=element('div','drive-feedback');empty.append(icon('folder'),element('strong','',driveBrowser.query?'没有匹配的文件':'文件夹为空'),element('p','muted',driveBrowser.query?'调整关键词后重新搜索。':'此目录当前没有可显示的文件。'));target.append(empty);}
    else if(driveBrowser.view==='grid'){
        for(const file of files){const card=workspaceButton('','',()=>openDriveFile(file),'drive-file-tile');card.append(driveFileIcon(file),element('strong','',file.name),element('small','muted',driveFileKind(file)==='文件夹'?'文件夹':formatBytes(file.size_bytes||0)));target.append(card);}
    }else{
        const table=element('table','drive-file-table'),thead=element('thead'),headers=element('tr');for(const title of ['名称','类型','大小','修改时间','操作'])headers.append(element('th','',title));thead.append(headers);const body=element('tbody');
        for(const file of files){const row=element('tr'),name=element('td'),button=workspaceButton('','',()=>openDriveFile(file),'drive-file-name');button.append(driveFileIcon(file),element('span','',file.name));button.title=file.name;name.append(button);row.append(name,element('td','drive-type-cell',driveFileKind(file)),element('td','drive-size-cell',driveFileKind(file)==='文件夹'?'—':formatBytes(file.size_bytes||0)),element('td','drive-modified-cell',dateText(file.modifiedTime||file.modified)));const actions=element('td','drive-file-actions');actions.append(workspaceButton(driveFileKind(file)==='文件夹'?'打开':'详情','',()=>openDriveFile(file),'button small'));row.append(actions);body.append(row);}
        table.append(thead,body);target.append(table);
    }
    renderDrivePagination();renderDriveNavigation();
}
byId('drive-browser-search').addEventListener('submit',event=>{event.preventDefault();navigateDrive(driveBrowser.folder,byId('drive-browser-query').value.trim());});
byId('drive-folder-up').addEventListener('click',()=>{const trail=driveBrowser.data?.breadcrumbs||[];if(trail.length>1)navigateDrive(trail[trail.length-2].id);});
byId('drive-browser-reload').addEventListener('click',loadPage);
for(const direction of ['prev','next'])byId('drive-browser-'+direction).addEventListener('click',()=>{if(byId('content').getAttribute('aria-busy')==='true')return;if(direction==='next'&&driveBrowser.data?.next_page_token){driveBrowser.tokens[driveBrowser.index+1]=driveBrowser.data.next_page_token;driveBrowser.index++;}else if(direction==='prev'&&driveBrowser.index>0)driveBrowser.index--;else return;loadPage();});
for(const mode of ['list','grid'])byId('drive-view-'+mode).addEventListener('click',()=>{driveBrowser.view=mode;for(const key of ['list','grid'])byId('drive-view-'+key).setAttribute('aria-pressed',String(key===mode));renderDriveFolder();});
