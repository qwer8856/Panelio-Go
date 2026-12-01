'use strict';

const workspaceNavigation = [
    ['概览',['overview','reports']],
    ['媒体与资源',['media','organization','subtitles','subscriptions','shares']],
    ['存储与节点',['nodes','access','storage','scraping','files']],
    ['用户与播放',['users','cloudplayback','control','security']],
    ['系统管理',['tasks','logs','settings']]
];
const workspaceIcons = {overview:'grid',reports:'chart',media:'disk',organization:'wand',subtitles:'subtitle',subscriptions:'sparkles',shares:'share',nodes:'node',access:'cloud',storage:'tasks',scraping:'scan',files:'folder',users:'users',cloudplayback:'route',control:'shield',security:'audit',tasks:'clock',logs:'file',settings:'settings',portal:'compass',strm:'file',integrations:'settings',telegram:'send'};
const workspaceTitles = {overview:'仪表盘',nodes:'节点与分流',tasks:'调度中心'};
let workspaceEpoch=0, userPageSize=50, userTotal=0, usersResult=null;
let userQuery={q:'',status:'',expiry:'',usage:'',created:'',sort:'created',direction:'desc'};
let userSelected=new Set(), userFilterExpanded=true, userDetail=null, userDetailTab='history', userDetailVersion=0;
let editingUser=null, userSaving=false, entriesData=null, editingEntry=null, entrySaving=false, nodeView='cards', nodeTab='nodes';
let jumpIndex=0, jumpOptions=[], jumpRecent=[];
const userColumnLabels={user:'用户',status:'状态',policy:'播放策略',traffic:'30天流量',online:'在线',expiry:'到期',created:'创建时间',role:'角色',line:'最近登录线路',note:'备注',tags:'标签',concurrency:'并发限制',active:'最近活跃'};
const defaultUserColumns=['user','status','policy','traffic','online','expiry','created'];
let userColumns=[...defaultUserColumns];
try{const saved=JSON.parse(localStorage.getItem('panelio.userColumns.v1')||'null');if(Array.isArray(saved)&&saved.includes('user'))userColumns=[...new Set(saved.filter(key=>Object.hasOwn(userColumnLabels,key)))];}catch{}
Object.assign(errorMessages,{invalid_user_filter:'请检查用户筛选条件',invalid_user_profile:'请检查用户资料，密码需要 12–72 字节',invalid_user_lines:'请选择当前服务器的有效接入线路',user_profile_conflict:'用户资料已更新，请重新打开后核对',invalid_user_selection:'请选择 1–200 位用户',invalid_entry_profile:'请检查地址名称、域名、协议、端口和路径',entry_profile_conflict:'线路已被更新，请刷新后重新编辑',entry_not_found:'线路已移除或不属于当前服务器',entry_revision_required:'请重新读取线路配置',entry_limit_reached:'当前服务器最多保存 100 条手动线路',entry_egress_not_supported:'该地址用于播放出口，不提供接入反代配置',entry_authentication_failed:'线路入口令牌无效或线路已停用'});

function workspaceGroup(name){return workspaceNavigation.find(([,keys])=>keys.includes(name==='drive'?'access':name))?.[0]||'系统管理';}
workspaceIcons.drive='folder';
function workspaceTitle(name){return workspaceTitles[name]||pages[name]?.[0]||name;}
function workspaceButton(text,symbol,handler,className='button'){
    const button=element('button',className);button.type='button';if(symbol)button.append(icon(symbol));if(text)button.append(element('span','',text));if(handler)button.addEventListener('click',handler);return button;
}
function workspaceIconButton(label,symbol,handler){const button=workspaceButton('',symbol,handler,'icon-button');button.setAttribute('aria-label',label);button.title=label;return button;}
function workspaceJSON(method,body){return {method,headers:{'Content-Type':'application/json'},body:JSON.stringify(body)};}
function workspaceAvatar(name){const avatar=element('span','user-avatar',(name||'?').slice(0,1).toUpperCase());avatar.setAttribute('aria-hidden','true');avatar.dataset.color=String([...String(name)].reduce((sum,c)=>sum+c.charCodeAt(0),0)%5);return avatar;}
function workspaceEmpty(target,text){byId(target).replaceChildren(element('p','workspace-empty',text));}

const extraSymbols={
    wand:'<path d="m4 20 12-12 4 4L8 24M14 10l4 4M4 4v4M2 6h4M17 2v4M15 4h4M20 18v4M18 20h4"/>',
    subtitle:'<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M7 10h2M12 10h5M7 14h5M15 14h2"/>',
    sparkles:'<path d="m12 3 2.5 6.5L21 12l-6.5 2.5L12 21l-2.5-6.5L3 12l6.5-2.5ZM20 2v4M18 4h4"/>',
    share:'<circle cx="18" cy="5" r="3"/><circle cx="6" cy="12" r="3"/><circle cx="18" cy="19" r="3"/><path d="m9 10 6-4M9 14l6 4"/>',
    scan:'<path d="M8 3H5a2 2 0 0 0-2 2v3M16 3h3a2 2 0 0 1 2 2v3M3 16v3a2 2 0 0 0 2 2h3M21 16v3a2 2 0 0 1-2 2h-3"/><circle cx="11" cy="11" r="4"/><path d="m14 14 3 3"/>',
    folder:'<path d="M21 12V7a2 2 0 0 0-2-2h-8L9 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h8"/><circle cx="18" cy="18" r="3"/><path d="m20 20 2 2"/>',
    route:'<circle cx="5" cy="5" r="2"/><circle cx="19" cy="5" r="2"/><circle cx="5" cy="19" r="2"/><circle cx="19" cy="19" r="2"/><path d="M7 5h6a6 6 0 0 1 6 6v6M5 7v4a8 8 0 0 0 8 8h4"/>',
    audit:'<path d="m12 3 8 3v6c0 5-8 9-8 9s-8-4-8-9V6Z"/><path d="M12 8v5M12 16h.01"/>',
    info:'<circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/>',
    warning:'<path d="M10.3 4.4 2.8 17.5a2 2 0 0 0 1.7 3h15a2 2 0 0 0 1.7-3L13.7 4.4a2 2 0 0 0-3.4 0Z"/><path d="M12 9v4M12 17h.01"/>',
    file:'<path d="M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9Z"/><path d="M14 3v6h6M8 13h8M8 17h6"/>',
    compass:'<circle cx="12" cy="12" r="9"/><path d="m16 8-3 5-5 3 3-5Z"/>',
    edit:'<path d="m16 3 5 5L8 21H3v-5ZM14 5l5 5"/>',
    plus:'<path d="M12 4v16M4 12h16"/>',
    columns:'<path d="m12 3 10 5-10 5L2 8ZM2 12l10 5 10-5M2 16l10 5 10-5"/>',
    link:'<path d="M10 13a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-2 2M14 11a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l2-2"/>',
    key:'<circle cx="8" cy="8" r="5"/><path d="m12 12 9 9M16 16l3-3M19 19l3-3"/>',
    more:'<circle cx="5" cy="12" r="1"/><circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/>',
    arrow:'<path d="M5 12h14M14 7l5 5-5 5"/>',
    enter:'<path d="M20 4v8H4m5-5-5 5 5 5"/>',
    collapse:'<rect x="3" y="3" width="18" height="18" rx="2"/><path d="M9 3v18m7-13-4 4 4 4"/>',
    bell:'<path d="M18 8a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9M10 21h4"/>',
    send:'<path d="m22 2-7 20-4-9-9-4ZM11 13 22 2"/>',
    copy:'<rect x="8" y="8" width="13" height="13" rx="2"/><path d="M16 8V3H3v13h5"/>'
};
for(const [name,content] of Object.entries(extraSymbols)){const symbol=document.createElementNS('http://www.w3.org/2000/svg','symbol');symbol.id='i-'+name;symbol.setAttribute('viewBox','0 0 24 24');symbol.innerHTML=content;document.querySelector('.symbol-library').append(symbol);}
const collapseButton=workspaceIconButton('收起侧边栏','collapse',()=>toggleDesktopSidebar());collapseButton.id='desktop-sidebar-toggle';document.querySelector('.brand').after(collapseButton);
const footerServerLabel=element('span','','Panelio');footerServerLabel.id='server-label';document.querySelector('.sidebar-footer').replaceChildren(element('span','deployment-badge','Go 开发版'),footerServerLabel);
const notification=workspaceIconButton('消息通知','bell',event=>{event.preventDefault();event.stopPropagation();toggleNotificationPanel();});notification.id='workspace-notifications';notification.setAttribute('aria-expanded','false');document.querySelector('.account').before(notification);
const pageActions=element('div','inline-actions');pageActions.id='workspace-page-actions';document.querySelector('.heading-actions').append(pageActions);

byId('users-section').className='card user-table-panel';
byId('users-section').innerHTML=`
 <div class="user-toolbar"><label class="user-search"><svg><use href="#i-search"/></svg><input id="user-search" type="search" placeholder="搜索用户名 / ID / 备注 / 标签…" aria-label="搜索用户" maxlength="128"><kbd>/</kbd></label><div class="user-toolbar-right"><span id="users-match" class="match-count"></span><select id="user-page-size" aria-label="每页显示用户数"><option value="20">20 / 页</option><option value="50" selected>50 / 页</option><option value="100">100 / 页</option><option value="200">200 / 页</option><option value="500">500 / 页</option></select><div class="popover-anchor"><button id="user-columns-button" class="button" type="button" aria-expanded="false"><svg><use href="#i-columns"/></svg><span>列 7</span></button><div id="user-columns-menu" class="workspace-popover" hidden></div></div></div></div>
 <div class="user-filter-box"><div class="filter-condition-row"><div id="user-conditions"></div><div class="popover-anchor"><button id="user-add-filter" type="button" class="button dashed"><svg><use href="#i-plus"/></svg>添加条件</button><form id="user-filter-form" class="workspace-popover" hidden><label>筛选字段<select id="user-filter-field"><option value="status">状态</option><option value="expiry">到期</option><option value="usage">用量</option><option value="created">注册时间</option></select></label><label>筛选条件<select id="user-filter-value"></select></label><button class="button primary" type="submit">应用条件</button></form></div></div><button id="user-common-toggle" type="button" class="filter-common-toggle" aria-expanded="true">⚡ 常用筛选 <span>点一下套用，再点一下取消</span><span aria-hidden="true">⌄</span></button><div id="user-quick-filters"></div></div>
 <div id="user-selection-bar" class="selection-bar" hidden></div><div class="table-scroll"><table class="user-data-table"><thead id="user-table-head"></thead><tbody id="user-list"></tbody></table></div>
 <div class="user-pagination"><span id="users-page"></span><div id="user-page-buttons" class="inline-actions"></div><div class="inline-actions"><button id="users-prev" class="button small" type="button">上一页</button><button id="users-next" class="button small" type="button">下一页</button></div></div>`;
