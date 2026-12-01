'use strict';

function lineName(value) {
    return value === 'builtin' ? '内置线路' : value || '—';
}

function jobBadge(job) {
    const state=job.status||'idle';
    const labels={queued:'排队',running:'执行中',completed:'已完成',failed:'失败',skipped:'已跳过',paused:'已暂停',cancelled:'已取消',idle:'待运行',never:'未运行'};
    const badge=element('span','badge '+({completed:'success',failed:'danger',running:'blue'}[state]||''),labels[state]||state);
    if(state==='running'){badge.prepend(icon('refresh'));badge.classList.add('is-loading');}
    return badge;
}

function rangeLabel() {
    return { '24h':'近 24 小时', '7d':'近 7 天', '30d':'近 30 天' }[rangeName];
}

function linkedRow(title, detail, href, badge) {
    const row = element(href ? 'a' : 'div','media-row');
    if (href) row.href = href;
    const copy = element('div','row-copy');
    copy.append(element('strong','',title),element('p','',detail));
    row.append(copy);
    if (badge) row.append(badge);
    return row;
}

function renderOverview() {
    const online = dashboardData.nodes.filter(node => node.online).length;
    const health = element('a','health-chip', '媒体节点在线 · ' + online + ' / ' + dashboardData.nodes.length);
    health.classList.toggle('heartbeat',online > 0);
    health.classList.toggle('attention',online === 0);
    health.href = '#nodes';
    const security = element('a','health-chip' + (summary.login_failure ? ' attention' : ''),summary.login_failure ? summary.login_failure + ' 次登录失败待核对' : '最近 24h 未出现登录失败');
    security.href = '#security?kind=login&outcome=failure';
    byId('health-chips').replaceChildren(health, security);
    byId('live-caption').textContent = '当前 ' + summary.live_streams + ' 路文件传输 · ' + summary.online_users + ' 位用户';
    byId('overview-kpis').replaceChildren(...[
        ['实时串流 / 传输用户', summary.live_streams, summary.online_users + ' 位用户 · 有效账号 ' + summary.active_users + ' / ' + summary.user_count,'signal','#nodes?live=1'],
        [rangeLabel() + '播放与流量',formatBytes(summary.sent_bytes),summary.stream_requests + ' 次成功媒体请求','chart','#reports'],
        ['媒体库规模',summary.item_count.toLocaleString('zh-CN'), '个媒体文件 · ' + formatBytes(summary.source_size_bytes),'disk','#media'],
        ['安全与调度（24h）',summary.login_failure, '次登录失败 · ' + summary.failed_tasks + ' 次任务异常','shield','#security?kind=login&outcome=failure']
    ].map(summaryCard));
    byId('trend-caption').textContent = rangeLabel() + ' · ' + summary.stream_requests + ' 次媒体请求 · ' + formatBytes(summary.sent_bytes);
    document.querySelectorAll('[data-range]').forEach(button => button.setAttribute('aria-pressed',String(button.dataset.range === rangeName)));
    byId('overview-nodes').replaceChildren(...nodeRows(true));
    byId('overview-live').replaceChildren(...liveRows());
    renderPopularity();
    byId('local-storage-caption').textContent = summary.item_count + ' 个可用文件 · 原始文件 ' + formatBytes(summary.source_size_bytes);
    const issues = [];
    if (summary.login_failure) issues.push(linkedRow('登录失败记录', '最近 24 小时 ' + summary.login_failure + ' 次，请核对来源和结果', '#security?kind=login&outcome=failure',element('span','badge danger','核对')));
    if (summary.failed_tasks) issues.push(linkedRow('任务执行异常',summary.failed_tasks + ' 次最终失败，可查看执行历史','#tasks?status=failed',element('span','badge danger','排查')));
    if (summary.expired_users) issues.push(linkedRow('已到期账号',summary.expired_users + ' 个账号已到期','#users',element('span','badge','查看')));
    if (summary.expiring_users) issues.push(linkedRow('账号即将到期',summary.expiring_users + ' 个账号将在 14 天内到期','#users',element('span','badge blue','查看')));
    if (!issues.length) issues.push(element('p','empty','当前没有待核对事项'));
    byId('overview-issues').replaceChildren(...issues);
    byId('recent-jobs').replaceChildren(...jobs.slice(0,8).map(job => linkedRow(
        job.task_name, dateText(job.finished_at || job.started_at || job.created_at),
        '#tasks?task=' + job.task_id, jobBadge(job))));
    if (!jobs.length) byId('recent-jobs').append(element('p','empty',showRoutine ? '暂无执行记录' : '暂无业务任务记录，巡检已折叠'));
    byId('routine-toggle').textContent = showRoutine ? '收起巡检记录' : '展开巡检记录';
    byId('routine-toggle').setAttribute('aria-pressed',String(showRoutine));
    const library = element('a','library-tile');
    library.href = '#media';
    library.append(icon('disk'),element('strong','','本地媒体目录'),
        element('p','muted',summary.item_count + ' 个文件 · ' + formatBytes(summary.source_size_bytes)),
        element('span','badge success','已连接'));
    byId('catalog-overview').replaceChildren(library);
    renderTrend('dashboard-chart',chartMetric);
}

