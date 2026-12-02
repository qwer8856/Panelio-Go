'use strict';

const byId = id => document.getElementById(id);

function dialogIsSubmitting(dialog) {
    if (dialog.getAttribute('aria-busy') === 'true') return true;
    if (dialog.classList.contains('provider-config-dialog')) return accessBusy;
    return [...dialog.querySelectorAll('button,input')].some(control =>
        control.form && dialog.contains(control.form) && control.type === 'submit' && control.disabled);
}
function isDialogBackdrop(event) {
    const dialog = event.target;
    if (!(dialog instanceof HTMLDialogElement) || !dialog.open) return false;
    const bounds = dialog.getBoundingClientRect();
    return event.clientX < bounds.left || event.clientX > bounds.right || event.clientY < bounds.top || event.clientY > bounds.bottom;
}
let backdropPointer = null;
document.addEventListener('pointerdown', event => {
    backdropPointer = event.button === 0 && isDialogBackdrop(event) ? event.target : null;
}, true);
document.addEventListener('pointercancel', () => { backdropPointer = null; }, true);
document.addEventListener('click', event => {
    const dialog = backdropPointer;
    backdropPointer = null;
    if (!dialog || event.target !== dialog || !isDialogBackdrop(event) || dialogIsSubmitting(dialog)) return;
    if (dialog.dispatchEvent(new Event('cancel', { cancelable: true }))) dialog.close();
}, true);
document.addEventListener('cancel', event => {
    if (event.target instanceof HTMLDialogElement && dialogIsSubmitting(event.target)) event.preventDefault();
}, true);

const pages = {
    overview: ['仪表盘', '实时监控媒体服务、传输流量、安全事件与任务状态'],
    reports: ['播放报表', '查看播放趋势、活跃用户、流量与设备分布'],
    media: ['媒体管理', '浏览已入库的媒体文件，按名称快速查找'],
    scraping: ['刮削任务', '管理扫描、多来源刮削、重试和人工纠正'],
    strm: ['STRM 管理', '生成播放入口文件，管理专用播放授权与到期时间'],
    access: ['云盘管理', '管理云盘、本地存储与 MP 整理文件上传'],
    drive: ['浏览文件', '浏览 Google Drive 中的文件夹与文件'],
    storage: ['存储任务', '管理云盘下载与 MP 整理文件上传队列'],
    integrations: ['集成配置', '查看 Google Drive、Telegram Bot 与 qBittorrent 连接状态'],
    users: ['用户管理', '查看用户状态、到期时间、在线会话和最近流量'],
    nodes: ['节点与播放设置', '统一管理内置节点、手动反代入口以及播放线路'],
    security: ['安全审计', '追踪登录结果、来源线路与媒体请求记录'],
    tasks: ['调度中心', '集中查看任务状态、定时配置与执行历史'],
    organization:['媒体整理','检查重复版本和已收录范围内的缺集'],
    subtitles:['字幕中心','关联、保存和下载媒体字幕'],
    control:['访问管控','配置并执行客户端、线路、网络和并发限制'],
    telegram:['Telegram Bot','配置群组联动、通知和只读命令'],
    settings:['系统配置','管理数据库运行配置与刮削服务'],
    logs:['系统日志','检索运行事件并管理日志留存'],
    shares:['分享转存','解析当前 Google 账号可访问的分享文件并加入下载任务'],
    files:['文件运维','检查挂载目录、文件状态与传输结果'],
    subscriptions:['求片订阅管理','用户求片订阅与寻源入库'],
    cloudplayback:['网盘 302','网盘直连与用户播放策略'],
    portal:['用户门户','个人账号与播放服务入口']
};
// Public routes follow the workbench navigation. Older bookmarks remain valid.
const adminPageRoutes = {
    overview:'/dashboard',reports:'/reports',media:'/libraries',organization:'/media-organizer',
    subtitles:'/subtitles',subscriptions:'/subscriptions',shares:'/share-save',nodes:'/nodes',
    access:'/storage/sources',storage:'/storage/tasks',scraping:'/tasks/scrape',files:'/storage/mounts',
    users:'/users',cloudplayback:'/settings/cloud-playback',control:'/client-allow',security:'/security',
    tasks:'/tasks',logs:'/system/logs',settings:'/system',portal:'/portal',drive:'/storage/browser',
    strm:'/strm',integrations:'/integrations',telegram:'/telegram'
};
function adminPageURL(key, query='') { return '#'+(adminPageRoutes[key]||adminPageRoutes.overview)+(query?'?'+query:''); }
const pageSize = 30;
let currentUser = null;
let page = 'overview';
let controller = null;
let loadingVersion = 0;
let polling = null;
let searchDelay = null;
let action = null;
let offsets = { media: 0, users: 0, events: 0 };
let summary = null;
let media = [];
let accounts = [];
let jobs = [];
let dashboardData = null;
let rangeName = '7d';
let chartMetric = 'requests';
let events = [];
let taskDefinitions = [];
let taskRuns = [];
let selectedTaskId = 0;
let taskView = 'overview';
let editingTask = null;
let taskFailureHistory = false;
let auditView = false;
let popularityView = 'hot';
let showRoutine = false;
let scanSubmitting = false;
let focusLive = false;
let securityFilters = {};
const mobileNavigation = matchMedia('(max-width: 900px)');