byId('nodes-section').innerHTML=`<div class="workspace-tabs" role="tablist" aria-label="节点与播放设置"><button id="nodes-tab" type="button" role="tab" aria-selected="true">节点与反代</button><button id="node-playback-tab" type="button" role="tab" aria-selected="false">播放设置</button></div><div id="nodes-workspace"><div class="node-toolbar"><label class="user-search"><svg><use href="#i-search"/></svg><input id="node-search" type="search" aria-label="搜索节点" placeholder="搜索节点名称、ID 或线路…"></label><div id="node-role-filter" class="segmented"><button data-node-role="all" aria-pressed="true">全部</button><button data-node-role="builtin">内置节点</button><button data-node-role="entry">手动反代</button></div><div class="segmented"><button id="node-card-view" aria-pressed="true">卡片</button><button id="node-list-view" aria-pressed="false">列表</button></div></div><section class="node-group"><div class="node-group-heading"><h2>内置媒体服务</h2><span class="count-pill" id="node-builtin-count"></span></div><div id="node-list" class="node-grid"></div><details id="node-history"><summary>历史实例</summary><div id="node-history-list"></div></details></section><section class="node-group"><div class="node-group-heading"><div><h2>手动反代地址 <span id="entry-count" class="count-pill"></span></h2><p class="muted">这些地址用于用户接入，不参与外部节点部署和远程升级。</p></div><button id="entry-add" type="button" class="button"><svg><use href="#i-plus"/></svg>新增反代地址</button></div><div id="entry-list" class="entry-grid"></div></section><article class="card live-card"><div class="card-header"><h2>正在传输的会话</h2></div><div id="node-live" class="card-body"></div></article></div><div id="node-playback-workspace" class="settings-workspace" hidden><aside class="settings-subnav"><h3>功能设置</h3><p class="muted">当前节点的配置与运行状态</p><button class="settings-choice active" data-node-setting="network">CDN 优选 <small>Google Drive 网络组件</small></button><button class="settings-choice" data-node-setting="policy">访问与并发 <small>站点默认播放规则</small></button><button class="settings-choice" data-node-setting="storage">文件与传输 <small>挂载与任务队列</small></button></aside><article class="card"><div class="card-header"><h2 id="node-setting-heading">CDN 优选</h2></div><div id="node-setting-content" class="card-body"></div></article></div>`;

for(const [key,title,text] of [['subscriptions','求片订阅管理','求片订阅、MoviePilot 寻源和旧用户身份尚未迁入 Go 服务。'],['cloudplayback','网盘 302','Google Drive 当前使用鉴权代理与本地传输，尚未开放可验证的 302 直连。'],['portal','用户门户','用户门户及 Emby 客户端认证与播放协议尚未完成迁移。']]){
    const section=element('section','card');section.id=key+'-section';section.hidden=true;section.append(element('div','card-header',title));const body=element('div','card-body');body.append(element('p','muted',text));const link=element('a','button small',key==='cloudplayback'?'查看存储接入':'查看当前账号管理');link.href=key==='cloudplayback'?'#access':'#users';body.append(link);section.append(body);byId('content').append(section);
}
const toolsNav=element('div','workspace-tools');toolsNav.innerHTML='<a class="button small" href="#telegram">Telegram Bot</a><a class="button small" href="#integrations">集成状态与文件浏览</a><a class="button small" href="#strm">STRM 管理</a>';
byId('settings-section').prepend(toolsNav);

function addWorkspaceDialog(id,className,markup){const dialog=element('dialog',className);dialog.id=id;dialog.innerHTML=markup;document.body.append(dialog);return dialog;}
addWorkspaceDialog('user-detail-dialog','user-drawer',`<div class="user-drawer-header"><div id="user-detail-identity" class="user-identity"></div><div id="user-detail-actions" class="inline-actions"></div><button id="user-detail-close" type="button" class="icon-button" aria-label="关闭用户详情"><svg><use href="#i-close"/></svg></button></div><div id="user-detail-metrics" class="user-detail-metrics"></div><div id="user-detail-policy" class="user-detail-policy"></div><div id="user-detail-renewal" class="user-detail-renewal"></div><div id="user-detail-tabs" class="workspace-tabs"></div><div id="user-detail-content" class="user-detail-content"></div>`);
addWorkspaceDialog('user-edit-dialog','workspace-edit-dialog',`<form id="user-edit-form"><div class="dialog-header"><h2 id="user-edit-title">编辑用户</h2><button type="button" class="icon-button" data-close-dialog="user-edit-dialog" aria-label="关闭用户编辑"><svg><use href="#i-close"/></svg></button></div><div id="user-edit-fields" class="dialog-body user-edit-columns"></div><p id="user-edit-error" class="error-message dialog-error" role="alert"></p><div class="dialog-footer"><button type="button" class="button" data-close-dialog="user-edit-dialog">取消</button><button id="user-edit-save" type="submit" class="button primary">保存修改</button></div></form>`);
addWorkspaceDialog('user-renew-dialog','renew-dialog',`<form id="user-renew-form"><div class="dialog-header"><h2 id="user-renew-title">快捷续期</h2><button type="button" class="icon-button" data-close-dialog="user-renew-dialog" aria-label="关闭续期"><svg><use href="#i-close"/></svg></button></div><div class="dialog-body"><div class="renew-expiry"><span>当前到期</span><strong id="renew-current-expiry"></strong></div><div class="segmented renew-mode"><button type="button" data-renew-mode="extend" aria-pressed="true"><strong>增加时长</strong><small>在当前到期日基础上顺延</small></button><button type="button" data-renew-mode="date" aria-pressed="false"><strong>指定到期日</strong><small>直接设置到期时刻或设为永久</small></button></div><div id="renew-extend-panel"><label class="workspace-field">顺延天数<div class="renew-days-row"><input id="renew-days" type="number" min="1" max="3650" value="30" required><span>天</span></div></label><div id="renew-presets" class="inline-actions"></div></div><div id="renew-date-panel" hidden><label class="workspace-field">指定到期时间<input id="renew-date" type="datetime-local"></label><button id="renew-forever" type="button" class="button small">设为永久</button></div><p id="renew-error" class="error-message" role="alert"></p></div><div class="dialog-footer"><button type="button" class="button" data-close-dialog="user-renew-dialog">取消</button><button id="renew-save" type="submit" class="button primary">确认续期</button></div></form>`);
addWorkspaceDialog('entry-edit-dialog','entry-edit-dialog',`<form id="entry-edit-form"><div class="dialog-header"><div><h2 id="entry-edit-title">新增手动反代地址</h2><p class="muted">配置给用户分发的反代入口，保存后可检测 /health。</p></div><button type="button" class="icon-button" data-close-dialog="entry-edit-dialog" aria-label="关闭线路弹窗"><svg><use href="#i-close"/></svg></button></div><div id="entry-edit-fields" class="dialog-body config-grid"></div><p id="entry-edit-error" class="error-message dialog-error" role="alert"></p><div class="dialog-footer"><button type="button" class="button" data-close-dialog="entry-edit-dialog">取消</button><button id="entry-edit-save" type="submit" class="button primary">创建地址</button></div></form>`);
addWorkspaceDialog('entry-proxy-dialog','entry-proxy-dialog',`<div class="dialog-header"><h2>反代配置</h2><button type="button" class="icon-button" data-close-dialog="entry-proxy-dialog" aria-label="关闭反代配置"><svg><use href="#i-close"/></svg></button></div><div class="dialog-body"><p class="muted">将配置放入转发到 Panelio 的 location，按部署网络调整上游地址。入口令牌用于服务端识别线路，请妥善保存。</p><pre id="entry-proxy-code"></pre><p id="entry-proxy-message" role="status" class="muted"></p></div><div class="dialog-footer"><button id="entry-proxy-copy" type="button" class="button primary">复制配置</button></div>`);
byId('jump-dialog').className='workspace-command-dialog';byId('jump-dialog').setAttribute('aria-label','快速跳转与命令');
byId('jump-dialog').innerHTML=`<div class="command-search"><svg><use href="#i-search"/></svg><input id="jump-search" type="search" placeholder="搜索页面、子功能或快捷操作（如：文件、线路、用户、日志）…" aria-label="搜索页面与命令" role="combobox" aria-expanded="true" aria-controls="jump-results" autocomplete="off"><button id="close-jump" type="button" aria-label="关闭命令面板">ESC</button></div><div id="jump-results" role="listbox" aria-label="快捷导航列表"></div><div class="command-footer"><span><kbd>↑↓</kbd> 切换 <kbd>↵</kbd> 打开 <kbd>Esc</kbd> 关闭</span><span id="jump-count"></span></div>`;
const notificationPanel=element('section','notification-panel');notificationPanel.id='notification-panel';notificationPanel.hidden=true;notificationPanel.setAttribute('aria-label','消息通知');notificationPanel.innerHTML=`<div class="notification-header"><div><svg><use href="#i-bell"/></svg><strong>消息通知</strong></div><button id="notification-close" class="icon-button" type="button" aria-label="关闭通知"><svg><use href="#i-close"/></svg></button></div><div class="notification-toolbar"><div class="segmented"><button type="button" data-notification-filter="all" aria-pressed="true">全部</button><button type="button" data-notification-filter="unread" aria-pressed="false">未读 <span id="notification-unread-tab"></span></button></div><button id="notification-read-all" class="text-button" type="button">全部已读</button></div><div id="notification-list" class="notification-list" aria-live="polite"></div><div id="notification-status" class="notification-status" role="status"></div>`;document.body.append(notificationPanel);
const notificationToasts=element('div','notification-toasts');notificationToasts.id='notification-toasts';notificationToasts.setAttribute('aria-live','polite');document.body.append(notificationToasts);
byId('close-jump').addEventListener('click',()=>byId('jump-dialog').close());byId('jump-search').addEventListener('input',()=>{jumpIndex=0;renderWorkspaceJump();});
let notificationFilter='all',notificationCursor=0,notificationTimer=0,notificationLoading=false,notificationLoadQueued=false,notificationLoadSequence=0,notificationPanelVersion=0,notificationBaselineReady=false,notificationSeenIds=new Set();
byId('notification-close').addEventListener('click',()=>setNotificationPanel(false));
document.querySelectorAll('[data-notification-filter]').forEach(button=>button.addEventListener('click',()=>{notificationFilter=button.dataset.notificationFilter;document.querySelectorAll('[data-notification-filter]').forEach(item=>item.setAttribute('aria-pressed',String(item===button)));void loadAdminNotifications();}));
byId('notification-read-all').addEventListener('click',async()=>{if(!currentUser)return;const identity=currentUser;try{await request('/api/v1/admin/notifications/read-all',{method:'POST'});if(identity===currentUser)await loadAdminNotifications();}catch(error){if(identity===currentUser)byId('notification-status').textContent=error.message;}});
function positionNotificationPanel(){const rect=notification.getBoundingClientRect(),width=Math.min(420,window.innerWidth-28),maxRight=Math.max(14,window.innerWidth-width-14),right=Math.min(Math.max(14,window.innerWidth-rect.right),maxRight),top=Math.max(12,rect.bottom+8);notificationPanel.style.setProperty('--notification-panel-right',right+'px');notificationPanel.style.setProperty('--notification-panel-top',top+'px');}
function setNotificationPanel(open){if(!currentUser)return;if(open)positionNotificationPanel();notificationPanel.hidden=!open;notification.setAttribute('aria-expanded',String(open));notificationPanelVersion++;if(open)void loadAdminNotifications();else notification.focus();}
function toggleNotificationPanel(){setNotificationPanel(notificationPanel.hidden);}
async function loadAdminNotifications(){if(!currentUser)return;if(notificationLoading){notificationLoadQueued=true;return;}notificationLoading=true;const sequence=++notificationLoadSequence,identity=currentUser,version=notificationPanelVersion,filter=notificationFilter;byId('notification-list').replaceChildren(element('p','workspace-empty','正在读取通知…'));try{const data=await request('/api/v1/admin/notifications?'+new URLSearchParams({filter,limit:30}));if(identity!==currentUser||filter!==notificationFilter||(!notificationPanel.hidden&&version!==notificationPanelVersion))return;renderAdminNotifications(data);const newest=Number(data.newest_id)||0;if(!notificationBaselineReady){notificationCursor=newest;notificationBaselineReady=true;}else if(newest>notificationCursor)notificationCursor=newest;}catch(error){if(identity===currentUser&&filter===notificationFilter)byId('notification-list').replaceChildren(element('p','workspace-empty',error.message));}finally{if(sequence===notificationLoadSequence){notificationLoading=false;if(notificationLoadQueued&&identity===currentUser){notificationLoadQueued=false;void loadAdminNotifications();}}}}
function renderAdminNotifications(data){
    const count=Number(data.unread_count)||0;byId('notification-unread-tab').textContent=count?'('+count+')':'';notification.dataset.count=count?String(count):'';notification.setAttribute('aria-label',count?'消息通知，'+count+' 条未读':'消息通知');byId('notification-read-all').disabled=count===0;
    const list=byId('notification-list');list.replaceChildren();for(const item of data.notifications||[]){const row=element('button','notification-item'+(item.read?' is-read':'')+' severity-'+item.severity);row.type='button';row.dataset.notificationId=item.id;const symbol=item.severity==='error'?'audit':item.severity==='warning'?'warning':'info';row.append(icon(symbol));const body=element('span','notification-copy');const headline=element('span','notification-title');headline.append(element('strong','',item.title));if(item.occurrences>1)headline.append(element('span','count-pill','×'+item.occurrences));body.append(headline,element('span','notification-meta',({error:'错误',warning:'警告',info:'提示'})[item.severity]+' · '+item.component+' · '+dateText(item.updated_at)));body.append(element('span','notification-message',item.body));row.append(body);row.addEventListener('click',()=>openNotificationDetail(item));list.append(row);}
    if(!list.children.length)list.append(element('p','workspace-empty',notificationFilter==='unread'?'没有未读通知':'暂无通知'));byId('notification-status').textContent=data.unread_count?'有 '+data.unread_count+' 条未读':'通知已同步';
}
async function openNotificationDetail(item){const identity=currentUser;if(notificationPanel.hidden){notificationFilter='all';document.querySelectorAll('[data-notification-filter]').forEach(button=>button.setAttribute('aria-pressed',String(button.dataset.notificationFilter==='all')));setNotificationPanel(true);}try{if(!item.read)await request('/api/v1/admin/notifications/'+item.id+'/read',{method:'POST'});if(identity===currentUser)await loadAdminNotifications();}catch(error){if(identity===currentUser)notify(error.message);}}
function showNotificationToast(item,manual=false){if(!currentUser||document.hidden)return;const toast=element('div','notification-toast severity-'+item.severity);toast.setAttribute('role','status');const open=element('button','notification-toast-open');open.type='button';open.append(icon(item.severity==='error'?'audit':item.severity==='warning'?'warning':'info'));const copy=element('span','notification-copy');copy.append(element('strong','',item.title),element('span','',item.body));open.append(copy);open.addEventListener('click',()=>void openNotificationDetail(item));const close=workspaceIconButton('关闭通知','close',()=>toast.remove());toast.append(open,close);notificationToasts.prepend(toast);while(notificationToasts.children.length>3)notificationToasts.lastElementChild.remove();if(!manual)setTimeout(()=>toast.remove(),7000);}
function startNotificationPolling(){stopNotificationPolling();if(!currentUser)return;void loadAdminNotifications();notificationTimer=setInterval(()=>{if(document.hidden||notificationLoading||!currentUser)return;const identity=currentUser;request('/api/v1/admin/notifications?'+new URLSearchParams({filter:'all',after:notificationCursor,limit:30})).then(data=>{if(identity!==currentUser)return;const count=Number(data.unread_count)||0;notification.dataset.count=count?String(count):'';notification.setAttribute('aria-label',count?'消息通知，'+count+' 条未读':'消息通知');const newest=Number(data.newest_id)||0;if(!notificationBaselineReady){notificationCursor=newest;notificationBaselineReady=true;if(!notificationPanel.hidden)void loadAdminNotifications();return;}for(const item of [...(data.notifications||[])].reverse()){const id=Number(item.id)||0;if(id<=notificationCursor||notificationSeenIds.has(String(id)))continue;notificationSeenIds.add(String(id));showNotificationToast(item);}notificationCursor=Math.max(notificationCursor,newest);if(!notificationPanel.hidden)void loadAdminNotifications();}).catch(()=>{});},30000);}
function stopNotificationPolling(){clearInterval(notificationTimer);notificationTimer=0;notificationPanel.hidden=true;notification.setAttribute('aria-expanded','false');notificationPanelVersion++;notificationLoadSequence++;notificationLoadQueued=false;notificationToasts.replaceChildren();notificationCursor=0;notificationBaselineReady=false;notificationSeenIds.clear();notificationLoading=false;}
document.addEventListener('click',event=>{if(!notificationPanel.hidden&&!notificationPanel.contains(event.target)&&!notification.contains(event.target))setNotificationPanel(false);});
document.addEventListener('keydown',event=>{if(event.key==='Escape'&&!notificationPanel.hidden){setNotificationPanel(false);}});
window.addEventListener('resize',()=>{if(!notificationPanel.hidden)positionNotificationPanel();});
document.addEventListener('scroll',()=>{if(!notificationPanel.hidden)positionNotificationPanel();},true);
document.addEventListener('visibilitychange',()=>{if(document.hidden)notificationToasts.replaceChildren();else if(currentUser){void loadAdminNotifications();}});
document.querySelectorAll('[data-close-dialog]').forEach(button=>button.addEventListener('click',()=>byId(button.dataset.closeDialog).close()));
byId('entry-proxy-dialog').addEventListener('close',()=>{byId('entry-proxy-code').textContent='';byId('entry-proxy-message').textContent='';});

