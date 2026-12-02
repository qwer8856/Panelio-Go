'use strict';

// This layer owns shared navigation and placement. Feature forms keep their
// original nodes and handlers so moving a control cannot detach its behavior.
const adminShellState={page:'',logPaused:false};
const adminShellControls={};
document.body.classList.add('admin-shell');

function setupAdminShell(){
    for(const id of ['parity-settings-state','scrape-refresh-toggle','scrape-refresh','scrape-add'])adminShellControls[id]=byId(id);
    for(const link of document.querySelectorAll('a[data-page]'))link.href=adminPageURL(link.dataset.page);
    document.querySelector('.brand').href=adminPageURL('overview');
    const account=document.querySelector('.account'),button=element('button','admin-account-button');
    button.type='button';button.id='admin-account-button';button.setAttribute('aria-label','打开账号菜单');
    button.setAttribute('aria-expanded','false');button.setAttribute('aria-controls','admin-account-menu');
    button.append(account.querySelector('.account-avatar'),byId('account-name'),element('span','admin-account-chevron','⌄'));
    const menu=element('div','admin-account-menu');menu.id='admin-account-menu';menu.hidden=true;
    for(const [key,label]of [['portal','用户门户'],['settings','系统配置']]){const link=element('a','',label);link.href=adminPageURL(key);menu.append(link);}
    menu.append(byId('logout'));account.replaceChildren(button,menu);
    button.addEventListener('click',()=>setAdminAccountMenu(menu.hidden));
    document.addEventListener('click',event=>{if(!account.contains(event.target))setAdminAccountMenu(false);});
    document.addEventListener('keydown',event=>{if(event.key==='Escape')setAdminAccountMenu(false);});
    menu.addEventListener('click',()=>setAdminAccountMenu(false));

    const identity=document.querySelector('.page-heading>div:first-child'),copy=element('div');
    copy.append(...identity.childNodes);identity.classList.add('admin-page-identity');
    const mark=icon('grid');mark.classList.add('admin-page-symbol');mark.id='admin-page-symbol';identity.append(mark,copy);

    const settingsSearch=byId('parity-settings-search').closest('label');settingsSearch.className='admin-settings-search';
    settingsSearch.querySelector('input').placeholder='搜索配置（名称 / 地址）';
    settingsRail.prepend(settingsSearch);settingsRail.querySelector('h3').textContent='核心配置';
    const settingsNames={system:['常用设置','品牌、公开地址与日志保留期','settings'],tmdb:['媒体与刮削','元数据来源、分类与并发','media'],telegram:['集成与高级','Telegram Bot 与通知','send']};
    for(const choice of settingsRail.querySelectorAll('[data-settings-category]')){
        const [title,description,glyph]=settingsNames[choice.dataset.settingsCategory];
        choice.querySelector('span').textContent=title;choice.querySelector('small').textContent=description;
        const image=icon(glyph);image.classList.add('admin-settings-icon');choice.prepend(image);
    }
    byId('parity-settings-state').classList.add('admin-settings-state');

    const heroLinks=document.querySelector('#overview-section .hero-heading .inline-actions');
    for(const [key,title,glyph]of [['shares','分享转存','share'],['storage','存储任务','tasks']]){
        const link=element('a','button small',title);link.href=adminPageURL(key);link.prepend(icon(glyph));heroLinks.append(link);
    }
    const dashboardChartFooter=byId('dashboard-chart').closest('article').querySelector('.chart-footer a');
    byId('trend-tabs').after(dashboardChartFooter);

    setupAdminLogLayout();
}

function setAdminAccountMenu(open){byId('admin-account-menu').hidden=!open;byId('admin-account-button').setAttribute('aria-expanded',String(open));}

function setupAdminLogLayout(){
    const section=byId('logs-section'),rail=section.querySelector('.parity-log-rail'),tabs=element('div','workspace-tabs');
    tabs.setAttribute('role','tablist');tabs.setAttribute('aria-label','系统日志服务');
    for(const choice of [...rail.querySelectorAll('[data-log-component]')]){
        choice.className='';choice.setAttribute('role','tab');tabs.append(choice);
    }
    rail.replaceChildren(element('h3','','运行事件'),element('p','','当前服务的结构化日志'));
    const stream=element('div','parity-rail-selected','数据库事件流');rail.append(stream);
    section.prepend(tabs);
    const pause=workspaceButton('暂停刷新','',()=>{
        adminShellState.logPaused=!adminShellState.logPaused;
        pause.textContent=adminShellState.logPaused?'继续刷新':'暂停刷新';
        pause.setAttribute('aria-pressed',String(adminShellState.logPaused));
        if(adminShellState.logPaused){clearTimeout(polling);polling=null;}else loadPage();
    },'button small');pause.id='admin-log-pause';pause.setAttribute('aria-pressed','false');
    section.querySelector('.parity-log-tools').prepend(pause);
}