const errorMessages = {
    invalid_credentials: '用户名、密码或账号状态不允许登录',
    authentication_required: '登录已失效，请重新登录',
    login_rate_limited: '尝试过于频繁，请一分钟后重试',
    login_busy: '登录服务繁忙，请稍后再试',
    login_service_unavailable: '登录服务暂时不可用，请稍后重试',
    database_unavailable: '暂时无法读取数据，请稍后重试',
    admin_required: '此账号没有后台管理权限',
    admin_account_protected: '管理员账号受保护',
    scan_already_pending: '媒体扫描已在队列中',
    csrf_required: '请求校验失败，请重新打开页面',
    task_already_active: '任务已经排队或正在执行',
    task_config_conflict: '任务配置已更新，请关闭弹窗、刷新后重新编辑',
    invalid_task_config: '请检查间隔、Cron、时区、超时与重试次数',
    traffic_recording_unavailable: '暂时无法建立流量记录，请稍后重试',
    invalid_event_filter: '请检查用户 ID 和线路标识'
};

async function request(url, options = {}) {
    let response;
    try { response = await fetch(url, {
        credentials: 'same-origin',
        ...options,
        headers: { 'X-Panelio-CSRF': '1', ...options.headers }
    }); } catch (error) {
        if (error.name === 'AbortError') throw error;
        throw new Error('网络连接失败，请稍后重试');
    }
    let data = null;
    try { if (response.status !== 204) data = await response.json(); }
    catch { const error = new Error('服务响应异常，请稍后重试'); error.status = response.status; throw error; }
    if (!response.ok) {
        const error = new Error(errorMessages[data?.error] || '操作未完成，请重试');
        error.status = response.status;
        throw error;
    }
    return data;
}

function element(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined) node.textContent = String(text);
    return node;
}

function icon(name) {
    const node = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    node.setAttribute('aria-hidden', 'true');
    if (name === 'signal') {
        node.setAttribute('viewBox','0 0 24 24');
        node.classList.add('signal-icon');
        node.classList.toggle('is-active',Boolean(summary?.live_streams));
        for (let index=0; index<4; index++) {
            const bar = document.createElementNS(node.namespaceURI,'rect');
            bar.setAttribute('x',3+index*5);
            bar.setAttribute('y',20-(index+1)*4);
            bar.setAttribute('width',2.5);
            bar.setAttribute('height',(index+1)*4);
            bar.setAttribute('rx',1);
            bar.setAttribute('class','signal-bar signal-bar-' + index);
            node.append(bar);
        }
        return node;
    }
    const use = document.createElementNS(node.namespaceURI, 'use');
    use.setAttribute('href', '#i-' + name);
    node.append(use);
    return node;
}

function formatBytes(value) {
    if (!value) return '0 B';
    const unit = Math.min(4, Math.floor(Math.log(value) / Math.log(1024)));
    return (value / 1024 ** unit).toLocaleString('zh-CN', { maximumFractionDigits: 1 }) +
        ' ' + ['B', 'KB', 'MB', 'GB', 'TB'][unit];
}

function dateText(value) {
    return value ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '—';
}

function notify(text) {
    byId('notice').textContent = text;
    byId('notice').hidden = !text;
}

function stopReading() {
    clearTimeout(polling);
    controller?.abort();
    loadingVersion++;
    byId('refresh').classList.remove('is-loading');
}