function prepareWorkspacePage(previous,route){
    document.body.dataset.page=page;
    if(previous!==page){workspaceEpoch++;userSelected.clear();byId('user-detail-dialog').close();byId('user-edit-dialog').close();byId('entry-edit-dialog').close();byId('entry-proxy-dialog').close();byId('user-columns-menu').hidden=true;byId('user-filter-form').hidden=true;}
    if(page==='users'){
        const allowed=['status','expiry','usage','created'];for(const key of allowed)if(route.has(key))userQuery[key]=route.get(key);
        renderUserFilters();
    }
    const actions=byId('workspace-page-actions');actions.replaceChildren();
    if(page==='users')actions.append(workspaceButton('账号工具','more',openAccountTools),workspaceButton('新建用户','plus',()=>openUserEditor(null),'button primary'));
    byId('refresh').hidden=page==='users';byId('updated-at').hidden=page==='users';
    if(previous!==page){jumpRecent=[page,...jumpRecent.filter(key=>key!==page)].slice(0,4);}
    for(const link of document.querySelectorAll('nav a'))link.title=link.textContent.trim();
    if(typeof refreshWorkspaceLayouts==='function')refreshWorkspaceLayouts();
}
function clearWorkspaceUI(){
    clearMediaWorkspaces();
    clearPlaybackReports();
    closeSourcePicker();
    clearDriveBrowser();
    clearUploadUI();
    workspaceEpoch++;userDetailVersion++;userDetail=null;editingUser=null;editingEntry=null;entriesData=null;usersResult=null;userSelected.clear();userQuery={q:'',status:'',expiry:'',usage:'',created:'',sort:'created',direction:'desc'};userTotal=0;userSaving=false;entrySaving=false;jumpRecent=[];stopNotificationPolling();
    for(const id of ['user-detail-dialog','user-edit-dialog','user-renew-dialog','entry-edit-dialog','entry-proxy-dialog','google_drive-config-dialog','qbittorrent-config-dialog'])byId(id)?.close();
    for(const id of ['user-detail-identity','user-detail-metrics','user-detail-policy','user-detail-renewal','user-detail-tabs','user-detail-content','user-edit-fields','entry-edit-fields','entry-list','user-conditions','entry-proxy-code','notification-list','notification-toasts'])byId(id).replaceChildren();
    byId('user-search').value='';
    byId('node-setting-content').replaceChildren();delete byId('node-setting-content').dataset.setting;byId('node-search').value='';nodeRole='all';nodeView='cards';nodeTab='nodes';
    if(typeof refreshWorkspaceLayouts==='function')refreshWorkspaceLayouts();
}
function renderWorkspaceExtensions(){
    if(['subscriptions','cloudplayback','portal','access','reports','media','organization'].includes(page))byId('summary').hidden=true;
    if(page==='settings'&&settingsCategory==='tmdb')byId('summary').hidden=true;
    if(typeof refreshWorkspaceLayouts==='function')refreshWorkspaceLayouts();
}
function toggleDesktopSidebar(){document.body.classList.toggle('sidebar-collapsed');const collapsed=document.body.classList.contains('sidebar-collapsed');collapseButton.setAttribute('aria-label',collapsed?'展开侧边栏':'收起侧边栏');collapseButton.title=(collapsed?'展开':'收起')+'侧边栏 (Ctrl B)';}
document.addEventListener('keydown',event=>{if((event.ctrlKey||event.metaKey)&&event.key.toLowerCase()==='b'){event.preventDefault();toggleDesktopSidebar();}if(event.key==='/'&&page==='users'&&!/INPUT|TEXTAREA|SELECT/.test(document.activeElement.tagName)&&!document.querySelector('dialog[open]')){event.preventDefault();byId('user-search').focus();}});