function prepareAdminShell(previous,route){
    setAdminAccountMenu(false);
    const mark=byId('admin-page-symbol');mark.replaceChildren(icon(workspaceIcons[page]||'settings').firstElementChild);
    mark.toggleAttribute('hidden',page==='overview');
    byId('scan').hidden=page!=='media';
    if(page==='settings'&&route.has('group')){
        const category={general:'system',media:'tmdb',integrations:'telegram'}[route.get('group')];
        if(category&&category!==settingsCategory)selectSettingsCategory(category);
    }
    if(previous!==page){
        adminShellState.logPaused=false;
        byId('admin-log-pause').textContent='暂停刷新';byId('admin-log-pause').setAttribute('aria-pressed','false');
    }
    const actions=byId('workspace-page-actions');
    if(page==='access')actions.append(workspaceButton('添加云盘','plus',()=>storagePicker.showModal(),'button primary'));
    if(typeof prepareLibraryPage==='function')prepareLibraryPage(previous);
    if(page==='tasks')actions.append(workspaceButton('全局流水','tasks',openParityTaskRuns));
    if(page==='settings')actions.append(adminShellControls['parity-settings-state']);
    if(page==='scraping'){
        byId('refresh').hidden=true;byId('updated-at').hidden=true;
        actions.append(adminShellControls['scrape-refresh-toggle'],adminShellControls['scrape-refresh'],adminShellControls['scrape-add']);
    }
    if(page==='reports')actions.append(workspaceButton('导出 CSV','file',exportAdminReport));
    if(page==='organization'){
        const link=element('a','button','字幕中心');link.href=adminPageURL('subtitles');actions.append(link);
    }
    if(previous==='scraping'&&page!=='scraping')byId('scrape-heading-actions').append(adminShellControls['scrape-refresh-toggle'],adminShellControls['scrape-refresh'],adminShellControls['scrape-add']);
    // These sections already contain their own scoped counts. Avoid an unrelated
    // global metric row above the workbench.
    if(['settings','files','subtitles','security','control'].includes(page))byId('summary').hidden=true;
    adminShellState.page=page;
}

function renderAdminShell(){
    if(['settings','files','subtitles','security','control'].includes(page))byId('summary').hidden=true;
    if(page==='settings')byId('parity-settings-state').textContent=moduleBusy?'正在保存…':moduleDirty?'有未保存修改':'所有修改已保存';
    if(page==='logs'){
        for(const choice of byId('logs-section').querySelectorAll('[data-log-component]'))choice.setAttribute('aria-selected',String(choice.dataset.logComponent===(byId('logs-filter').elements.component.value||'')));
        if(adminShellState.logPaused){clearTimeout(polling);polling=null;}
    }
}

function exportAdminReport(){
    if(!playbackReportData){notify('请等待报表加载完成');return;}
    const escape=value=>{const text=String(value??'');return '"'+(/^[=+\-@\t\r]/.test(text)?"'":'')+text.replaceAll('"','""')+'"';};
    const rows=[['类型','名称','播放次数','活跃用户','设备数','流量字节']];
    const summary=playbackReportData.summary;
    rows.push(['汇总','当前统计范围',summary.plays,summary.active_users,summary.devices,summary.bytes]);
    for(const client of playbackReportData.clients||[])rows.push(['客户端',client.name,client.plays,client.users,client.devices,'']);
    for(const user of playbackReportData.users||[])rows.push(['用户',user.name,user.plays,'','',user.bytes]);
    for(const media of playbackReportData.hot||[])rows.push(['媒体',media.name,media.plays,'','',media.bytes]);
    const text='\uFEFF'+rows.map(row=>row.map(escape).join(',')).join('\r\n');
    const url=URL.createObjectURL(new Blob([text],{type:'text/csv;charset=utf-8'}));
    const link=element('a');link.href=url;link.download='panelio-reports-'+new Date().toISOString().slice(0,10)+'.csv';link.click();setTimeout(()=>URL.revokeObjectURL(url),1000);
}

function clearAdminShell(){adminShellState.logPaused=false;setAdminAccountMenu(false);}

setupAdminShell();