function showLogin(text = '') {
    stopReading();
    currentUser = null;
    summary = null;
    media = [];
    accounts = [];
    jobs = [];
    dashboardData = null;
    events = [];
    taskDefinitions = [];
    taskRuns = [];
    selectedTaskId = 0;
    editingTask = null;
    securityFilters = {};
    clearCatalogUI();
    clearIntegrationUI();
    clearModuleUI();
    clearWorkspaceUI();
    for (const id of ['summary','user-list','media-list','catalog-overview','recent-jobs',
        'event-list','task-list','task-detail','node-list','node-live','overview-live','overview-hot',
        'overview-kpis','overview-nodes','overview-issues','dashboard-chart','report-chart','report-hot','report-clients',
        'event-details','health-chips']) {
        byId(id).replaceChildren();
    }
    byId('account-name').textContent = '';
    byId('server-label').textContent = '';
    for (const id of ['local-storage-caption','live-caption','trend-caption','updated-at','confirm-description','confirm-title','confirm-error','task-config-error']) byId(id).textContent = '';
    byId('event-filter-form').reset();
    byId('task-config-form').reset();
    byId('password').value = '';
    byId('workspace').hidden = true;
    byId('login').hidden = false;
    byId('login-message').textContent = text;
    byId('confirm-dialog').close();
    byId('task-config-dialog').close();
    byId('event-dialog').close();
    byId('jump-dialog').close();
    action = null;
    setMenu(false);
}

function setMenu(open) {
    byId('sidebar').classList.toggle('open', open);
    byId('sidebar').inert = mobileNavigation.matches && !open;
    byId('sidebar-shade').hidden = !open;
    byId('menu-toggle').setAttribute('aria-expanded', String(open));
}

function setPage() {
    const previousPage = page;
    const [requested, query = ''] = location.hash.slice(1).split('?');
    const route = new URLSearchParams(query);
    page = Object.keys(adminPageRoutes).find(key=>adminPageRoutes[key]===requested) ||
        (Object.hasOwn(pages, requested) ? requested : 'overview');
    if(previousPage==='nodes'&&page!=='nodes'&&typeof clearNodesWorkbench==='function')clearNodesWorkbench();
    syncSettingsPanels();
    if((previousPage==='access'&&page!=='access')||(previousPage==='settings'&&page!=='settings'))leaveStorageAccess();
    if(previousPage==='settings'&&page!=='settings')clearSettingsDrafts();
    if(previousPage!==page)leaveModulePage();
    if (page !== previousPage) {byId('content').scrollTop=0;byId('summary').replaceChildren();}
    focusLive = page === 'nodes' && route.get('live') === '1';
    const [title, description] = pages[page];
    byId('page-title').textContent = title;
    byId('breadcrumb-title').textContent = title;
    byId('breadcrumb-section').textContent = workspaceGroup(page);
    byId('page-description').textContent = description;
    document.title = title + ' · Panelio';
    document.querySelectorAll('a[data-page]').forEach(link => {
        if (link.dataset.page === (page === 'drive' ? 'access' : page)) link.setAttribute('aria-current', 'page');
        else link.removeAttribute('aria-current');
    });
    const activeGroup = document.querySelector('nav a[aria-current="page"]')?.parentElement;
    if (activeGroup) {
        activeGroup.hidden = false;
        document.querySelector('[aria-controls="' + activeGroup.id + '"]')?.setAttribute('aria-expanded','true');
    }
    Object.keys(pages).forEach(name => { byId(name + '-section').hidden = name !== page; });
    if(page==='settings')syncSettingsPanels();
    byId('summary').hidden = ['overview','tasks','drive'].includes(page);
    byId('scan').hidden = !['overview','media'].includes(page);
    if (page === 'security') {
        auditView = route.get('tab') === 'audit';
        byId('event-kind').value = ['login','stream'].includes(route.get('kind')) ? route.get('kind') : '';
        byId('event-outcome').value = ['success','failure'].includes(route.get('outcome')) ? route.get('outcome') : '';
        byId('event-user').value = /^\d+$/.test(route.get('user_id') || '') ? route.get('user_id') : '';
        byId('event-line').value = route.get('line_key') || '';
        byId('audit-action').value = route.get('action') || '';
        securityFilters = {kind:byId('event-kind').value,outcome:byId('event-outcome').value,
            user_id:byId('event-user').value,line_key:byId('event-line').value,action:byId('audit-action').value};
        byId('event-filter-form').hidden = auditView;
        byId('audit-filter-bar').hidden = !auditView;
        byId('http-events-tab').setAttribute('aria-pressed',String(!auditView));
        byId('audit-events-tab').setAttribute('aria-pressed',String(auditView));
        byId('event-heading').textContent = auditView ? '管理员操作记录' : '登录与媒体访问记录';
        offsets.events = 0;
    }
    if (page === 'tasks' && /^\d+$/.test(route.get('task') || '')) selectedTaskId = Number(route.get('task'));
    if(page==='storage') {byId('storage-kind').value=['organized_upload','drive_download','qb_upload'].includes(route.get('kind'))?route.get('kind'):'';storageOffset=0;}
    prepareWorkspacePage(previousPage,route);
    if(typeof prepareAdminShell==='function')prepareAdminShell(previousPage,route);
    if(page==='drive')prepareDriveBrowser(route);
    taskFailureHistory = page === 'tasks' && route.get('status') === 'failed';
    setMenu(false);
    if (currentUser) loadPage();
}