function nodeRows(compact = false) {
    if (!dashboardData.nodes.length) return [element('p','empty','等待媒体节点心跳')];
    const online = dashboardData.nodes.filter(node => node.online);
    const visible = compact ? (online.length ? online : dashboardData.nodes).slice(0,3) : dashboardData.nodes;
    const rows = visible.map(node => {
        const row = element('div','node-usage-row');
        const title = element('div','node-usage-title');
        title.append(element('strong','',node.name),element('span','badge ' + (node.online ? 'success' : 'danger'),node.online ? '在线' : '离线'));
        const meter = element('progress','usage-meter');
        meter.max = Math.max(1,summary.sent_bytes);
        meter.value = node.sent_bytes;
        const detail = element('div','node-usage-detail');
        detail.append(element('span','',lineName(node.line_key) + ' · ' + node.requests + ' 请求'),
            element('span','',formatBytes(node.sent_bytes)));
        row.append(title,meter,detail);
        return row;
    });
    if (compact && visible.length < dashboardData.nodes.length) {
        const link = element('a','node-history-link','另 ' + (dashboardData.nodes.length-visible.length) + ' 个实例 · 查看全部');
        link.href = '#nodes';
        rows.push(link);
    }
    return rows;
}

function liveRows() {
    if (!dashboardData.live.length) return [element('p','empty','当前没有正在传输的会话')];
    return dashboardData.live.map(stream => {
        const row = linkedRow(stream.title,
        stream.username + ' · ' + (stream.client || '未知客户端') + ' · ' + lineName(stream.line_key),
        '#security?kind=stream',element('span','badge blue',formatBytes(stream.sent_bytes)));
        row.prepend(icon('signal'));
        return row;
    });
}

function renderPopularity() {
    byId('overview-hot').replaceChildren(...popularityRows(dashboardData[popularityView]));
    document.querySelectorAll('[data-popularity]').forEach(button => button.setAttribute('aria-pressed',String(button.dataset.popularity === popularityView)));
}

function popularityRows(items) {
    if (!items.length) return [element('p','empty','当前周期暂无媒体读取记录')];
    return items.map((item,index) => {
        const row = linkedRow(item.name || '未知客户端',item.requests + ' 次请求 · ' + item.users + ' 位用户',
            '#reports',element('span','muted',formatBytes(item.sent_bytes)));
        row.prepend(element('span','rank-badge',index+1));
        return row;
    });
}

function svgNode(name, attributes = {}, text) {
    const node = document.createElementNS('http://www.w3.org/2000/svg',name);
    Object.entries(attributes).forEach(([key,value]) => node.setAttribute(key,String(value)));
    if (text !== undefined) node.textContent = String(text);
    return node;
}

