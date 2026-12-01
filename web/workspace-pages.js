'use strict';

Object.assign(errorMessages,{google_optimization_disabled:'当前节点未启用 Google IP 优选',invalid_google_download_host:'请输入受支持的 Google 下载域名',google_probe_cooldown:'该域名正在检测或冷却中，请一分钟后重试',google_probe_failed:'未能完成连接检测，继续使用系统 DNS'});
for(const [key,label]of [['account_created','新建用户'],['account_configured','修改用户资料'],['entry_created','新建线路'],['entry_configured','修改线路'],['entry_deleted','移除线路'],['entry_config_viewed','查看反代配置']])byId('audit-action').append(new Option(label,key));

// Keep the original forms and their handlers; arrange each workbench independently.
function workspaceTabs(parent,items,onSelect,initial){
    const tabs=element('div','workspace-tabs');tabs.setAttribute('role','tablist');
    for(const [key,label,unavailable]of items){const button=workspaceButton(label,'',()=>{for(const sibling of tabs.children)sibling.setAttribute('aria-selected',String(sibling===button));onSelect(key);},'');button.dataset.tabKey=key;button.setAttribute('role','tab');button.setAttribute('aria-selected',String(key===initial));if(unavailable){button.disabled=true;button.title='此功能尚未接入';}tabs.append(button);}parent.prepend(tabs);return tabs;
}
function workspaceSelectTabs(sectionId,selectId,labels){
    const select=byId(selectId);const tabs=workspaceTabs(byId(sectionId),labels||[...select.options].map(option=>[option.value,option.textContent]),key=>{select.value=key;select.dispatchEvent(new Event('change',{bubbles:true}));},select.value);
    select.closest('label').classList.add('compact-native-filter');select.addEventListener('change',()=>{for(const button of tabs.children)button.setAttribute('aria-selected',String(button.dataset.tabKey===select.value));});
    return tabs;
}
function workspaceDisabledNotice(parent,text){const note=element('p','workspace-module-note',text);parent.append(note);}

const mediaSection=byId('media-section');mediaSection.className='library-workspace';
const mediaMain=element('div','card library-main');mediaMain.append(...mediaSection.childNodes);const librarySidebar=element('aside','library-sidebar');
librarySidebar.append(element('h2','','媒体库'),workspaceButton('新建媒体库','plus',()=>openLibraryForm(null),'button small'));const libraryNavigation=element('div');libraryNavigation.id='workspace-library-nav';librarySidebar.append(libraryNavigation);mediaSection.append(librarySidebar,mediaMain);
const folderNavigation=element('div','catalog-folder-navigation');folderNavigation.id='catalog-folder-navigation';librarySidebar.append(folderNavigation);
function selectCatalogFolder(source,directory=''){catalogFolder={source:Number(source),directory};offsets.media=0;loadPage();}
function renderCatalogFolders(){
    folderNavigation.replaceChildren(element('h3','','来源与目录'));
    const label=element('label','','媒体来源'),select=element('select');select.setAttribute('aria-label','媒体来源');select.append(new Option('全部来源与目录','0'));
    for(const source of catalogData.sources.filter(s=>s.enabled&&(!byId('media-library').value||s.library_id===Number(byId('media-library').value))))select.append(new Option((source.kind==='google_drive'?'Google · ':'本地 · ')+source.name,String(source.id)));
    select.value=String(catalogFolder.source);select.addEventListener('change',()=>selectCatalogFolder(select.value));label.append(select);folderNavigation.append(label);
    if(!catalogFolder.source){folderNavigation.append(element('p','muted','选择来源，按原文件夹查看媒体与刮削资料。'));return;}
    const data=catalogFolderData;if(!data)return;folderNavigation.append(element('p','folder-current',data.directory||'根目录'));
    if(data.directory)folderNavigation.append(workspaceButton('根目录','folder',()=>selectCatalogFolder(catalogFolder.source),'button small'),workspaceButton('上级目录','folder',()=>selectCatalogFolder(catalogFolder.source,data.directory.split('/').slice(0,-1).join('/')),'button small'));
    for(const folder of data.folders){const button=workspaceButton('','folder',()=>selectCatalogFolder(catalogFolder.source,folder.path),'folder-choice');button.append(element('span','',folder.name),element('small','',folder.count+' · 已刮削 '+folder.matched));folderNavigation.append(button);}
    folderNavigation.append(element('p','muted','当前目录 '+data.files_here+' 个文件 · 已刮削 '+data.matched_here));
}
const sourceDetails=element('details','library-source-details');sourceDetails.append(element('summary','','媒体库配置与本地来源'),byId('library-list'));mediaMain.querySelector('.card-header').after(sourceDetails);