function summaryCard([label, value, hint, symbol, href]) {
    const card = element(href ? 'a' : 'article', 'summary-card');
    if (href) card.href = href;
    const title = element('div', 'summary-label');
    const symbolBox = element('span', 'summary-icon');
    symbolBox.append(icon(symbol));
    title.append(symbolBox, element('span', '', label));
    card.append(title, element('strong', 'summary-value', value), element('p', 'muted', hint));
    return card;
}

function renderSummary() {
    const onlineNodes = dashboardData.nodes.filter(node => node.online).length;
    const definitions = {
        media: [
            ['媒体文件', summary.item_count.toLocaleString('zh-CN'), '当前可用文件', 'media'],
            ['原始文件总量', formatBytes(summary.source_size_bytes), '按文件实际大小汇总', 'disk'],
            ['扫描队列', summary.pending_scans, '等待或扫描中的目录任务', 'tasks', '#tasks'],
            ['媒体请求', summary.stream_requests, '当前统计周期内的成功读取', 'chart', '#reports']
        ],
        users: [
            ['正在传输', summary.online_users, summary.live_streams + ' 路文件传输', 'users', '#nodes?live=1'],
            ['启用 / 停用', summary.enabled_users + ' / ' + summary.disabled_users, '按账号开关统计', 'shield'],
            ['30 天发送流量', formatBytes(summary.sent_bytes), '受控服务的响应体字节', 'chart', '#reports'],
            ['临期 / 过期', summary.expiring_users + ' / ' + summary.expired_users, '14 天内到期 / 已到期', 'clock']
        ],
        reports: [
            ['播放请求', summary.stream_requests, '成功返回媒体内容的请求', 'chart'],
            ['发送流量', formatBytes(summary.sent_bytes), '所选统计周期', 'disk'],
            ['当前传输', summary.live_streams, summary.online_users + ' 位用户正在读取', 'media', '#nodes?live=1'],
            ['客户端类型', dashboardData.clients.length, '本周期有媒体读取的客户端', 'users']
        ],
        nodes: [
            ['在线节点', onlineNodes + ' / ' + dashboardData.nodes.length, '35 秒内收到心跳', 'node'],
            ['当前传输', summary.live_streams, '持续更新传输状态', 'media'],
            ['发送流量', formatBytes(summary.sent_bytes), '本周期受控服务用量', 'chart', '#reports'],
            ['播放请求', summary.stream_requests, '按成功读取累计', 'tasks', '#security?kind=stream']
        ],
        security: [
            ['登录成功', summary.login_success, '最近 24 小时', 'shield'],
            ['登录失败', summary.login_failure, '最近 24 小时，含被拒绝请求', 'users', '#security?kind=login&outcome=failure'],
            ['节点线路', new Set(dashboardData.nodes.map(node => node.line_key)).size, '由服务端实例确定', 'node', '#nodes'],
            ['任务异常', summary.failed_tasks, '最近 24 小时最终失败', 'tasks', '#tasks?status=failed']
        ]
    };
    byId('summary').replaceChildren(...(definitions[page] || []).map(summaryCard));
    byId('server-label').textContent = '服务器 #' + dashboardData.server_id;
    byId('updated-at').textContent = '更新于 ' + new Date(dashboardData.updated_at).toLocaleTimeString('zh-CN', { hour12: false });
    byId('scan').disabled = scanSubmitting || summary.pending_scans > 0;
    byId('scan').classList.toggle('is-loading', scanSubmitting || summary.pending_scans > 0);
    byId('scan').lastChild.textContent = summary.pending_scans ? '扫描已排队' : '扫描媒体库';
}