function renderTrend(target, metric) {
    const points = dashboardData.trend;
    const values = points.map(point => point[metric]);
    const maximum = metric === 'bytes' ? Math.max(4,...values) : Math.max(4,Math.ceil(Math.max(0,...values)/4)*4);
    const svg = svgNode('svg',{viewBox:'0 0 900 260',role:'img','aria-label':rangeLabel() + ({requests:'播放请求',bytes:'发送流量',users:'活跃用户'})[metric] + '趋势'});
    for (let index=0; index<5; index++) {
        const y = 215-index*45;
        svg.append(svgNode('line',{x1:65,x2:875,y1:y,y2:y,class:'chart-grid-line'}));
        const value = maximum*index/4;
        svg.append(svgNode('text',{x:54,y:y+4,'text-anchor':'end',class:'chart-axis'},metric === 'bytes' ? formatBytes(value) : Math.round(value)));
    }
    const coordinates = values.map((value,index) => [65+index*810/Math.max(1,values.length-1),215-value/maximum*180]);
    const path = coordinates.map(([x,y],index) => (index ? 'L' : 'M') + x + ',' + y).join(' ');
    svg.append(svgNode('path',{d:path + ' L875,215 L65,215 Z',class:'chart-area'}));
    const completedPath = coordinates.slice(0,-1).map(([x,y],index) => (index ? 'L' : 'M') + x + ',' + y).join(' ');
    svg.append(svgNode('path',{d:completedPath,class:'chart-line'}));
    if (coordinates.length>1) {
        const [start,end] = coordinates.slice(-2);
        svg.append(svgNode('path',{d:'M' + start.join(',') + ' L' + end.join(','),class:'chart-line chart-current-line'}));
    }
    coordinates.forEach(([x,y],index) => {
        const current = index === points.length-1;
        const circle = svgNode('circle',{cx:x,cy:y,r:current ? 4 : 3,class:'chart-dot' + (current ? ' chart-current-dot' : '')});
        circle.append(svgNode('title',{},dateText(points[index].at) + (current ? ' · 当前周期进行中' : '') + ' · ' + (metric === 'bytes' ? formatBytes(values[index]) : values[index])));
        svg.append(circle);
    });
    const labelEvery = Math.max(1,Math.ceil(points.length/7));
    points.forEach((point,index) => {
        if (index%labelEvery && index !== points.length-1) return;
        const date = new Date(point.at);
        const label = rangeName === '24h' ? date.toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit',hour12:false}) : date.toLocaleDateString('zh-CN',{month:'2-digit',day:'2-digit'});
        svg.append(svgNode('text',{x:coordinates[index][0],y:245,'text-anchor':'middle',class:'chart-axis'},label));
    });
    byId(target).replaceChildren(svg);
    if (!values.some(value => value > 0)) byId(target).append(element('p','chart-empty','当前时段暂无媒体请求'));
    document.querySelectorAll('[data-metric]').forEach(button => button.setAttribute('aria-pressed',String(button.dataset.metric === chartMetric)));
}

function renderReports() {
    byId('report-range').value = rangeName;
    renderTrend('report-chart','bytes');
    byId('report-hot').replaceChildren(...popularityRows(dashboardData.hot));
    byId('report-clients').replaceChildren(...popularityRows(dashboardData.clients));
}

function renderNodes() {
    byId('node-list').replaceChildren(...dashboardData.nodes.map(node => {
        const card = element('article','node-card');
        const title = element('div','node-card-title');
        title.append(icon('node'),element('h2','',node.name),
            element('span','badge ' + (node.online ? 'success' : 'danger'),node.online ? '在线' : '离线'));
        const details = element('dl','node-details');
        for (const [label,value] of [
            ['线路',lineName(node.line_key)],['最近心跳',dateText(node.last_seen_at)],
            ['本周期发送',formatBytes(node.sent_bytes)],['媒体请求',node.requests]
        ]) details.append(element('dt','',label),element('dd','',value));
        card.append(title,element('p','muted','内置媒体节点 · 随服务部署'),details);
        return card;
    }));
    if (!dashboardData.nodes.length) byId('node-list').append(element('p','empty','等待媒体节点注册'));
    byId('node-live').replaceChildren(...liveRows());
    if (focusLive) {
        focusLive = false;
        byId('node-live').closest('.live-card').scrollIntoView({block:'start'});
    }
}