const userFilterOptions={status:[['online','在线'],['offline','离线'],['enabled','已启用'],['disabled','已停用'],['admin','管理员']],expiry:[['expired','已过期'],['expiring','14 天内到期'],['permanent','永久账号']],usage:[['heavy','重度流量'],['medium','中度流量'],['none','无流量']],created:[['today','今天新增'],['week','7 天内新增'],['older','30 天前注册']]};
function workspaceUserURL(){return '/api/v1/admin/users?'+new URLSearchParams({limit:userPageSize,offset:offsets.users,...userQuery});}
function renderUserFilters(){
    const conditions=byId('user-conditions');conditions.replaceChildren();
    const active=Object.entries(userFilterOptions).filter(([key])=>userQuery[key]);
    if(!active.length)conditions.append(element('span','muted','暂无筛选条件，正在展示全部用户。'));
    for(const [key,options] of active){const text=options.find(([value])=>value===userQuery[key])?.[1]||userQuery[key];const chip=workspaceButton(text+' ×','',()=>{userQuery[key]='';offsets.users=0;renderUserFilters();loadPage();},'filter-condition');conditions.append(chip);}
    const groups=byId('user-quick-filters');groups.replaceChildren();groups.hidden=!userFilterExpanded;
    for(const [key,title] of [['status','状态'],['expiry','到期'],['usage','用量'],['created','注册']]){
        const row=element('div','quick-filter-group');row.append(element('strong','',title));
        for(const [value,label] of userFilterOptions[key]){const button=workspaceButton(label,'',()=>{userQuery[key]=userQuery[key]===value?'':value;offsets.users=0;renderUserFilters();loadPage();},'filter-chip');button.setAttribute('aria-pressed',String(userQuery[key]===value));row.append(button);}groups.append(row);
    }
    const combos=element('div','quick-filter-group');combos.append(element('strong','','常用组合'));
    for(const [label,values] of [['沉默用户',{usage:'none',status:'offline'}],['到期重度用户',{expiry:'expiring',usage:'heavy'}],['过期但仍启用',{expiry:'expired',status:'enabled'}]]){
        const selected=Object.entries(values).every(([key,value])=>userQuery[key]===value);const button=workspaceButton(label,'',()=>{for(const [key,value]of Object.entries(values))userQuery[key]=selected?'':value;offsets.users=0;renderUserFilters();loadPage();},'filter-chip');button.setAttribute('aria-pressed',String(selected));combos.append(button);
    }groups.append(combos);
    byId('user-common-toggle').setAttribute('aria-expanded',String(userFilterExpanded));
}
function renderWorkspaceUsers(data){
    usersResult=data;userTotal=data.total;
    const focus=workspaceFocus();renderUserKpis(data);
    byId('users-match').textContent='匹配 '+data.total+' 位 · '+(data.total?offsets.users+1:0)+'–'+Math.min(data.total,offsets.users+data.users.length)+' / '+data.total;
    const head=element('tr');const selectAll=element('input');selectAll.type='checkbox';selectAll.setAttribute('aria-label','选择当前页全部用户');selectAll.checked=accounts.length>0&&accounts.every(user=>userSelected.has(user.id));selectAll.indeterminate=accounts.some(user=>userSelected.has(user.id))&&!selectAll.checked;
    selectAll.addEventListener('change',()=>{for(const account of accounts){if(selectAll.checked)userSelected.add(account.id);else userSelected.delete(account.id);}renderWorkspaceUsers(usersResult);});const selectHead=element('th','selection-cell');selectHead.append(selectAll);head.append(selectHead);
    for(const key of userColumns){const th=element('th',key==='traffic'?'traffic-column':'');const sortKey={user:'username',status:'status',traffic:'traffic',online:'online',expiry:'expiry',created:'created'}[key];if(sortKey){const button=workspaceButton(userColumnLabels[key]+(userQuery.sort===sortKey?(userQuery.direction==='asc'?' ↑':' ↓'):' ↕'),'',()=>{userQuery.direction=userQuery.sort===sortKey&&userQuery.direction==='desc'?'asc':'desc';userQuery.sort=sortKey;offsets.users=0;loadPage();},'table-sort');th.append(button);}else th.textContent=userColumnLabels[key];head.append(th);}head.append(element('th','align-right','操作'));byId('user-table-head').replaceChildren(head);
    byId('user-list').replaceChildren(...accounts.map(account=>{
        const row=element('tr');row.classList.toggle('is-selected',userSelected.has(account.id));const selectCell=element('td','selection-cell');const input=element('input');input.type='checkbox';input.checked=userSelected.has(account.id);input.setAttribute('aria-label','选择用户 '+account.username);input.addEventListener('change',()=>{if(input.checked)userSelected.add(account.id);else userSelected.delete(account.id);renderSelectionBar();});selectCell.append(input);row.append(selectCell);
        for(const key of userColumns){const td=element('td',key==='user'?'user-name-cell':key==='traffic'?'traffic-column':'');td.dataset.label=userColumnLabels[key];
            if(key==='user'){
                const button=workspaceButton('','',()=>openUserDetail(account.id),'user-identity-button');const identity=element('div','user-identity-copy'),name=element('div','user-name-line');name.append(element('strong','',account.username));if(!account.valid_until)name.append(element('span','badge','永久'));if(account.is_admin)name.append(element('span','badge blue','管理'));identity.append(name,element('p','muted','#'+account.id+(account.tags?.length?' · '+account.tags.join(' / '):'')+(account.note?' · '+account.note:'')));button.append(workspaceAvatar(account.username),identity);td.append(button);
            }else if(key==='status'){const online=account.live_count>0;td.append(element('span','badge '+(account.disabled?'danger':online?'success':''),account.disabled?'已停用':online?'在线':'离线'));}
            else if(key==='policy')td.append(element('span','badge','跟随站点'));
            else if(key==='traffic'){td.append(element('strong','traffic-value',formatBytes(account.sent_bytes)));const meter=element('progress','traffic-meter');meter.max=Math.max(1,...(data.top_users||[]).map(user=>user.sent_bytes));meter.value=account.sent_bytes;meter.setAttribute('aria-label','30 天发送流量');td.append(meter);}
            else if(key==='online')td.textContent=account.live_count+' / '+concurrencyText(account,data);
            else if(key==='expiry')td.textContent=account.valid_until?dateText(account.valid_until):'永久';
            else if(key==='created')td.textContent=account.created_at?dateText(account.created_at):'未记录';
            else if(key==='role')td.textContent=account.is_admin?'管理员':'普通用户';
            else if(key==='line')td.textContent=lineName(account.last_login_line);
            else if(key==='note')td.textContent=account.note||'—';
            else if(key==='tags')td.textContent=account.tags?.join(' / ')||'—';
            else if(key==='concurrency')td.textContent=concurrencyText(account,data);
            else if(key==='active')td.textContent=dateText(account.last_seen_at);
            row.append(td);
        }
        const actions=element('td','user-row-actions');actions.append(workspaceIconButton('编辑用户 '+account.username,'edit',()=>openUserEditor(account)),workspaceIconButton('用户 '+account.username+' 线路授权','link',()=>openUserDetail(account.id,'lines')),workspaceIconButton('修改用户 '+account.username+' 密码','key',()=>{openUserEditor(account);byId('user-edit-form').elements.password.focus();}));row.append(actions);return row;
    }));
    if(!accounts.length)emptyTable('user-list',userColumns.length+2,'暂无符合条件的用户');
    const current=Math.floor(offsets.users/userPageSize)+1,totalPages=Math.max(1,Math.ceil(data.total/userPageSize));byId('users-page').textContent='第 '+current+' / '+totalPages+' 页 · 共 '+data.total+' 条';
    byId('users-prev').disabled=offsets.users===0;byId('users-next').disabled=offsets.users+accounts.length>=data.total;
    const buttons=byId('user-page-buttons');buttons.replaceChildren();for(let n=Math.max(1,current-2);n<=Math.min(totalPages,current+2);n++){const button=workspaceButton(String(n),'',()=>{offsets.users=(n-1)*userPageSize;loadPage();},'button small');button.setAttribute('aria-current',n===current?'page':'false');button.setAttribute('aria-label','第 '+n+' 页');buttons.append(button);}
    renderColumnMenu();renderSelectionBar();restoreWorkspaceFocus(focus);
}
function workspaceFocus(){const active=document.activeElement;if(!active?.closest('#users-section'))return null;return {id:active.id,label:active.getAttribute('aria-label')};}
function restoreWorkspaceFocus(value){if(!value)return;const target=value.id?byId(value.id):[...byId('users-section').querySelectorAll('[aria-label]')].find(e=>e.getAttribute('aria-label')===value.label);target?.focus({preventScroll:true});}
function concurrencyText(account,data=usersResult){const value=account.max_concurrent??data?.default_max_concurrent??0;return value?String(value):'不限';}
function renderUserKpis(data){
    const cards=[['实时在线',summary.online_users,summary.live_streams+' 路传输中 · 点击看会话','media','#nodes?live=1'],['启用 / 停用',summary.enabled_users+' / '+summary.disabled_users,'按账号开关统计','shield','#users?status=enabled'],['30 天流量',formatBytes(summary.sent_bytes),'近 30 天汇总 · 人均 '+formatBytes(summary.user_count?summary.sent_bytes/summary.user_count:0),'chart','#reports'],['临期 / 过期',summary.expiring_users+' / '+summary.expired_users,'14 天内到期 / 已过期','clock','#users?expiry=expiring']].map(summaryCard);
    cards[0].classList.add('user-online-card');cards[1].classList.add('user-enabled-card');cards[3].classList.add('user-expiry-card');
    const enabledPercent=summary.user_count?Math.round(100*summary.enabled_users/summary.user_count):0;const percent=element('span','metric-corner',enabledPercent+'%');cards[1].append(percent);const meter=element('progress','user-enabled-meter');meter.max=Math.max(summary.user_count,1);meter.value=summary.enabled_users;meter.setAttribute('aria-label','启用用户比例');cards[1].append(meter);cards[3].append(element('span','metric-corner danger','需关注'));
    const ranking=element('article','summary-card user-ranking-card');const heading=element('div','ranking-heading');heading.append(icon('sparkles'),element('span','','TOP 流量用户'),workspaceButton('排行榜 ↗','',()=>openUserRanking(),'text-button'));ranking.append(heading);
    const top=data.top_users.filter(user=>user.sent_bytes>0).slice(0,3),maxBytes=Math.max(1,...top.map(user=>user.sent_bytes));
    for(const [index,user]of top.entries()){const button=workspaceButton('','',()=>openUserDetail(user.id),'user-rank-row');const copy=element('span','rank-copy');copy.append(element('strong','',user.username));const progress=element('progress','traffic-meter');progress.max=maxBytes;progress.value=user.sent_bytes;copy.append(progress);button.append(element('span','rank-number',index+1),copy,element('span','',formatBytes(user.sent_bytes)));ranking.append(button);}
    if(!top.length)ranking.append(element('p','muted','近 30 天暂无发送流量'));
    byId('summary').replaceChildren(...cards,ranking);
}
function renderColumnMenu(){
    byId('user-columns-button').querySelector('span').textContent='列 '+userColumns.length;const menu=byId('user-columns-menu');menu.replaceChildren(element('strong','','动态显示列'),element('p','muted','选择结果会自动保存在当前浏览器'));
    menu.append(workspaceButton('恢复默认','',()=>{userColumns=[...defaultUserColumns];persistUserColumns();},'text-button'));
    for(const key of userColumns){const row=element('div','column-choice');row.append(element('span','',userColumnLabels[key]));if(key==='user')row.append(element('span','muted','固定'));else row.append(workspaceIconButton('隐藏'+userColumnLabels[key]+'列','close',()=>{userColumns=userColumns.filter(value=>value!==key);persistUserColumns();}));menu.append(row);}
    const label=element('label','','添加显示列'),select=element('select');select.setAttribute('aria-label','添加显示列');select.append(new Option('选择要显示的列…',''));for(const [key,text]of Object.entries(userColumnLabels))if(!userColumns.includes(key))select.append(new Option(text,key));select.addEventListener('change',()=>{if(select.value){userColumns.push(select.value);persistUserColumns();}});label.append(select);menu.append(label);
}
function persistUserColumns(){try{localStorage.setItem('panelio.userColumns.v1',JSON.stringify(userColumns));}catch{}if(usersResult)renderWorkspaceUsers(usersResult);}
function renderSelectionBar(){const bar=byId('user-selection-bar');bar.replaceChildren();bar.hidden=!userSelected.size;const selectAll=byId('user-table-head').querySelector('input[type=checkbox]');if(selectAll){selectAll.checked=accounts.length>0&&accounts.every(user=>userSelected.has(user.id));selectAll.indeterminate=accounts.some(user=>userSelected.has(user.id))&&!selectAll.checked;}if(userSelected.size){const enable=workspaceButton('批量启用','',()=>bulkUserAction(false),'button small'),disable=workspaceButton('批量停用','',()=>bulkUserAction(true),'button small');enable.disabled=disable.disabled=userSelected.size>200;bar.append(element('strong','','已选 '+userSelected.size+' 位用户'),enable,disable,workspaceButton('清除选择','',()=>{userSelected.clear();renderWorkspaceUsers(usersResult);},'text-button'));if(userSelected.size>200)bar.append(element('span','muted','每批最多处理 200 位用户，请缩小选择范围。'));}}
function bulkUserAction(disabled){const ids=[...userSelected];confirmAction(disabled?'批量停用用户':'批量启用用户','将处理所选 '+ids.length+' 位用户。管理员账号会跳过；停用将撤销登录会话。',async()=>{await request('/api/v1/admin/users/bulk-status',workspaceJSON('POST',{ids,disabled}));userSelected.clear();});}
function openAccountTools(){openCatalogForm('账号工具',[],async()=>{},'可从用户列表勾选账号后批量启用或停用；从用户详情管理到期时间、并发和线路授权。');byId('catalog-save').hidden=true;}
function openUserRanking(){openCatalogForm('近 30 天流量排行榜',[],async()=>{});byId('catalog-save').hidden=true;byId('catalog-fields').replaceChildren(...usersResult.top_users.filter(user=>user.sent_bytes>0).map((user,index)=>{const row=element('div','full-width ranking-dialog-row');row.append(element('strong','',index+1+'. '+user.username),element('span','',formatBytes(user.sent_bytes)));return row;}));if(!byId('catalog-fields').children.length)byId('catalog-fields').append(element('p','muted','近 30 天暂无发送流量。'));}
byId('user-search').addEventListener('input',()=>{clearTimeout(searchDelay);stopReading();searchDelay=setTimeout(()=>{userQuery.q=byId('user-search').value;offsets.users=0;loadPage();},250);});
byId('user-page-size').addEventListener('change',()=>{userPageSize=Number(byId('user-page-size').value);offsets.users=0;loadPage();});
for(const direction of ['prev','next'])byId('users-'+direction).addEventListener('click',()=>{offsets.users=Math.max(0,offsets.users+(direction==='prev'?-userPageSize:userPageSize));loadPage();});
byId('user-columns-button').addEventListener('click',()=>{const menu=byId('user-columns-menu');menu.hidden=!menu.hidden;byId('user-columns-button').setAttribute('aria-expanded',String(!menu.hidden));});
byId('user-common-toggle').addEventListener('click',()=>{userFilterExpanded=!userFilterExpanded;renderUserFilters();});
function renderFilterValues(){const key=byId('user-filter-field').value;byId('user-filter-value').replaceChildren(...userFilterOptions[key].map(([value,label])=>new Option(label,value)));}
byId('user-add-filter').addEventListener('click',()=>{byId('user-filter-form').hidden=!byId('user-filter-form').hidden;renderFilterValues();});byId('user-filter-field').addEventListener('change',renderFilterValues);
byId('user-filter-form').addEventListener('submit',event=>{event.preventDefault();userQuery[byId('user-filter-field').value]=byId('user-filter-value').value;byId('user-filter-form').hidden=true;offsets.users=0;renderUserFilters();loadPage();});
document.addEventListener('click',event=>{if(!event.target.closest('.popover-anchor')){byId('user-columns-menu').hidden=true;byId('user-filter-form').hidden=true;byId('user-columns-button').setAttribute('aria-expanded','false');}});