function renderMedia() {
    byId('media-count').textContent = media.length + ' 个文件';
    byId('media-list').replaceChildren(...media.map(item => {
        const tile = element('article', 'media-tile');
        tile.append(icon('media'), element('h3', '', item.title), element('p', '', formatBytes(item.size_bytes)));
        return tile;
    }));
    if (!media.length) byId('media-list').append(element('p', 'empty', '暂无匹配的媒体文件'));
    byId('media-page').textContent = '第 ' + (offsets.media / pageSize + 1) + ' 页';
    byId('media-prev').disabled = offsets.media === 0;
    byId('media-next').disabled = media.length < pageSize;
}

function emptyTable(id, columns, text) {
    const row = element('tr');
    const cell = element('td', 'empty', text);
    cell.colSpan = columns;
    row.append(cell);
    byId(id).append(row);
}

async function loadPage() {
    stopReading();
    if (document.hidden || !currentUser) return;
    controller = new AbortController();
    const version = loadingVersion;
    const options = { signal: controller.signal };
    const surface=configurationSurface();
    byId('refresh').disabled = true;
    byId('refresh').classList.add('is-loading');
    byId('content').setAttribute('aria-busy', 'true');
    try {
        let dataURL = null;
        if (page === 'media'&&catalogFolder.source&&libraryDirectoryView) dataURL = mediaCatalogURL();
        if (page === 'scraping') dataURL = '/api/v1/admin/catalog/jobs?' + scrapeJobQuery();
        if (page === 'strm') dataURL = '/api/v1/admin/strm/exports?limit=' + pageSize + '&offset=' + strmOffset;
        if (page === 'storage') dataURL = '/api/v1/admin/storage/jobs?' + new URLSearchParams({limit:pageSize,offset:storageOffset,kind:byId('storage-kind').value,status:byId('storage-status').value});
        if (page === 'users') dataURL = workspaceUserURL();
        if (page === 'overview') dataURL = '/api/v1/admin/task-runs?limit=8&hide_routine=' + !showRoutine;
        if (page === 'tasks') dataURL = '/api/v1/admin/tasks';
        if (page === 'security') dataURL = auditView ?
            '/api/v1/admin/audit?' + new URLSearchParams({limit:pageSize,offset:offsets.events,action:securityFilters.action}) :
            '/api/v1/admin/events?' + new URLSearchParams({limit:pageSize,offset:offsets.events,kind:securityFilters.kind,outcome:securityFilters.outcome,user_id:securityFilters.user_id,line_key:securityFilters.line_key});
        const results = await Promise.all([
            request('/api/v1/admin/dashboard?range=' + (page === 'users' ? '30d' : rangeName), options),
            dataURL ? request(dataURL,options) : Promise.resolve(null),
            ['media','scraping','strm','overview','organization'].includes(page) ? request('/api/v1/admin/libraries',options) : Promise.resolve(null),
            ['media','scraping','strm'].includes(page) ? request('/api/v1/admin/catalog/summary',options) : Promise.resolve(null),
            ['storage','integrations'].includes(page) ? request('/api/v1/admin/integrations',options) : Promise.resolve(null),
            page === 'storage' ? request('/api/v1/admin/storage/jobs/summary',options) : Promise.resolve(null),
            ['access','settings','telegram','drive'].includes(page) ? request('/api/v1/admin/storage/access',options) : Promise.resolve(null),
            modulePageURL(surface) ? request(modulePageURL(surface),options) : Promise.resolve(null),
            surface==='nodes'?request('/api/v1/admin/entries',options):Promise.resolve(null),
            page==='settings'&&surface!=='settings'?request('/api/v1/admin/settings/system',options):Promise.resolve(null),
            page==='media'&&libraryDirectoryView?request(mediaBrowserURL(),options):Promise.resolve(null),
            ['access','storage'].includes(page)?request('/api/v1/admin/storage/upload',options):Promise.resolve(null),
            page==='reports'?request('/api/v1/admin/reports?'+playbackReportParams(),options):Promise.resolve(null),
            page==='media'&&byId('media-library').value&&typeof libraryWorksURL==='function'?request(libraryWorksURL(),options):Promise.resolve(null)
        ]);
        if (version !== loadingVersion) return;
        let selectedRuns = null;
        let nextSelected = selectedTaskId;
        if (page === 'tasks') {
            const definitions = results[1].tasks;
            if (!nextSelected && definitions.length) nextSelected = definitions[0].id;
            if (taskFailureHistory) {
                selectedRuns = await request('/api/v1/admin/task-runs?status=failed&limit=30',options);
            } else if (definitions.some(task => task.id === nextSelected)) {
                selectedRuns = await request('/api/v1/admin/tasks/' + nextSelected + '/runs?limit=20',options);
            }
            if (version !== loadingVersion) return;
        }
        dashboardData = results[0];
        document.querySelector('.brand strong').textContent=dashboardData.brand||'Panelio';
        summary = dashboardData.counters;
        if(page!=='settings'&&!(['telegram','control'].includes(page)&&(moduleDirty||moduleBusy)))renderSummary();
        if (results[2]) catalogData = results[2];
        if(results[11])renderUploadService(results[11]);
        if (page === 'media') { catalogFolderData=results[10];media = results[1]?.items||[];catalogMediaTotal=results[1]?.total??media.length;if(typeof libraryWorksData!=='undefined')libraryWorksData=results[13]; renderCatalogMedia(results[3]); }
        if (page === 'scraping') { await renderCatalogJobs(results[1],results[3]);if(version!==loadingVersion)return; }
        if (page === 'strm') renderSTRM(results[1],results[3]);
        if (page === 'storage') renderStorageJobs(results[1],results[4],results[5]);
        if (page === 'integrations') renderIntegrationPage(results[4]);
        if (surface === 'access') renderStorageAccess(results[6]);
        if (page === 'drive') {await loadDriveBrowser(results[6],options,version);if(version!==loadingVersion)return;}
        if (['organization','subtitles','control','telegram','settings','logs','files','shares'].includes(surface)) renderModulePage(results[7],results[6],surface);
        if(page==='settings')renderSettingsCards((surface==='settings'?results[7]:results[9]).data,results[6]);
        if (page === 'users') { accounts = results[1].users; renderWorkspaceUsers(results[1]); }
        if (page === 'overview') { jobs = results[1].runs; renderOverview(); renderLibraryOverview(); }
        if (page === 'reports') renderPlaybackReports(results[12]);
        if (surface === 'nodes') renderWorkspaceNodes(results[8]);
        renderWorkspaceExtensions();
        if (page === 'security') { events = results[1].events; renderEvents(); }
        if (page === 'tasks') {
            taskDefinitions = results[1].tasks;
            selectedTaskId = nextSelected;
            taskRuns = selectedRuns?.runs || [];
            renderTasks();
        }
        if(typeof renderSidebarParity==='function')renderSidebarParity();
        if(typeof renderAdminShell==='function')renderAdminShell();
        notify('');
    } catch (error) {
        if (error.name === 'AbortError' || version !== loadingVersion) return;
        if (error.status === 401 || error.status === 403) showLogin(error.message);
        else notify(error.message + (summary ? '。当前内容尚未更新。' : ''));
    } finally {
        if (version === loadingVersion) {
            byId('refresh').disabled = false;
            byId('refresh').classList.remove('is-loading');
            byId('content').setAttribute('aria-busy', 'false');
            if (currentUser && !document.hidden && (page!=='scraping'||scrapeView.auto>0) &&
                (page!=='logs'||typeof adminShellState==='undefined'||!adminShellState.logPaused)) polling = setTimeout(loadPage, page==='scraping'?scrapeView.auto*1000:['tasks','storage'].includes(page) || summary?.pending_scans || summary?.live_streams ? 3000 : 30000);
        }
    }
}