function renderEvents() {
    const columns = auditView ? ['管理员','操作','目标类型','目标 ID','记录 ID','时间',''] : ['用户','事件 / 结果','线路','来源 IP','发送流量','时间',''];
    const header = element('tr');
    header.append(...columns.map(text => element('th','',text)));
    byId('event-columns').replaceChildren(header);
    byId('event-list').replaceChildren(...events.map(event => {
        const row = element('tr');
        if (auditView) {
            const labels = {account_created:'新建用户',account_configured:'修改用户资料',entry_created:'新建接入线路',entry_configured:'修改接入线路',entry_deleted:'移除接入线路',entry_config_viewed:'查看反代配置',account_enabled:'启用账号',account_disabled:'停用账号',scan_requested:'提交扫描',task_configured:'修改调度配置',task_triggered:'手动触发任务',module_configured:'修改模块配置',integration_configured:'修改集成配置',subtitle_created:'关联字幕',subtitle_deleted:'移除字幕',telegram_webhook_registered:'注册 Telegram Webhook'};
            const target = {account_created:'用户',account_configured:'用户',entry_created:'线路',entry_configured:'线路',entry_deleted:'线路',entry_config_viewed:'线路',account_enabled:'用户',account_disabled:'用户',scan_requested:'扫描任务',task_configured:'任务定义',task_triggered:'执行记录',module_configured:'服务器配置',integration_configured:'服务器配置',subtitle_created:'字幕',subtitle_deleted:'字幕',telegram_webhook_registered:'服务器配置'};
            row.append(...[event.actor,labels[event.action] || event.action,target[event.action] || '—',event.target_id,event.id,dateText(event.created_at),''].map((text,index) => {
                const cell = element('td','',text);
                cell.dataset.label = columns[index];
                return cell;
            }));
            return row;
        }
        const status = element('td');
        status.append(element('span','badge ' + (event.status_code < 400 ? 'success' : 'danger'),
            (event.kind === 'login' ? '登录' : '媒体') + ' · ' + event.status_code));
        const actionCell = element('td');
        const button = element('button','button small','详情');
        button.addEventListener('click',() => showEvent(event));
        actionCell.append(button);
        row.append(element('td','',event.username || '未读取账号'),status,
            element('td','',lineName(event.line_key)),element('td','',event.remote_ip || '—'),
            element('td','',formatBytes(event.sent_bytes)),element('td','',dateText(event.created_at)),actionCell);
        [...row.children].forEach((cell,index) => { cell.dataset.label = ['用户','事件 / 结果','线路','来源 IP','流量','时间','操作'][index]; });
        return row;
    }));
    if (!events.length) emptyTable('event-list',7,'暂无符合条件的事件');
    byId('events-page').textContent = '第 ' + (offsets.events/pageSize+1) + ' 页';
    byId('events-prev').disabled = offsets.events === 0;
    byId('events-next').disabled = events.length < pageSize;
}

function showEvent(event) {
    const rows = [
        ['用户',event.username || '未读取账号'],['结果',event.status_code < 400 ? '成功' : '失败'],
        ['状态码',event.status_code],['服务线路',lineName(event.line_key)],
        ['来源 IP',event.remote_ip || '—'],['收到的 Host',event.received_host],
        ['客户端',event.client || '—'],['发送响应体',formatBytes(event.sent_bytes)],
        ['请求耗时',event.duration_ms + ' ms'],['记录时间',dateText(event.created_at)]
    ];
    byId('event-details').replaceChildren(...rows.flatMap(([key,value]) => [element('dt','',key),element('dd','',value)]));
    byId('event-dialog').showModal();
}