async function openUserDetail(id,tab='history'){
    const identity=currentUser,version=++userDetailVersion;userDetailTab=tab;workspaceEmpty('user-detail-content','正在读取用户资料…');byId('user-detail-identity').replaceChildren();byId('user-detail-metrics').replaceChildren();byId('user-detail-actions').replaceChildren();if(!byId('user-detail-dialog').open)byId('user-detail-dialog').showModal();
    try{const data=await request('/api/v1/admin/users/'+id);if(identity!==currentUser||version!==userDetailVersion||!byId('user-detail-dialog').open)return;userDetail=data.user;renderUserDetailHeader();await loadUserDetailTab(tab);}
    catch(error){if(identity===currentUser&&version===userDetailVersion)workspaceEmpty('user-detail-content',error.message);}
}
function renderUserDetailHeader(){
    const user=userDetail,identity=element('div','user-identity-copy'),line=element('div','user-name-line');line.append(element('h2','',user.username),element('span','muted','#'+user.id),element('span','badge '+(user.disabled?'danger':'success'),user.disabled?'已停用':'已启用'),element('span','badge','代理播放'));
    identity.append(line,element('p','muted','创建 '+(user.created_at?dateText(user.created_at):'未记录')+' · 更新 '+dateText(user.updated_at)+' · 活跃 '+dateText(user.last_seen_at)));
    byId('user-detail-identity').replaceChildren(workspaceAvatar(user.username),identity);
    const actions=byId('user-detail-actions');actions.replaceChildren(workspaceButton('编辑','edit',()=>openUserEditor(user),'button small primary'),workspaceButton('续期','clock',()=>openUserRenew(user),'button small'));if(!user.is_admin)actions.append(workspaceButton(user.disabled?'启用':'停用','shield',()=>confirmAccount(user),'button small'));const more=workspaceButton('','more',toggleUserDetailMenu,'icon-button');more.setAttribute('aria-label','更多用户操作');actions.append(more);const close=byId('user-detail-close');close.title='关闭用户详情';
    if(!byId('user-more-menu')){const menu=element('div','user-more-menu');menu.id='user-more-menu';actions.append(menu);}renderUserMoreMenu(user);
    const metrics=byId('user-detail-metrics');metrics.replaceChildren();for(const [label,value,hint]of [['邮箱 / Telegram','未迁入Go版','旧账号资料尚未同步'],['到期时间',user.valid_until?dateText(user.valid_until):'永久','订阅与续费规则未迁入'],['限速 / 并发 / 配额','限速未接入 · '+concurrencyText(user)+' 路','当前只执行活动传输并发限制'],['30天流量 / 积分',formatBytes(user.sent_bytes)+' · 积分未迁入','近 30 天实际响应字节']]){const item=element('div');item.append(element('span','muted',label),element('strong','',value),element('span','muted',hint));metrics.append(item);}
    const policy=byId('user-detail-policy');policy.replaceChildren(element('span','muted','播放策略'),element('span','badge','跟随站点默认'),element('span','badge blue',user.is_admin?'管理账号':'账号'),...user.tags.map(tag=>element('span','badge blue',tag)));
    for(const [title,active,description]of [['网页播放',true,'Emby 用户门户尚未开放'],['签到',false,'签到与积分未迁入'],['下载',!!user.allow_download,'客户端下载权限']]){const control=element('span','detail-permission '+(active?'enabled':''));control.append(element('span','permission-dot'),element('span','',title+(title==='下载'?(active?' 开':' 关'):' · 未迁入')));if(title==='网页播放'||title==='签到')control.title=description;policy.append(control);}
    if(user.note)policy.append(element('span','detail-note',user.note));
    const renewal=byId('user-detail-renewal');renewal.replaceChildren(element('strong','','自动续期'),element('span','badge','未迁入'),element('span','muted','播放续期规则和积分续期尚未接入'));const adjust=workspaceButton('调整规则','',()=>{location.hash='subscriptions';},'text-button');renewal.append(adjust);
    const tabs=byId('user-detail-tabs');tabs.replaceChildren();const counts={history:user.play_count||0,live:user.player_live_count||0,libraries:user.library_count||0,lines:entriesData?.entries?.length||0};for(const [key,label]of [['history','观影记录'],['live','在线会话'],['traffic','流量'],['libraries','媒体库'],['directories','目录授权'],['lines','线路授权'],['menu','菜单'],['events','活动 / 禁用'],['security','安全事件']]){const title=key==='directories'?'目录授权 · 未迁入':key==='security'?'安全事件 · 未迁入':key==='menu'?'菜单 · 未迁入':label;const button=workspaceButton(title,'',()=>key==='directories'||key==='security'||key==='menu'?showUnsupportedUserTab(title):loadUserDetailTab(key),'workspace-tab');button.dataset.userTab=key;button.setAttribute('aria-pressed',String(key===userDetailTab));if(counts[key]!=null)button.append(element('span','count-pill',counts[key]));tabs.append(button);}
}
function renderUserMoreMenu(user){const menu=byId('user-more-menu');menu.replaceChildren();menu.hidden=true;for(const [label,symbol,available,handler]of [['换绑邮箱 / TG','link',false,null],['重置密码','key',true,()=>{menu.hidden=true;openUserEditor(user);byId('user-edit-form').elements.password.focus();}],['调整积分','sparkles',false,null],['续期码管理','sparkles',false,null],['删除用户','close',false,null]]){const button=workspaceButton(label,symbol,handler,'more-menu-item'+(available?'':' is-unavailable'));button.disabled=!available;if(!available)button.title='对应旧业务尚未迁入 Go 版';if(label==='删除用户')button.classList.add('is-danger');menu.append(button);if(label==='续期码管理')menu.append(element('hr'));}}
function toggleUserDetailMenu(){const menu=byId('user-more-menu');menu.hidden=!menu.hidden;}
function showUnsupportedUserTab(label){userDetailTab='unsupported';byId('user-detail-tabs').querySelectorAll('button').forEach(button=>button.setAttribute('aria-pressed',String(button.textContent.startsWith(label))));workspaceEmpty('user-detail-content',label+'功能尚未迁入Go版，当前没有可读取数据。');}
async function loadUserDetailTab(tab){
    if(!userDetail)return;userDetailTab=tab;const id=userDetail.id,identity=currentUser,version=++userDetailVersion;
    byId('user-detail-tabs').querySelectorAll('button').forEach(button=>button.setAttribute('aria-pressed',String(button.dataset.userTab===tab)));workspaceEmpty('user-detail-content','正在读取…');
    try{
        const data=await request(tab==='lines'?'/api/v1/admin/entries':tab==='libraries'?'/api/v1/admin/libraries':'/api/v1/admin/users/'+id+'/activity?tab='+tab);
        if(version!==userDetailVersion||identity!==currentUser||!byId('user-detail-dialog').open)return;
        const container=byId('user-detail-content');container.replaceChildren();
        if(tab==='lines'){renderUserLineGrants(data);return;}
        if(tab==='libraries'){
            container.append(element('p','muted','当前账号使用站点已启用的媒体库。'));
            for(const library of data.libraries.filter(item=>item.enabled)){const row=element('article','detail-data-row');row.append(icon('disk'),element('strong','',library.name),element('span','badge',library.item_count+' 个文件'));container.append(row);}return;
        }
        if(!data.items.length){container.append(element('p','workspace-empty',({history:'暂无观影记录',live:'当前没有活动会话',traffic:'近 30 天暂无发送流量',events:'暂无访问与登录记录'})[tab]));return;}
        for(const item of data.items){const row=element('article','detail-data-row');
            if(tab==='history')row.append(icon('media'),element('strong','',item.title),element('span','muted',Math.floor(item.position_ms/60000)+' 分钟 · '+(item.finished?'已看完':'未看完')+' · '+(item.play_count||0)+' 次 · '+dateText(item.last_played_at||item.updated_at)));
            if(tab==='live')row.append(icon('signal'),element('strong','',item.title||item.client||'未知客户端'),element('span','badge '+(item.state==='paused'?'':'success'),item.state==='paused'?'已暂停':'播放中'),element('span','muted',(item.device||item.client||'未知设备')+' · '+lineName(item.line_key)+' · '+formatBytes(item.sent_bytes||0)+' · '+dateText(item.started_at)));
            if(tab==='traffic')row.append(icon('chart'),element('strong','',lineName(item.line_key)),element('span','muted',formatBytes(item.sent_bytes)+' · '+item.requests+' 次成功媒体请求'));
            if(tab==='events')row.append(element('span','badge '+(item.status_code<400?'success':'danger'),(item.event_type==='login'?'登录':'媒体')+' · '+item.status_code),element('strong','',lineName(item.line_key)),element('span','muted',(item.client||'未知客户端')+' · '+dateText(item.created_at)));
            container.append(row);
        }
    }catch(error){if(version===userDetailVersion&&identity===currentUser)workspaceEmpty('user-detail-content',error.message);}
}
function openUserRenew(user){
    if(user.is_admin){notify('管理员账号不可续期');return;}
    editingUser=user;byId('user-renew-title').textContent='快捷续期 · '+user.username;byId('renew-current-expiry').textContent=user.valid_until?dateText(user.valid_until):'永久';byId('renew-error').textContent='';byId('renew-days').value='30';byId('renew-date').value=localDateTime(user.valid_until);byId('user-renew-dialog').dataset.mode='extend';byId('renew-extend-panel').hidden=false;byId('renew-date-panel').hidden=true;document.querySelectorAll('[data-renew-mode]').forEach(button=>button.setAttribute('aria-pressed',String(button.dataset.renewMode==='extend')));byId('user-renew-dialog').showModal();
}
document.querySelectorAll('[data-renew-mode]').forEach(button=>button.addEventListener('click',()=>{const mode=button.dataset.renewMode;byId('user-renew-dialog').dataset.mode=mode;byId('renew-extend-panel').hidden=mode!=='extend';byId('renew-date-panel').hidden=mode!=='date';document.querySelectorAll('[data-renew-mode]').forEach(item=>item.setAttribute('aria-pressed',String(item===button)));}));
for(const [days,label]of [[7,'7天'],[30,'30天'],[90,'90天'],[180,'180天'],[365,'1年']]){const button=workspaceButton(label,'',()=>{byId('renew-days').value=days;},'button small');byId('renew-presets').append(button);}
byId('renew-forever').addEventListener('click',()=>{byId('renew-date').value='';});
byId('user-renew-form').addEventListener('submit',async event=>{
    event.preventDefault();const user=editingUser;if(!user||user.is_admin)return;const save=byId('renew-save'),identity=currentUser,epoch=workspaceEpoch;let validUntil=null;
    if(byId('user-renew-dialog').dataset.mode==='date')validUntil=byId('renew-date').value?new Date(byId('renew-date').value).toISOString():null;
    else{const days=Number(byId('renew-days').value);if(!Number.isInteger(days)||days<1||days>3650){byId('renew-error').textContent='请输入 1–3650 天';return;}const current=user.valid_until?new Date(user.valid_until):null;const base=current&&current>new Date()?current:new Date();validUntil=new Date(base.getTime()+days*86400000).toISOString();}
    const body=userProfilePayload(user);body.valid_until=validUntil;save.disabled=true;byId('renew-error').textContent='';
    try{await request('/api/v1/admin/users/'+user.id+'/profile',workspaceJSON('PUT',body));if(identity!==currentUser||epoch!==workspaceEpoch)return;byId('user-renew-dialog').close();await loadPage();await openUserDetail(user.id,userDetailTab);notify('到期时间已更新');}
    catch(error){if(identity===currentUser&&epoch===workspaceEpoch)byId('renew-error').textContent=error.message;}
    finally{save.disabled=false;}
});
function renderUserLineGrants(data){
    const user=userDetail,form=element('form','user-line-grants');const policy=workspaceField(form,'policy','线路授权',user.line_policy,'select',[['all','全部可用线路'],['selected','仅指定线路'],['none','禁止播放']]);
    const choices=element('div','grant-choices');for(const line of [{line_key:data.builtin_line,name:'内置线路'},...data.entries.filter(entry=>entry.purpose==='entry')]){const label=element('label','check-label'),input=element('input');input.type='checkbox';input.name='line';input.value=line.line_key;input.checked=user.allowed_lines.includes(line.line_key);label.append(input,element('span','',line.name));choices.append(label);}form.append(choices);
    const update=()=>{choices.hidden=policy.value!=='selected';};policy.addEventListener('change',update);update();form.append(workspaceButton('保存线路授权','','','button primary'));
    const submit=form.lastElementChild;submit.type='submit';form.addEventListener('submit',async event=>{event.preventDefault();submit.disabled=true;const identity=currentUser,version=userDetailVersion;try{const body=userProfilePayload(user);body.line_policy=policy.value;body.allowed_lines=[...form.querySelectorAll('input[name=line]:checked')].map(input=>input.value);await request('/api/v1/admin/users/'+user.id+'/profile',workspaceJSON('PUT',body));if(identity===currentUser&&version===userDetailVersion){await openUserDetail(user.id,'lines');loadPage();}}catch(error){if(identity===currentUser&&version===userDetailVersion){const note=element('p','error-message',error.message);form.append(note);}}finally{submit.disabled=false;}});
    byId('user-detail-content').append(element('p','muted','站点的访问规则仍同时生效。已发出的内容无法收回，新播放请求按保存后的授权核验。'),form);
}
byId('user-detail-close').addEventListener('click',()=>byId('user-detail-dialog').close());
byId('user-detail-dialog').addEventListener('close',()=>{userDetailVersion++;userDetail=null;for(const id of ['user-detail-identity','user-detail-actions','user-detail-metrics','user-detail-policy','user-detail-tabs','user-detail-content'])byId(id).replaceChildren();});