const organizer=byId('organization-section'),organizerColumns=organizer.firstElementChild;organizerColumns.className='organizer-results';
const duplicatePanel=byId('organization-duplicates').closest('article'),gapPanel=byId('organization-gaps').closest('article');gapPanel.hidden=true;
const organizeBody=element('div','organizer-workspace'),organizeSidebar=element('aside','settings-subnav');organizeSidebar.append(element('h3','','筛选与检查'),element('p','muted','检查已保存的媒体元数据'));
const organizeSearch=workspaceField(organizeSidebar,'title','当前结果内搜索','','search');organizeSearch.placeholder='作品名称或文件路径';organizeSearch.id='organizer-search';organizeSearch.addEventListener('input',applyOrganizerSearch);
organizeSidebar.append(element('p','muted','当前提供只读检查。整理策略和自动处理队列待接入。'));organizeBody.append(organizeSidebar,organizerColumns);organizer.append(organizeBody);
workspaceTabs(organizer,[['duplicates','重复内容'],['gaps','缺集检测'],['queue','处理队列',true]],key=>{duplicatePanel.hidden=key!=='duplicates';gapPanel.hidden=key!=='gaps';},'duplicates');
function applyOrganizerSearch(){const q=byId('organizer-search').value.trim().toLowerCase();for(const row of document.querySelectorAll('.organizer-results .catalog-job'))row.hidden=q&&!row.textContent.toLowerCase().includes(q);}

workspaceTabs(byId('subtitles-section'),[['workbench','字幕工作台'],['sources','策略与来源',true]],()=>{},'workbench');
const subtitleTools=element('div','workspace-search-row'),subtitleSearch=element('input');subtitleSearch.type='search';subtitleSearch.placeholder='搜索本页字幕名称、语言或媒体 ID…';subtitleSearch.setAttribute('aria-label','搜索本页字幕');subtitleSearch.addEventListener('input',()=>{const q=subtitleSearch.value.toLowerCase();for(const row of byId('subtitle-list').children)row.hidden=q&&!row.textContent.toLowerCase().includes(q);});subtitleTools.append(subtitleSearch);byId('subtitle-list').before(subtitleTools);
workspaceTabs(byId('files-section'),[['mounts','挂载管理'],['diagnostics','诊断',true],['backup','备份',true],['webdav','WebDAV',true],['cache','缓存',true],['offline','离线下载',true],['filelogs','文件日志',true]],()=>{},'mounts');
workspaceSelectTabs('storage-section','storage-status');workspaceSelectTabs('scraping-section','catalog-job-status');
const storageTypeTabs=workspaceSelectTabs('storage-section','storage-kind',[['','全部任务'],['drive_download','下载任务'],['qb_upload','上传任务'],['copy','复制任务',true]]);storageTypeTabs.classList.add('task-kind-tabs');

// Put provider credentials in explicit configuration dialogs, with account cards on the page.
for(const [provider,formId,name,symbol]of [['google_drive','drive-access-form','Google Drive','cloud'],['qbittorrent','qb-access-form','qBittorrent','tasks']]){
    const form=byId(formId),card=form.closest('article');const dialog=addWorkspaceDialog(provider+'-config-dialog','provider-config-dialog',`<div class="dialog-header"><h2>${name} 配置</h2><button type="button" class="icon-button" aria-label="关闭 ${name} 配置"><svg><use href="#i-close"/></svg></button></div>`);dialog.append(form);dialog.querySelector('.icon-button').addEventListener('click',()=>dialog.close());
    const body=element('div','provider-account-body');body.append(icon(symbol),element('strong','',name),element('p','muted',provider==='google_drive'?'OAuth 授权 · 单个 Google 连接':'完成任务上传至 Google Drive'));
    const actions=element('div','inline-actions');actions.append(workspaceButton('配置账号','edit',()=>dialog.showModal(),'button small'));
    const browse=element('a','button small',provider==='google_drive'?'浏览文件':'传输任务');browse.href=provider==='google_drive'?'#integrations':'#storage';actions.append(browse);body.append(actions);card.append(body);
    dialog.addEventListener('close',()=>{for(const input of form.querySelectorAll('input[type=password]'))input.value='';});
}
const cloudToolbar=element('div','workspace-section-toolbar');cloudToolbar.append(element('h2','','存储账号与连接'),workspaceButton('添加 Google 连接','plus',()=>byId('google_drive-config-dialog').showModal(),'button primary'));byId('access-section').before(cloudToolbar);cloudToolbar.id='cloud-account-toolbar';cloudToolbar.hidden=true;