function scheduleLabel(task) {
    if (task.mode === 'cron') return task.cron_expression;
    const seconds = task.interval_seconds;
    if (seconds%86400 === 0) return '每 ' + seconds/86400 + ' 天';
    if (seconds%3600 === 0) return '每 ' + seconds/3600 + ' 小时';
    if (seconds%60 === 0) return '每 ' + seconds/60 + ' 分钟';
    return '每 ' + seconds + ' 秒';
}

function runRows(runs) {
    if (!runs.length) return [element('p','empty','暂无执行记录')];
    return runs.map(run => {
        const row = element('div','execution-row');
        const description = ({
            completed: run.result_count === null ? '已完成' : '处理 ' + run.result_count + ' 项',
            execution_failed: '执行失败，请核对服务连接或媒体目录',
            worker_interrupted: '执行进程中断，恢复次数已达上限'
        })[run.result_code] || (run.status === 'queued' ? '等待执行' : '正在执行');
        row.append(jobBadge(run),element('span','badge',run.trigger === 'manual' ? '手动触发' : '定时调度'));
        const copy = element('div','row-copy');
        copy.append(element('strong','',run.task_name),element('p','',description));
        row.append(copy,element('span','muted',dateText(run.finished_at || run.started_at || run.created_at)));
        return row;
    });
}

function renderTasks() {
    const focused = document.activeElement?.getAttribute('data-task-focus');
    renderTaskContent();
    if (focused) {
        const target = [...document.querySelectorAll('[data-task-focus]')].find(item => item.dataset.taskFocus === focused);
        if (target && !target.disabled) target.focus({preventScroll:true});
    }
}