function workspaceField(parent,name,label,value,type='text',options){
    const field=element('label','workspace-field',label);let input;
    if(type==='select'){input=element('select');input.append(...options.map(([key,text])=>new Option(text,key)));}
    else input=element(type==='textarea'?'textarea':'input');input.name=name;
    if(type!=='select'&&type!=='textarea')input.type=type;
    if(type==='checkbox')input.checked=!!value;else input.value=value??'';
    if(type==='password')input.autocomplete='new-password';field.append(input);parent.append(field);return input;
}
function localDateTime(value){if(!value)return '';const date=new Date(value);return new Date(date-date.getTimezoneOffset()*60000).toISOString().slice(0,16);}
function userProfilePayload(user){return {revision:user.revision,disabled:user.disabled,is_admin:user.is_admin,valid_until:user.valid_until,note:user.note||'',tags:user.tags||[],max_concurrent:user.max_concurrent,line_policy:user.line_policy||'all',allowed_lines:user.allowed_lines||[],allow_download:Boolean(user.allow_download)};}
function openUserEditor(account){
    if(userSaving)return;editingUser=account;const fields=byId('user-edit-fields');fields.replaceChildren();byId('user-edit-error').textContent='';byId('user-edit-title').textContent=account?'编辑用户 · '+account.username:'新建用户';byId('user-edit-save').textContent=account?'保存修改':'创建用户';
    const left=element('div','user-edit-column'),right=element('div','user-edit-column');left.append(element('h3','','基本资料'));const basics=element('div','config-grid');
    const username=workspaceField(basics,'username','用户名 *',account?.username||'');username.required=!account;username.disabled=!!account;username.maxLength=128;
    const password=workspaceField(basics,'password','密码'+(account?'':' *'),'','password');password.required=!account;password.minLength=12;password.maxLength=72;password.placeholder=account?'留空保持原密码；改密后需重新登录':'12–72 字节';left.append(basics);
    left.append(element('span','muted','头像上传未迁入；当前使用账号首字母标识。'));
    const note=workspaceField(left,'note','备注',account?.note||'','textarea');note.maxLength=2000;note.placeholder='内部备注，仅管理员可见';
    const tags=workspaceField(left,'tags','用户标签（逗号分隔）',account?.tags?.join(', ')||'');tags.maxLength=500;left.append(element('p','muted','标签用于分层与检索，不会自动授予套餐或白名单权限。'));
    left.append(element('h3','','账号与权限'));const settings=element('div','setting-rows');
    workspaceSwitch(settings,'enabled','启用账号','停用后无法登录，也不能播放',!account?.disabled);
    const adminSwitch=workspaceSwitch(settings,'is_admin','管理员','可进入后台管理当前服务器',account?.is_admin);if(account?.is_admin)adminSwitch.disabled=true;
    workspaceSwitch(settings,'allow_download','允许下载','通过 Emby 兼容下载端点提供原媒体文件',account?.allow_download);
    const webPlay=workspaceSwitch(settings,'web_play','网页播放','用户门户功能尚未迁入，当前开关不可用',false);webPlay.disabled=true;
    const signIn=workspaceSwitch(settings,'sign_in','签到权限','签到与积分业务尚未迁入，当前开关不可用',false);signIn.disabled=true;
    const expiryRow=element('div','setting-row'),expiryLabel=element('div');expiryLabel.append(element('strong','','到期时间'),element('p','muted','按当前时区设置，可一键清空'));const expiryControls=element('div','inline-actions');const expiry=element('input');expiry.type='datetime-local';expiry.name='valid_until';expiry.setAttribute('aria-label','到期时间');expiry.value=localDateTime(account?.valid_until);if(account?.is_admin)expiry.disabled=true;const forever=workspaceButton('设为永不过期','',()=>{expiry.value='';},'button small');expiryControls.append(expiry,forever);expiryRow.append(expiryLabel,expiryControls);settings.append(expiryRow);left.append(settings);
    right.append(element('h3','','播放限制'));const restrictions=element('div','setting-rows');const bandwidth=element('div','setting-row vertical');bandwidth.append(element('strong','','带宽限速'),element('p','muted','按 Mbps 独立限速尚未接入。'));restrictions.append(bandwidth);const concurrency=element('div','setting-row vertical');concurrency.append(element('strong','','同时传输'));
    const presets=element('div','inline-actions');const limit=element('input');limit.type='number';limit.name='max_concurrent';limit.min='0';limit.max='100';limit.value=account?.max_concurrent??usersResult?.default_max_concurrent??0;limit.setAttribute('aria-label','同时传输数');
    const inherit=element('input');inherit.type='checkbox';inherit.name='inherit_concurrent';inherit.checked=account?.max_concurrent==null;const inheritLabel=element('label','check-label');inheritLabel.append(inherit,element('span','','跟随站点默认'));
    for(const [value,label]of [[0,'不限'],[1,'1 路'],[2,'2 路'],[3,'3 路']]){const button=workspaceButton(label,'',()=>{limit.value=value;inherit.checked=false;updateLimit();},'button small');button.dataset.limit=value;presets.append(button);}presets.append(limit,element('span','muted','路'));
    const updateLimit=()=>{limit.disabled=inherit.checked;presets.querySelectorAll('button').forEach(button=>button.setAttribute('aria-pressed',String(!inherit.checked&&Number(limit.value)===Number(button.dataset.limit))));};inherit.addEventListener('change',updateLimit);limit.addEventListener('input',()=>{inherit.checked=false;updateLimit();});updateLimit();concurrency.append(presets,inheritLabel,element('p','muted','同时打开的活动文件请求；每条 Range 请求独立计数。'));restrictions.append(concurrency);const quota=element('div','setting-row vertical');quota.append(element('strong','','播放流量配额'),element('p','muted','滚动流量配额尚未接入。'));restrictions.append(quota);right.append(restrictions);
    right.append(element('h3','','网盘播放方式'));const strategy=element('div','playback-policy-choice');strategy.append(element('strong','','跟随站点默认'),element('p','muted','网盘 302 / 共享账号策略尚未迁入；目前只有服务端鉴权的直接流。'));for(const label of ['共享子账号 302','用户自己的网盘账号']){const option=element('label','check-label unavailable-choice');const radio=element('input');radio.type='radio';radio.name='cloud_playback';radio.disabled=true;option.append(radio,element('span','',label+' · 未接入'));strategy.append(option);}right.append(strategy);
    right.append(element('h3','','线路授权'));const policy=workspaceField(right,'line_policy','授权策略',account?.line_policy||'all','select',[['all','全部可用线路'],['selected','保留已选线路'],['none','禁止播放']]);if(!account)policy.querySelector('option[value=selected]').disabled=true;
    if(account)right.append(element('p','muted','具体线路可在用户详情的“线路授权”中选择。'));
    fields.append(left,right);byId('user-edit-dialog').showModal();
}
function workspaceSwitch(parent,name,title,description,checked){const row=element('label','setting-row'),copy=element('div');copy.append(element('strong','',title),element('p','muted',description));const input=element('input','workspace-switch');input.type='checkbox';input.name=name;input.checked=checked;input.setAttribute('role','switch');input.setAttribute('aria-label',title);row.append(copy,input);parent.append(row);return input;}
byId('user-edit-form').addEventListener('submit',async event=>{
    event.preventDefault();if(userSaving||!currentUser)return;const form=event.currentTarget,fields=form.elements,user=editingUser,identity=currentUser,epoch=workspaceEpoch;userSaving=true;byId('user-edit-save').disabled=true;byId('user-edit-error').textContent='';
    const body={...(user?userProfilePayload(user):{}),username:fields.username.value,password:fields.password.value,disabled:!fields.enabled.checked,is_admin:fields.is_admin.checked,valid_until:fields.valid_until.value?new Date(fields.valid_until.value).toISOString():null,note:fields.note.value,tags:fields.tags.value.split(/[,，]/).map(value=>value.trim()).filter(Boolean),max_concurrent:fields.inherit_concurrent.checked?null:Number(fields.max_concurrent.value),line_policy:fields.line_policy.value,allowed_lines:user?.allowed_lines||[],allow_download:fields.allow_download.checked};
    try{await request('/api/v1/admin/users'+(user?'/'+user.id+'/profile':''),workspaceJSON(user?'PUT':'POST',body));if(identity!==currentUser||epoch!==workspaceEpoch)return;byId('user-edit-dialog').close();await loadPage();if(user&&byId('user-detail-dialog').open)await openUserDetail(user.id,userDetailTab);notify(user?'用户资料已保存':'用户已创建');}
    catch(error){if(identity===currentUser&&epoch===workspaceEpoch)byId('user-edit-error').textContent=error.message;}
    finally{fields.password.value='';userSaving=false;byId('user-edit-save').disabled=false;}
});
byId('user-edit-dialog').addEventListener('close',()=>{const input=byId('user-edit-form').elements.password;if(input)input.value='';});