// Settings use a category rail, as opposed to a grid of unrelated forms.
const settings=byId('settings-section'),settingsOriginal=settings.querySelector('.access-layout'),settingsPanels=[...settingsOriginal.children];settingsOriginal.className='settings-category-content';
const settingsLayout=element('div','settings-workspace'),settingsRail=element('aside','settings-subnav');settingsRail.append(element('h3','','配置中心'),element('p','muted','站点、媒体与外部服务'));
settingsRail.setAttribute('aria-label','系统配置分类');
for(const [key,title,description]of [['system','站点配置','品牌、公开地址与日志留存'],['tmdb','媒体与刮削','TMDB / TVDB / 豆瓣 / NFO'],['telegram','Telegram','Bot、群组与通知']]){const button=workspaceButton('','',()=>selectSettingsCategory(key,true),'settings-choice');button.dataset.settingsCategory=key;button.setAttribute('aria-controls','settings-panel-'+key);button.append(element('span','',title),element('small','',description));settingsRail.append(button);}
settingsLayout.append(settingsRail,settingsOriginal);settings.append(settingsLayout);let settingsCategory='system';
const settingsDrafts=new Map(),settingsBorrowed=new Map();
settingsPanels.forEach((panel,index)=>panel.id='settings-panel-'+(index===0?'system':'tmdb'));
for(const key of ['telegram']){
    const section=byId(key+'-section'),placeholder=document.createComment('settings origin: '+key),panel=element('div');panel.id='settings-panel-'+key;panel.hidden=true;section.before(placeholder);settingsOriginal.append(panel);settingsBorrowed.set(key,{section,placeholder,panel});
}
settings.querySelector('.workspace-tools')?.remove();
function configurationSurface(){return page==='settings'?({system:'settings',tmdb:'settings'})[settingsCategory]||settingsCategory:page;}
function syncSettingsPanels(){
    const embedded=page==='settings';
    for(const [key,{section,placeholder,panel}]of settingsBorrowed){
        const parent=embedded?panel:placeholder.parentElement;
        if(section.parentElement!==parent){if(embedded)panel.append(section);else placeholder.after(section);if(key==='nodes')delete byId('node-setting-content').dataset.setting;}
        if(embedded)section.hidden=false;
    }
    if(embedded)selectSettingsCategory(settingsCategory);
}
function selectSettingsCategory(key,reload=false){
    if(!['system','tmdb','telegram'].includes(key))return;
    if(reload&&key!==settingsCategory){
        if(moduleBusy||accessBusy||entrySaving){notify('配置正在保存或检测，请稍后切换');return;}
        settingsDrafts.set(settingsCategory,{state:moduleState,dirty:moduleDirty});moduleEpoch++;accessVersion++;workspaceEpoch++;
        const draft=settingsDrafts.get(key);moduleState=draft?.state||null;moduleDirty=draft?.dirty||false;
        byId('catalog-dialog').close();byId('entry-edit-dialog').close();byId('entry-proxy-dialog').close();
    }
    settingsCategory=key;
    for(const panel of settingsOriginal.children)panel.hidden=panel.id!=='settings-panel-'+key;
    for(const button of settingsRail.querySelectorAll('button')){const selected=button.dataset.settingsCategory===key;button.classList.toggle('active',selected);if(selected)button.setAttribute('aria-current','true');else button.removeAttribute('aria-current');}
    if(reload&&currentUser){byId('notice').hidden=true;loadPage();}
}
function clearSettingsDrafts(){settingsDrafts.clear();settingsCategory='system';}
function renderSettingsCards(config,access){moduleCards([['系统设置','已连接','配置保存在 PostgreSQL','settings'],['刮削来源',(access.scraping?.data?.providers||['tmdb']).length+' 个已选','TMDB / TVDB / 豆瓣 / NFO','media'],['公开地址',config.public_url?'已设置':'未设置','STRM 与 Telegram 回调','node'],['日志留存',config.log_days+' 天','仅清理系统运行日志','clock']]);}
selectSettingsCategory(settingsCategory);

const logsSection=byId('logs-section');workspaceTabs(logsSection,[['','全部服务'],['stream','媒体访问'],['storage_execution','存储任务'],['configuration','配置中心'],['telegram','Telegram']],component=>{logFilters.component=component;byId('logs-filter').elements.component.value=component;moduleOffset=0;loadPage();},'');
const securityTabs=byId('security-section').querySelector('.segmented');if(securityTabs){securityTabs.classList.add('security-category-tabs');for(const name of ['风险告警','封禁管理','会话管理']){const button=workspaceButton(name,'',null,'');button.disabled=true;button.title='此功能尚未接入';securityTabs.append(button);}}

for(const [pageId,tabs]of [['subscriptions',[['requests','用户求片'],['torrents','用户种子',true]]],['cloudplayback',[['policy','播放策略'],['direct','直连许可',true]]]]){
    const section=byId(pageId+'-section');section.classList.add('pending-workspace');workspaceTabs(section,tabs,()=>{},tabs[0][0]);
}
function refreshWorkspaceLayouts(){
    cloudToolbar.hidden=page!=='access';
    for(const id of ['google_drive-config-dialog','qbittorrent-config-dialog'])if(page!=='access'&&byId(id).open)byId(id).close();
    if(page==='media'){
        renderCatalogFolders();
        const nav=byId('workspace-library-nav');nav.replaceChildren();const selected=byId('media-library').value;
        for(const [id,name,count]of [['','全部媒体',summary?.item_count||0],...catalogData.libraries.map(library=>[String(library.id),library.name,library.item_count])]){const button=workspaceButton('','',()=>{byId('media-library').value=id;byId('media-library').dispatchEvent(new Event('change',{bubbles:true}));},'library-nav-item');button.setAttribute('aria-current',String(selected===id));button.append(icon('disk'),element('span','',name),element('small','',count));nav.append(button);}
    }
    if(page==='organization')applyOrganizerSearch();
    if(page==='settings')selectSettingsCategory(settingsCategory);
}