function renderTaskContent() {
    const search = byId('task-search').value.trim().toLowerCase();
    byId('task-count').textContent = taskDefinitions.length;
    byId('task-list').replaceChildren(...taskDefinitions.filter(task =>
        (task.name + task.category + task.description).toLowerCase().includes(search)).map(task => {
        const button = element('button','task-choice' + (task.id === selectedTaskId && !taskFailureHistory ? ' selected' : ''));
        button.dataset.taskFocus = 'choice-' + task.id;
        const header = element('span','task-choice-title');
        header.append(element('strong','',task.name),jobBadge(task));
        button.append(header,element('span','muted',task.category + ' · ' + scheduleLabel(task)),
            element('span','task-choice-footer',task.enabled ? '已启用 · ' + dateText(task.next_run_at) : '定时调度已停用'));
        button.addEventListener('click',() => { location.hash = 'tasks?task=' + task.id; });
        return button;
    }));
    const detail = byId('task-detail');
    if (taskFailureHistory) {
        const card = element('article','card');
        const header = element('div','card-header');
        header.append(element('h2','','异常执行记录'),element('span','muted','最近 30 项最终失败'));
        const body = element('div','card-body');
        body.append(...runRows(taskRuns));
        card.append(header,body);
        detail.replaceChildren(card);
        return;
    }
    const task = taskDefinitions.find(item => item.id === selectedTaskId);
    if (!task) { detail.replaceChildren(element('p','empty','未找到当前任务')); return; }
    const heading = element('article','card task-heading-card');
    const top = element('div','task-heading-row');
    const title = element('div','task-title');
    title.append(element('h2','',task.name),jobBadge(task),element('p','muted',task.description));
    const actions = element('div','inline-actions');
    const configure = element('button','button','调度配置');
    configure.dataset.taskFocus = 'configure';
    configure.prepend(icon('settings'));
    configure.addEventListener('click',() => editTask(task));
    const trigger = element('button','button primary','立即执行');
    trigger.dataset.taskFocus = 'trigger';
    trigger.disabled = ['queued','running'].includes(task.status);
    trigger.addEventListener('click',() => confirmTask(task));
    actions.append(configure,trigger);
    top.append(title,actions);
    const cards = element('div','task-metrics');
    const online = dashboardData.nodes.filter(node => node.online).length;
    for (const [label,value,hint] of [
        ['在线实例',online + ' / ' + dashboardData.nodes.length,'媒体服务节点'],
        ['调度周期',scheduleLabel(task),task.enabled ? '已启用调度' : '已停用调度'],
        ['下次运行',task.enabled ? dateText(task.next_run_at) : '未排期',task.timezone],
        ['最近完成',dateText(task.last_finished_at),({completed:'已完成',execution_failed:'执行失败',worker_interrupted:'执行中断'})[task.last_result_code] || '暂无执行结果']
    ]) {
        const item = element('div','task-metric');
        item.append(element('span','muted',label),element('strong','',value),element('span','muted',hint));
        cards.append(item);
    }
    const tabs = element('div','task-tabs');
    for (const [value,label] of [['overview','任务概览'],['history','执行历史'],['instances','实例状态']]) {
        const button = element('button',taskView === value ? 'selected' : '',label);
        button.dataset.taskFocus = 'tab-' + value;
        button.setAttribute('aria-pressed',String(taskView === value));
        button.addEventListener('click',() => { taskView = value; renderTasks(); });
        tabs.append(button);
    }
    heading.append(top,cards,tabs);
    detail.replaceChildren(heading);
    if (taskView === 'instances') {
        const instances = element('article','card');
        const body = element('div','card-body');
        body.append(...nodeRows());
        instances.append(body);
        detail.append(instances);
        return;
    }
    const history = element('article','card');
    const historyHeader = element('div','card-header');
    historyHeader.append(element('h2','',taskView === 'history' ? '执行历史' : '最近执行记录'),
        element('span','muted',taskView === 'history' ? '最近 20 项' : '最近 8 项'));
    const historyBody = element('div','card-body');
    const selectedRuns = taskView === 'history' ? taskRuns : taskRuns.slice(0,8);
    const marks = element('div','execution-marks');
    selectedRuns.forEach(run => {
        const mark = element('span','execution-mark ' + run.status);
        mark.title = dateText(run.finished_at || run.created_at) + ' · ' + run.status;
        marks.append(mark);
    });
    historyBody.append(marks,...runRows(selectedRuns));
    history.append(historyHeader,historyBody);
    detail.append(history);
    if (taskView === 'overview') {
        const policy = element('article','card');
        const policyHeader = element('div','card-header');
        policyHeader.append(element('h2','','调度规则与策略摘要'));
        const grid = element('dl','policy-grid');
        for (const [label,value] of [
            ['触发方式',task.mode === 'cron' ? 'Cron 定时' : '固定间隔'],['计划周期',scheduleLabel(task)],
            ['时区',task.timezone],['阻塞策略','单任务串行，跳过重复触发'],
            ['错过调度处理','跳过错过的周期'],['超时与重试',task.timeout_seconds + ' 秒 · 重试 ' + (task.max_attempts-1) + ' 次']
        ]) {
            const cell = element('div','policy-cell');
            cell.append(element('dt','',label),element('dd','',value));
            grid.append(cell);
        }
        policy.append(policyHeader,grid);
        detail.append(policy);
    }
}

function confirmTask(task) {
    byId('confirm-title').textContent = '立即执行任务';
    byId('confirm-description').textContent = '执行“' + task.name + '”。任务将进入持久队列，关闭页面后继续执行。';
    byId('confirm-error').textContent = '';
    action = () => request('/api/v1/admin/tasks/' + task.id + '/run',{method:'POST'});
    byId('confirm-dialog').showModal();
}

function editTask(task) {
    editingTask = {...task};
    byId('task-enabled').checked = task.enabled;
    byId('task-mode').value = task.mode;
    byId('task-interval').value = task.interval_seconds;
    byId('task-cron').value = task.cron_expression;
    byId('task-timezone').value = task.timezone;
    byId('task-timeout').value = task.timeout_seconds;
    byId('task-retries').value = task.max_attempts-1;
    byId('task-config-error').textContent = '';
    updateScheduleFields();
    byId('task-config-dialog').showModal();
}