let nodeRole='all', nodeSetting='network';
function renderWorkspaceNodes(data){
    entriesData=data;const query=byId('node-search').value.toLowerCase();
    const visible=item=>[item.name,item.key,item.line_key,item.base_url].some(value=>String(value||'').toLowerCase().includes(query));
    const active=dashboardData.nodes.filter(node=>node.online),historical=dashboardData.nodes.filter(node=>!node.online);
    const builtins=byId('node-list');builtins.replaceChildren(...active.filter(visible).map(node=>workspaceNodeCard(node,data)));
    if(!builtins.children.length)builtins.append(element('p','workspace-empty',query?'没有匹配的内置节点':'当前没有在线节点'));
    byId('node-builtin-count').textContent=active.length+' 个在线';
    byId('node-history').hidden=!historical.length;byId('node-history-list').replaceChildren(...historical.map(node=>workspaceNodeCard(node,data)));
    const entries=byId('entry-list');entries.replaceChildren(...data.entries.filter(visible).map(workspaceEntryCard));
    if(!entries.children.length)entries.append(element('p','workspace-empty',query?'没有匹配的手动地址':'尚未添加手动反代地址'));
    byId('entry-count').textContent=data.entries.length;byId('entry-add').disabled=!data.encryption_available;
    byId('entry-add').title=data.encryption_available?'新增反代地址':'请先在容器环境配置传输加密密钥';
    byId('node-live').replaceChildren(...liveRows());
    applyNodeView();
    const cards=[['在线节点',active.length,active.length+' 个内置媒体服务 · '+data.entries.filter(entry=>entry.enabled).length+' 个启用手动入口','node'],['节点角色','媒体 / 接入','手动反代 '+data.entries.length+' 个 · 当前服务 '+data.builtin_line,'route'],['版本 / 健康','Go 开发版',data.entries.filter(entry=>entry.health==='healthy').length+' 个手动地址检测正常','shield']];
    if(page!=='settings')byId('summary').replaceChildren(...cards.map(summaryCard));
    if(focusLive){focusLive=false;byId('node-live').closest('.live-card').scrollIntoView({block:'start'});}
    if(nodeTab==='playback')renderNodeSetting();
}
function workspaceNodeCard(node,data){
    const card=element('article','workspace-node-card'),heading=element('div','node-card-title');
    heading.append(icon('disk'),element('h3','',node.key===data.current_node_key?data.node_profile.data.name:node.name),element('span','badge '+(node.online?'success':'danger'),node.online?'在线':'离线'));
    const details=element('dl','node-details');for(const [label,value]of [['节点 ID',node.key],['接入线路',node.line_key],['最近心跳',dateText(node.last_seen_at)],['本周期发送',formatBytes(node.sent_bytes)],['媒体请求',String(node.requests)]])details.append(element('dt','',label),element('dd','',value));
    card.append(heading,element('p','muted','内置媒体服务 · 随本实例部署'),details);
    if(node.key===data.current_node_key){const actions=element('div','node-card-actions');actions.append(workspaceButton('编辑节点','edit',openBuiltinNodeEditor,'button small'),workspaceButton('访问规则','shield',()=>{location.hash='control';},'button small'));card.append(actions);}
    return card;
}
function workspaceEntryCard(entry){
    const card=element('article','workspace-node-card'),heading=element('div','node-card-title');heading.append(icon('node'),element('h3','',entry.name),element('span','badge '+(entry.health==='healthy'?'success':entry.health==='unreachable'?'danger':''),({healthy:'检测正常',unknown:'未检测',unreachable:'不可达'})[entry.health]));
    const enabled=element('input','workspace-switch');enabled.type='checkbox';enabled.setAttribute('role','switch');enabled.setAttribute('aria-label','启用 '+entry.name);enabled.checked=entry.enabled;enabled.addEventListener('change',()=>{enabled.checked=entry.enabled;confirmAction(entry.enabled?'停用接入地址':'启用接入地址',entry.enabled?'停用后该入口的新请求将被拒绝。':'启用后按已部署的反代配置接收请求。',async()=>{await request('/api/v1/admin/entries/'+entry.id,workspaceJSON('PUT',entryPayload(entry,{enabled:!entry.enabled})));});});heading.append(enabled);
    const details=element('dl','node-details');for(const [label,value]of [['用途',entry.purpose==='entry'?'接入入口':'播放出口（待接入）'],['分发地址',entry.base_url],['线路标识',entry.line_key],['健康检查',entry.base_url+'/health'],['最近检测',dateText(entry.last_checked_at)],['最近成功',dateText(entry.last_success_at)],['状态',entry.enabled?'启用':'停用']])details.append(element('dt','',label),element('dd','',value));
    const actions=element('div','node-card-actions');actions.append(workspaceButton('编辑','edit',()=>openEntryEditor(entry),'button small'),workspaceButton('检测','signal',event=>checkEntry(entry,event.currentTarget),'button small'));
    if(entry.purpose==='entry')actions.append(workspaceButton('反代配置','file',()=>openEntryProxy(entry),'button small'));actions.append(workspaceButton('移除','close',()=>confirmAction('移除反代地址','移除 '+entry.name+' 后该线路令牌失效，历史访问记录会保留。',async()=>{await request('/api/v1/admin/entries/'+entry.id,workspaceJSON('DELETE',{revision:entry.revision}));}),'button small danger-button'));
    card.append(heading,details);if(entry.note)card.append(element('p','muted',entry.note));card.append(actions);return card;
}
function entryPayload(entry,changes={}){const url=new URL(entry.base_url);return {revision:entry.revision,name:entry.name,scheme:url.protocol.slice(0,-1),host:url.hostname,port:url.port,path:url.pathname==='/'?'':url.pathname,purpose:entry.purpose,note:entry.note,enabled:entry.enabled,...changes};}
function applyNodeView(){
    byId('node-list').classList.toggle('node-list-mode',nodeView==='list');byId('entry-list').classList.toggle('node-list-mode',nodeView==='list');
    byId('node-card-view').setAttribute('aria-pressed',String(nodeView==='cards'));byId('node-list-view').setAttribute('aria-pressed',String(nodeView==='list'));
    byId('node-role-filter').querySelectorAll('button').forEach(button=>button.setAttribute('aria-pressed',String(button.dataset.nodeRole===nodeRole)));
    byId('node-list').closest('.node-group').hidden=nodeRole==='entry';byId('entry-list').closest('.node-group').hidden=nodeRole==='builtin';
    byId('nodes-workspace').hidden=nodeTab!=='nodes';byId('node-playback-workspace').hidden=nodeTab!=='playback';byId('nodes-tab').setAttribute('aria-selected',String(nodeTab==='nodes'));byId('node-playback-tab').setAttribute('aria-selected',String(nodeTab==='playback'));
}
function openBuiltinNodeEditor(){const data=entriesData;openCatalogForm('编辑内置服务',[{key:'name',label:'服务名称',value:data.node_profile.data.name,required:true,maxLength:128}],async values=>{await request('/api/v1/admin/settings/nodes',workspaceJSON('PUT',{revision:data.node_profile.revision,data:{name:values.get('name')}}));},'当前服务器的内置服务实例共用此名称；线路标识与监听地址由部署配置决定。');}
function openEntryEditor(entry){
    if(entrySaving)return;editingEntry=entry;const fields=byId('entry-edit-fields');fields.replaceChildren();byId('entry-edit-error').textContent='';byId('entry-edit-title').textContent=entry?'编辑手动反代地址':'新增手动反代地址';byId('entry-edit-save').textContent=entry?'保存修改':'创建地址';
    const values=entry?entryPayload(entry):{name:'',host:'',port:'',scheme:'https',path:'',purpose:'entry',note:'',enabled:true};
    const name=workspaceField(fields,'name','名称 *',values.name);name.required=true;name.maxLength=128;
    workspaceField(fields,'purpose','用途',values.purpose,'select',[['entry','接入入口（ENTRY）'],['play_egress','播放出口（待接入）']]).querySelector('option[value=play_egress]').disabled=values.purpose!=='play_egress';
    const host=workspaceField(fields,'host','域名 / IP *',values.host);host.required=true;host.maxLength=512;host.placeholder='例如 media.example.com，可包含路径';
    workspaceField(fields,'scheme','协议',values.scheme,'select',[['https','HTTPS'],['http','HTTP']]);const port=workspaceField(fields,'port','端口（可选）',values.port,'number');port.min=1;port.max=65535;port.placeholder='使用协议默认端口';
    const path=workspaceField(fields,'path','路径（可选）',values.path);path.maxLength=512;path.placeholder='/media';
    workspaceSwitch(fields,'enabled','启用地址','新请求使用入口令牌识别线路',values.enabled);
    const note=workspaceField(fields,'note','备注',values.note,'textarea');note.maxLength=2000;note.closest('label').classList.add('full-width');
    byId('entry-edit-dialog').showModal();
}
byId('entry-edit-form').addEventListener('submit',async event=>{
    event.preventDefault();if(entrySaving)return;const fields=event.currentTarget.elements,entry=editingEntry,identity=currentUser,epoch=workspaceEpoch;entrySaving=true;byId('entry-edit-save').disabled=true;byId('entry-edit-error').textContent='';
    const body={name:fields.name.value,host:fields.host.value,scheme:fields.scheme.value,port:fields.port.value,path:fields.path.value,purpose:fields.purpose.value,enabled:fields.enabled.checked,note:fields.note.value,...(entry?{revision:entry.revision}:{})};
    try{await request('/api/v1/admin/entries'+(entry?'/'+entry.id:''),workspaceJSON(entry?'PUT':'POST',body));if(identity!==currentUser||epoch!==workspaceEpoch)return;byId('entry-edit-dialog').close();await loadPage();notify('线路地址已保存');}
    catch(error){if(identity===currentUser&&epoch===workspaceEpoch)byId('entry-edit-error').textContent=error.message;}
    finally{entrySaving=false;byId('entry-edit-save').disabled=false;}
});
async function checkEntry(entry,button){const identity=currentUser,epoch=workspaceEpoch;button.disabled=true;try{const data=await request('/api/v1/admin/entries/'+entry.id+'/check',{method:'POST'});if(identity!==currentUser||epoch!==workspaceEpoch)return;await loadPage();notify(data.healthy?'健康检查通过':'地址不可达，请核对反代配置与 /health');}catch(error){if(identity===currentUser&&epoch===workspaceEpoch)notify(error.message);}finally{button.disabled=false;}}
async function openEntryProxy(entry){const identity=currentUser,epoch=workspaceEpoch;byId('entry-proxy-code').textContent='正在读取…';byId('entry-proxy-dialog').showModal();try{const data=await request('/api/v1/admin/entries/'+entry.id+'/proxy');if(identity===currentUser&&epoch===workspaceEpoch&&byId('entry-proxy-dialog').open)byId('entry-proxy-code').textContent=data.config;}catch(error){if(identity===currentUser&&epoch===workspaceEpoch)byId('entry-proxy-message').textContent=error.message;}}
byId('entry-proxy-copy').addEventListener('click',async()=>{try{await navigator.clipboard.writeText(byId('entry-proxy-code').textContent);byId('entry-proxy-message').textContent='已复制配置';}catch{byId('entry-proxy-message').textContent='复制失败，请选择上方配置手动复制';}});
byId('entry-add').addEventListener('click',()=>openEntryEditor(null));byId('node-search').addEventListener('input',()=>{if(entriesData)renderWorkspaceNodes(entriesData);});
byId('node-role-filter').querySelectorAll('button').forEach(button=>button.addEventListener('click',()=>{nodeRole=button.dataset.nodeRole;byId('node-role-filter').querySelectorAll('button').forEach(item=>item.setAttribute('aria-pressed',String(item===button)));applyNodeView();}));
byId('node-card-view').addEventListener('click',()=>{nodeView='cards';applyNodeView();});byId('node-list-view').addEventListener('click',()=>{nodeView='list';applyNodeView();});
byId('nodes-tab').addEventListener('click',()=>{nodeTab='nodes';applyNodeView();});byId('node-playback-tab').addEventListener('click',()=>{nodeTab='playback';applyNodeView();renderNodeSetting();});
document.querySelectorAll('[data-node-setting]').forEach(button=>button.addEventListener('click',()=>{nodeSetting=button.dataset.nodeSetting;renderNodeSetting();}));
function renderNodeSetting(){
    const content=byId('node-setting-content');if(content.dataset.setting===nodeSetting&&content.dataset.context===page)return;content.dataset.setting=nodeSetting;content.dataset.context=page;
    const sections={network:['CDN 优选','Google 下载域名按 DNS 候选检测 TLS 连通性，选用结果仅缓存在当前节点。连接继续校验原域名证书。','#access'],policy:['访问与并发','站点访问策略与用户独立并发、线路授权共同决定新播放请求是否放行。','#control'],storage:['文件与传输','在文件运维检查挂载范围，下载和上传进度由存储任务管理。','#files']};
    const [title,text,url]=sections[nodeSetting];byId('node-setting-heading').textContent=title;const link=element('a','button primary','打开配置');link.href=url;link.dataset.nodeConfigLink='1';byId('node-setting-content').replaceChildren(element('p','muted',text),link);
    document.querySelectorAll('[data-node-setting]').forEach(button=>button.classList.toggle('active',button.dataset.nodeSetting===nodeSetting));
    if(nodeSetting==='network')renderGoogleNetworkForm();
}
function renderGoogleNetworkForm(){
    const content=byId('node-setting-content');content.querySelector('[data-node-config-link]')?.remove();
    const form=element('form','google-network-form'),host=workspaceField(form,'host','下载域名','drive.usercontent.google.com');host.required=true;host.maxLength=253;host.autocomplete='off';
    const actions=element('div','inline-actions'),probe=workspaceButton('检测与优选','signal',null,'button primary');probe.type='submit';const refresh=workspaceButton('刷新状态','refresh',()=>readGoogleNetwork());actions.append(probe,refresh);form.append(actions,element('p','muted','每个域名每分钟最多检测一次；使用代理时由代理解析和选择 IP。需在部署环境开启 Google IP 优选。'));
    const status=element('div');status.id='google-network-status';content.append(form,status);
    form.addEventListener('submit',async event=>{event.preventDefault();const identity=currentUser,epoch=workspaceEpoch;probe.disabled=true;try{await request('/api/v1/admin/google/network/probe',workspaceJSON('POST',{host:host.value.trim()}));if(identity===currentUser&&epoch===workspaceEpoch)await readGoogleNetwork();}catch(error){if(identity===currentUser&&epoch===workspaceEpoch)status.replaceChildren(element('p','error-message',error.message));}finally{probe.disabled=false;}});
    readGoogleNetwork();
}
async function readGoogleNetwork(){
    const identity=currentUser,epoch=workspaceEpoch,target=byId('google-network-status');if(!target)return;
    try{const data=await request('/api/v1/admin/google/network');if(identity!==currentUser||epoch!==workspaceEpoch||!target.isConnected)return;target.replaceChildren(element('p','muted',data.enabled?'当前节点已启用 IP 优选':'当前节点未启用 IP 优选'));for(const host of data.hosts||[]){const row=element('article','detail-data-row');row.append(element('strong','',host.host),element('span','badge',host.selected_ip||host.route),element('span','muted','最近检测 '+dateText(host.checked_at)));for(const candidate of host.candidates||[])row.append(element('span','muted',candidate.ip+' · '+(candidate.success?candidate.tls_connect_ms.toFixed(1)+' ms':'不可达')));target.append(row);}}catch(error){if(identity===currentUser&&epoch===workspaceEpoch&&target.isConnected)target.replaceChildren(element('p','error-message',error.message));}
}