function confirmAccount(account) {
    const disabled = !account.disabled;
    byId('confirm-title').textContent = disabled ? '停用账号' : '启用账号';
    byId('confirm-description').textContent = disabled ?
        '停用“' + account.username + '”后，将撤销该账号的登录会话，后续请求会被拒绝。' :
        '启用“' + account.username + '”后，该账号可在有效期内重新登录。';
    byId('confirm-error').textContent = '';
    action = () => request('/api/v1/admin/users/' + account.id, {
        method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ disabled })
    });
    byId('confirm-dialog').showModal();
}

byId('confirm-form').addEventListener('submit', async event => {
    event.preventDefault();
    if (!action) return;
    byId('confirm-submit').disabled = true;
    try {
        await action();
        byId('confirm-dialog').close();
        action = null;
        await loadPage();
    } catch (error) { byId('confirm-error').textContent = error.message; }
    finally { byId('confirm-submit').disabled = false; }
});
for (const id of ['cancel-confirm', 'close-confirm']) byId(id).addEventListener('click', () => byId('confirm-dialog').close());

byId('login-form').addEventListener('submit', async event => {
    event.preventDefault();
    const submit = event.currentTarget.querySelector('button[type="submit"]');
    submit.disabled = true;
    byId('login-message').textContent = '';
    try {
        const data = await request('/api/v1/auth/login', {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ username: byId('username').value, password: byId('password').value, use_cookie: true })
        });
        byId('password').value = '';
        if (!data.user.is_admin) {
            await request('/api/v1/auth/session', { method: 'DELETE' });
            throw new Error(errorMessages.admin_required);
        }
        currentUser = data.user;
        startNotificationPolling();
        offsets = { media: 0, users: 0, events: 0 };
        byId('account-name').textContent = currentUser.username;
        byId('login').hidden = true;
        byId('workspace').hidden = false;
        setPage();
    } catch (error) { byId('login-message').textContent = error.message; }
    finally { submit.disabled = false; }
});
byId('logout').addEventListener('click', async () => {
    byId('logout').disabled = true;
    try { await request('/api/v1/auth/session', { method: 'DELETE' }); showLogin(); }
    catch (error) { notify(error.message); }
    finally { byId('logout').disabled = false; }
});
byId('scan').addEventListener('click', async () => {
    if (scanSubmitting || !currentUser) return;
    scanSubmitting = true;
    const identity = currentUser;
    byId('scan').disabled = true;
    byId('scan').classList.add('is-loading');
    try {
        const data = await request('/api/v1/admin/tasks');
        if (currentUser !== identity) return;
        const task = data.tasks.find(item => item.key === 'library.scan');
        if (!task) throw new Error('扫描任务尚未初始化');
        await request('/api/v1/admin/tasks/' + task.id + '/run', { method: 'POST' });
        if (currentUser === identity) await loadPage();
    }
    catch (error) { notify(error.message); }
    finally {
        scanSubmitting = false;
        byId('scan').disabled = Boolean(summary?.pending_scans);
        byId('scan').classList.toggle('is-loading',Boolean(summary?.pending_scans));
    }
});
byId('refresh').addEventListener('click', loadPage);
byId('menu-toggle').addEventListener('click', () => setMenu(!byId('sidebar').classList.contains('open')));
byId('sidebar-shade').addEventListener('click', () => setMenu(false));
document.querySelectorAll('button.nav-group').forEach(button => button.addEventListener('click',() => {
    const expanded = button.getAttribute('aria-expanded') !== 'true';
    button.setAttribute('aria-expanded',String(expanded));
    byId(button.getAttribute('aria-controls')).hidden = !expanded;
}));
document.addEventListener('keydown', event => { if (event.key === 'Escape') setMenu(false); });
mobileNavigation.addEventListener('change', () => setMenu(false));
for (const type of ['media', 'events']) {
    for (const direction of ['prev', 'next']) byId(type + '-' + direction).addEventListener('click', () => {
        offsets[type] = Math.max(0, offsets[type] + (direction === 'prev' ? -pageSize : pageSize));
        loadPage();
    });
}
byId('media-search').addEventListener('input', () => {
    clearTimeout(searchDelay);
    stopReading();
    searchDelay = setTimeout(() => { offsets.media = 0; loadPage(); }, 250);
});
window.addEventListener('hashchange', setPage);
document.addEventListener('visibilitychange', () => {
    document.body.classList.toggle('page-hidden',document.hidden);
    if (document.hidden) stopReading(); else loadPage();
});

document.addEventListener('DOMContentLoaded', async () => {
    try {
        const user = await request('/api/v1/me');
        if (!user.is_admin) { showLogin(errorMessages.admin_required); return; }
        currentUser = user;
        startNotificationPolling();
        byId('account-name').textContent = user.username;
        byId('login').hidden = true;
        byId('workspace').hidden = false;
        setPage();
    } catch (error) { showLogin(error.status === 401 ? '' : error.message); }
});