function updateScheduleFields() {
    const cron = byId('task-mode').value === 'cron';
    byId('task-interval-field').hidden = cron;
    byId('task-cron-field').hidden = !cron;
    byId('task-interval').disabled = cron;
    byId('task-cron').disabled = !cron;
    byId('task-cron').required = cron;
}

byId('task-config-form').addEventListener('submit',async event => {
    event.preventDefault();
    if (!editingTask) return;
    byId('save-task-config').disabled = true;
    const mode = byId('task-mode').value;
    const payload = {
        enabled:byId('task-enabled').checked,mode,
        interval_seconds:mode === 'interval' ? Number(byId('task-interval').value) : editingTask.interval_seconds,
        cron_expression:byId('task-cron').value,timezone:byId('task-timezone').value,
        timeout_seconds:Number(byId('task-timeout').value),
        max_attempts:Number(byId('task-retries').value)+1,revision:editingTask.revision
    };
    try {
        await request('/api/v1/admin/tasks/' + editingTask.id,{method:'PATCH',headers:{'Content-Type':'application/json'},body:JSON.stringify(payload)});
        byId('task-config-dialog').close();
        editingTask = null;
        await loadPage();
    } catch (error) { byId('task-config-error').textContent = error.message; }
    finally { byId('save-task-config').disabled = false; }
});
byId('task-mode').addEventListener('change',updateScheduleFields);
for (const id of ['close-task-config','cancel-task-config']) byId(id).addEventListener('click',() => byId('task-config-dialog').close());
byId('close-event').addEventListener('click',() => byId('event-dialog').close());
byId('task-search').addEventListener('input',renderTasks);
document.querySelectorAll('[data-range]').forEach(button => button.addEventListener('click',() => {
    rangeName = button.dataset.range;
    loadPage();
}));
document.querySelectorAll('[data-metric]').forEach(button => button.addEventListener('click',() => {
    chartMetric = button.dataset.metric;
    if (dashboardData) renderTrend('dashboard-chart',chartMetric);
}));
document.querySelectorAll('[data-popularity]').forEach(button => button.addEventListener('click',() => {
    popularityView = button.dataset.popularity;
    if (dashboardData) renderPopularity();
}));
byId('routine-toggle').addEventListener('click',() => { showRoutine = !showRoutine; loadPage(); });
byId('report-range').addEventListener('change',() => { rangeName = byId('report-range').value; loadPage(); });
function applyEventFilters() {
    if (!byId('event-filter-form').reportValidity()) return;
    const params = new URLSearchParams();
    for (const [key,id] of [['kind','event-kind'],['outcome','event-outcome'],['user_id','event-user'],['line_key','event-line']]) {
        if (byId(id).value) params.set(key,byId(id).value);
    }
    const hash = '#security?' + params;
    if (location.hash === hash) loadPage(); else location.hash = hash;
}
for (const id of ['event-kind','event-outcome']) byId(id).addEventListener('change',applyEventFilters);
byId('event-filter-form').addEventListener('submit',event => { event.preventDefault(); applyEventFilters(); });
byId('http-events-tab').addEventListener('click',() => { location.hash = 'security'; });
byId('audit-events-tab').addEventListener('click',() => { location.hash = 'security?tab=audit'; });
byId('audit-action').addEventListener('change',() => {
    location.hash = 'security?' + new URLSearchParams({tab:'audit',action:byId('audit-action').value});
});

function renderJumpResults() {
    renderWorkspaceJump();
}
function openJump() {
    openWorkspaceJump();
}
byId('quick-jump').addEventListener('click',openJump);
byId('close-jump').addEventListener('click',() => byId('jump-dialog').close());
byId('jump-search').addEventListener('input',renderJumpResults);
document.addEventListener('keydown',event => {
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault();
        if (!document.querySelector('dialog[open]')) openJump();
    }
});