function openWorkspaceJump(){if(!currentUser)return;jumpIndex=0;byId('jump-search').value='';renderWorkspaceJump();byId('jump-dialog').showModal();byId('jump-search').focus();}
function renderWorkspaceJump(){
    const query=byId('jump-search').value.trim().toLowerCase();const results=byId('jump-results');results.replaceChildren();jumpOptions=[];
    const supplemental=['strm','integrations','telegram','portal'];const groups=query?[['搜索结果',[...workspaceNavigation.flatMap(([,keys])=>keys),...supplemental]]]:[['最近访问',jumpRecent],...workspaceNavigation,['工具与门户',supplemental]];
    for(const [label,keys]of groups){const matches=keys.filter(key=>!query||(workspaceTitle(key)+' '+pages[key][1]+' '+key).toLowerCase().includes(query));if(!matches.length)continue;const section=element('section','command-group');section.append(element('h3','',label));
        for(const key of matches){const button=workspaceButton('','',()=>activateWorkspaceJump(key),'command-option');button.id='jump-option-'+jumpOptions.length;button.setAttribute('role','option');const copy=element('span','command-copy');copy.append(element('strong','',workspaceTitle(key)),element('small','',pages[key][1]));const iconBox=element('span','command-icon');iconBox.append(icon(workspaceIcons[key]));button.append(iconBox,copy);if(key===page)button.append(element('span','command-current','当前'));button.append(icon('enter'));section.append(button);jumpOptions.push(button);}results.append(section);
    }
    if(!jumpOptions.length)results.append(element('p','workspace-empty','没有匹配的页面'));
    jumpIndex=Math.min(jumpIndex,Math.max(0,jumpOptions.length-1));updateJumpSelection(false);byId('jump-count').textContent=jumpOptions.length+' 个结果';
}
function updateJumpSelection(scroll=true){jumpOptions.forEach((button,index)=>button.setAttribute('aria-selected',String(index===jumpIndex)));if(jumpOptions[jumpIndex]){byId('jump-search').setAttribute('aria-activedescendant',jumpOptions[jumpIndex].id);if(scroll)jumpOptions[jumpIndex].scrollIntoView({block:'nearest'});}else byId('jump-search').removeAttribute('aria-activedescendant');}
function activateWorkspaceJump(key){byId('jump-dialog').close();if(page===key)loadPage();else location.hash=key;}
byId('jump-dialog').addEventListener('keydown',event=>{if(event.key==='ArrowDown'||event.key==='ArrowUp'){event.preventDefault();if(jumpOptions.length)jumpIndex=(jumpIndex+(event.key==='ArrowDown'?1:-1)+jumpOptions.length)%jumpOptions.length;updateJumpSelection();}else if(event.key==='Enter'&&document.activeElement===byId('jump-search')){event.preventDefault();jumpOptions[jumpIndex]?.click();}});
