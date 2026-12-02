'use strict';

let libraryRailCollapsed=false,libraryEditorVersion=0,libraryEditorState=null;
mediaWorkspaceTabs.children[0].lastChild.textContent='媒体库内容';
mediaWorkspaceTabs.children[1].lastChild.textContent='来源目录';
Object.assign(errorMessages,{invalid_library_cover:'封面请使用 HTTPS 图片地址，或 2 MiB 以内的 PNG / JPEG 图片。',library_cover_not_found:'媒体库尚未设置封面'});

const libraryEmpty=element('div','library-selection-empty');
libraryEmpty.append(icon('media'),element('strong','','选择左侧媒体库开始管理'),element('p','','创建媒体库，或选择已有媒体库查看内容与来源目录'));
const libraryEmptyActions=element('div','inline-actions');
libraryEmptyActions.append(workspaceButton('新增媒体库','plus',()=>openLibraryForm(null),'button primary'));
libraryEmpty.append(libraryEmptyActions);mediaMain.append(libraryEmpty);

const libraryRailHeader=element('div','library-rail-header'),libraryRailTitle=element('div','library-rail-title');
libraryRailTitle.append(element('strong','','媒体库'));const libraryRailCount=element('span','library-rail-count');libraryRailCount.id='library-rail-count';libraryRailTitle.append(libraryRailCount);
const libraryRailToggle=workspaceIconButton('收起媒体库导航','collapse',()=>{libraryRailCollapsed=!libraryRailCollapsed;applyLibraryRail();});libraryRailToggle.id='library-rail-toggle';
libraryRailHeader.append(libraryRailTitle,libraryRailToggle);librarySidebar.replaceChildren(libraryRailHeader,libraryNavigation);
librarySidebar.setAttribute('aria-label','媒体库导航');
// Keep the legacy directory controls available to their handlers while the
// physical directory navigation now lives inside the selected library.
const libraryLegacy=element('div');libraryLegacy.hidden=true;libraryLegacy.append(folderNavigation);librarySidebar.append(libraryLegacy);
const libraryGlobalMenu=element('details','library-global-menu'),libraryGlobalSummary=element('summary');libraryGlobalSummary.setAttribute('aria-label','全部媒体库任务');libraryGlobalSummary.title='全部媒体库任务';libraryGlobalSummary.append(icon('more'));libraryGlobalMenu.append(libraryGlobalSummary,allScanActions);
mediaLibraryAddButton.textContent='新增媒体库';mediaLibraryAddButton.className='button primary';mediaLibraryAddButton.prepend(icon('plus'));
const libraryVirtualButton=workspaceButton('新增虚拟库','sparkles',null,'button');libraryVirtualButton.disabled=true;libraryVirtualButton.title='当前版本尚未接入虚拟媒体库';

function applyLibraryRail(){
    mediaSection.classList.toggle('library-rail-collapsed',libraryRailCollapsed);
    libraryRailToggle.setAttribute('aria-label',libraryRailCollapsed?'展开媒体库导航':'收起媒体库导航');
    libraryRailToggle.title=libraryRailCollapsed?'展开媒体库导航':'收起媒体库导航';
    libraryRailToggle.setAttribute('aria-expanded',String(!libraryRailCollapsed));
}
function libraryCoverAddress(library){
    if(library.has_cover)return '/api/v1/admin/libraries/'+library.id+'/cover?v='+library.revision;
    return library.cover_url||'';
}
function libraryCoverNode(library,className='library-nav-cover'){
    const cover=element('span',className),address=libraryCoverAddress(library);
    if(address){const img=element('img');img.src=address;img.alt='';img.loading='lazy';img.referrerPolicy='no-referrer';img.addEventListener('error',()=>cover.replaceChildren(icon('media')));cover.append(img);}else cover.append(icon('media'));
    return cover;
}
function chooseMediaLibrary(id){
    byId('media-library').value=String(id);catalogFolder={source:0,directory:''};mediaMountKind='';mediaFolderOffset=0;offsets.media=0;mediaSelectedWork=null;mediaSeason='';byId('media-search').value='';if(typeof libraryWorkOffset!=='undefined')libraryWorkOffset=0;mediaWorkspaceView='sources';if(typeof libraryDirectoryView!=='undefined')libraryDirectoryView=false;loadPage();
}
function renderLibraryRail(){
    libraryRailCount.textContent=catalogData.libraries.length;
    libraryNavigation.replaceChildren(...catalogData.libraries.map(library=>{
        const button=workspaceButton('','',()=>chooseMediaLibrary(library.id),'library-nav-card');button.dataset.libraryId=library.id;button.title=library.name;
        button.setAttribute('aria-current',String(String(library.id)===byId('media-library').value));
        const copy=element('span','library-nav-copy'),line=element('span','library-nav-top');
        line.append(element('strong','',library.name),element('span','library-nav-status'+(library.enabled?' enabled':''),library.enabled?'启用':'停用'));
        copy.append(line,element('small','',({mixed:'混合媒体',movie:'电影',tv:'剧集'})[library.media_type]+' · '+(library.work_count||0)+' 个标题'+(library.kind==='virtual'?' · 虚拟库':'')));
        button.append(libraryCoverNode(library),copy);return button;
    }));
    if(!catalogData.libraries.length)libraryNavigation.append(element('p','library-nav-empty','还没有媒体库'));
    applyLibraryRail();
}
function renderLibrarySelection(){
    const library=selectedMediaLibrary(),unselected=!library;
    mediaMain.classList.toggle('library-no-selection',unselected);libraryEmpty.hidden=!unselected;
    if(unselected){
        for(const node of [mediaWorkspaceHeader,mediaWorkspaceTabs,mediaToolbar,mediaResultsCaption,mediaWorkHero,byId('media-list'),mediaSourcePane,mediaFooter])node.hidden=true;
    }else{
        mediaWorkspaceHeader.hidden=false;mediaWorkspaceTabs.hidden=false;
    }
    return unselected;
}
function prepareLibraryPage(previous){
    if(previous==='media'&&page!=='media')libraryEditor.close();
    if(page!=='media')return;
    byId('scan').hidden=true;byId('updated-at').hidden=true;
    byId('admin-page-symbol').setAttribute('hidden','');
    byId('page-description').textContent='统一管理媒体库、来源目录与媒体文件';
    byId('workspace-page-actions').append(libraryGlobalMenu,libraryVirtualButton,mediaLibraryAddButton);
}
function renderLibrarySources(library){
    const target=byId('library-list'),rows=catalogData.sources.filter(source=>source.library_id===library.id);
    const tableRows=rows.map(source=>{
        const identity=parityIdentity(source.name,source.kind==='google_drive'?'Google Drive':'本地磁盘','folder');
        const path=element('code','library-source-path',source.root_path||'默认云盘根目录');
        const actions=element('div','inline-actions');
        const browse=workspaceButton('浏览目录','folder',()=>{mediaWorkspaceView='content';openMediaSource(source);},'button small');
        const scan=workspaceButton('扫描','scan',()=>catalogMutate('/api/v1/admin/catalog/jobs','POST',{kind:'scan_incremental',source_id:source.id}),'button small');scan.disabled=!library.enabled||!source.enabled;
        actions.append(browse,scan,workspaceButton('编辑','edit',()=>openSourceForm(source),'button small'));
        return [identity,path,element('span','badge'+(source.enabled?' success':''),source.enabled?'启用':'停用'),dateText(source.last_scan_at),actions];
    });
    parityTable(target,['来源目录','目录路径','状态','最近扫描','操作'],tableRows,'尚未绑定来源目录，点击“添加来源”选择网盘或本地文件夹。');
    mediaAddSource.textContent='添加来源';mediaAddSource.prepend(icon('plus'));mediaAddSource.className='button small';
}

const libraryEditor=addWorkspaceDialog('library-edit-dialog','library-edit-dialog',`<form id="library-edit-form"><header class="dialog-header"><div><h2 id="library-edit-title">新增媒体库</h2><p>媒体库聚合已整理的来源目录，并向客户端统一呈现</p></div><button id="library-edit-close" type="button" class="icon-button" aria-label="关闭媒体库弹窗">×</button></header><div class="library-editor-body"><div class="library-editor-shortcuts"><a class="button small" href="#/storage/sources" id="library-open-storage">打开文件管理 ↗</a></div><label class="library-editor-label" for="library-editor-name">媒体库名称</label><div class="library-name-row"><input id="library-editor-name" name="name" placeholder="媒体库名称" maxlength="128" required><label><input id="library-editor-enabled" name="enabled" type="checkbox" checked> 启用</label></div><div class="library-type-row"><span>内容类型</span><div id="library-editor-types" role="group" aria-label="媒体库内容类型"></div></div><section class="library-cover-section"><label class="library-editor-label" for="library-cover-url">封面图片（选填 · 16:9 宽屏）</label><div class="library-cover-row"><div id="library-cover-preview" class="library-cover-preview"></div><div><input id="library-cover-url" type="url" maxlength="2048" placeholder="封面图 HTTPS URL（选填）"><div class="library-cover-actions"><button id="library-cover-upload" type="button" class="button small">上传本地图片</button><button id="library-cover-clear" type="button" class="text-button">清除</button><span>PNG / JPEG · 最大 2 MiB</span></div><input id="library-cover-file" type="file" accept="image/png,image/jpeg" hidden></div></div></section><section class="library-editor-sources"><div class="library-sources-heading"><div><strong>来源目录</strong><p>可绑定多个网盘或本地目录，保留原有作品文件夹层级</p></div><button id="library-source-add" type="button" class="button small">＋ 添加来源</button></div><div id="library-editor-sources"></div></section><p id="library-edit-error" class="error-message" role="alert"></p></div><footer class="dialog-footer"><button id="library-edit-cancel" type="button" class="button">取消</button><button id="library-edit-save" type="submit" class="button primary">创建媒体库</button></footer></form>`);
libraryEditor.setAttribute('aria-labelledby','library-edit-title');
for(const [kind,title]of [['mixed','不限'],['movie','电影'],['tv','剧集']]){
    const button=workspaceButton(title,'',()=>{if(!libraryEditorState)return;libraryEditorState.mediaType=kind;renderLibraryType();},'library-type-pill');button.dataset.libraryType=kind;byId('library-editor-types').append(button);
}
function renderLibraryType(){for(const button of byId('library-editor-types').children)button.setAttribute('aria-pressed',String(button.dataset.libraryType===libraryEditorState?.mediaType));}
function renderLibraryCover(){
    const state=libraryEditorState,preview=byId('library-cover-preview');preview.replaceChildren();
    let address=state?.coverData||(!state?.coverDirty?libraryCoverAddress(state?.item||{}):byId('library-cover-url').value.trim());
    if(address&&!address.startsWith('data:')&&!address.startsWith('/api/')){try{const parsed=new URL(address);if(parsed.protocol!=='https:'||parsed.username||parsed.password)address='';}catch{address='';}}
    if(address){const img=element('img');img.src=address;img.alt='封面预览';img.referrerPolicy='no-referrer';img.addEventListener('error',()=>preview.replaceChildren(icon('media')));preview.append(img);}else preview.append(icon('media'));
}
function closeLibraryEditor(){if(libraryEditorState?.busy)return;libraryEditor.close();}
libraryEditor.addEventListener('close',()=>{libraryEditorVersion++;libraryEditorState=null;byId('library-edit-form').reset();byId('library-cover-preview').replaceChildren();byId('library-editor-sources').replaceChildren();byId('library-edit-error').textContent='';});
libraryEditor.addEventListener('cancel',event=>{if(libraryEditorState?.busy)event.preventDefault();});
for(const id of ['library-edit-close','library-edit-cancel'])byId(id).addEventListener('click',closeLibraryEditor);
byId('library-open-storage').addEventListener('click',closeLibraryEditor);
byId('library-cover-upload').addEventListener('click',()=>byId('library-cover-file').click());
byId('library-cover-clear').addEventListener('click',()=>{if(!libraryEditorState)return;libraryEditorState.coverData='';libraryEditorState.coverDirty=true;byId('library-cover-url').value='';byId('library-cover-file').value='';renderLibraryCover();});
byId('library-cover-url').addEventListener('input',()=>{if(!libraryEditorState)return;libraryEditorState.coverDirty=true;libraryEditorState.coverData='';});
byId('library-cover-url').addEventListener('change',renderLibraryCover);
byId('library-cover-file').addEventListener('change',async event=>{
    const file=event.target.files?.[0],state=libraryEditorState;if(!file||!state)return;
    if(!['image/png','image/jpeg'].includes(file.type)||file.size>2*1024*1024){byId('library-edit-error').textContent=errorMessages.invalid_library_cover;event.target.value='';return;}
    const data=await new Promise((resolve,reject)=>{const reader=new FileReader();reader.onload=()=>resolve(reader.result);reader.onerror=reject;reader.readAsDataURL(file);}).catch(()=>null);
    if(state!==libraryEditorState)return;
    if(!data){byId('library-edit-error').textContent='图片读取失败，请重新选择。';return;}
    state.coverData=data;state.coverDirty=true;byId('library-cover-url').value='';byId('library-edit-error').textContent='';renderLibraryCover();
});
function openLibraryEditor(item){
    if(catalogBusy||libraryEditorState?.busy)return;
    if(item?.kind==='virtual'){openVirtualLibrary(item);return;}
    libraryEditorVersion++;libraryEditorState={item,mediaType:item?.media_type||'mixed',sources:item?catalogData.sources.filter(s=>s.library_id===item.id&&s.kind!=='virtual').map(s=>({id:s.id,revision:s.revision,name:s.name,kind:s.kind,root:s.root_path,label:s.display_path||s.root_path,selected:true})):[],coverData:'',coverDirty:false,busy:false};
    byId('library-edit-form').reset();byId('library-editor-name').value=item?.name||'';byId('library-editor-enabled').checked=item?.enabled??true;byId('library-cover-url').value=item?.cover_url||'';
    byId('library-edit-title').textContent=item?'编辑媒体库':'新增媒体库';byId('library-edit-save').textContent=item?'保存修改':'创建媒体库';byId('library-edit-save').disabled=false;
    byId('library-edit-close').disabled=false;byId('library-edit-cancel').disabled=false;byId('library-edit-error').textContent='';byId('library-source-add').hidden=false;
    renderLibraryType();renderLibraryCover();renderLibraryEditorSources();libraryEditor.showModal();
}
function renderLibraryEditorSources(){
    const state=libraryEditorState;if(!state)return;const target=byId('library-editor-sources');target.replaceChildren();
    if(!state.sources.length){target.append(element('div','library-sources-empty','暂无来源，点击“添加来源”'));return;}
    state.sources.forEach((source,index)=>{
        const row=element('div','library-source-editor'),heading=element('div','library-source-editor-heading');
        const remove=workspaceIconButton('删除来源 '+(index+1),'close',()=>{state.sources.splice(index,1);renderLibraryEditorSources();});heading.append(element('strong','','来源 '+(index+1)),remove);
        const columns=element('div','library-source-fields'),nodeLabel=element('label','','文件节点'),node=element('select');node.setAttribute('aria-label','来源 '+(index+1)+' 文件节点');node.append(new Option('内置媒体服务（随系统部署）','builtin'));nodeLabel.append(node);
        const kindLabel=element('label','','挂载源'),kind=element('select');kind.setAttribute('aria-label','来源 '+(index+1)+' 挂载源');const placeholder=new Option('选择账号接入点','');placeholder.disabled=true;kind.append(placeholder,new Option('本地磁盘','local'));if(catalogData.google_drive_configured)kind.append(new Option('Google Drive 账号','google_drive'));kind.value=source.kind;
        kind.addEventListener('change',()=>{source.kind=kind.value;source.root='';source.label='';source.selected=false;renderLibraryEditorSources();});kindLabel.append(kind);columns.append(nodeLabel,kindLabel);
        const pathLabel=element('label','library-source-path-label'),pathRow=element('div','library-source-path-row'),path=element('input');path.readOnly=true;path.value=source.label||'';path.placeholder='请选择目录';path.setAttribute('aria-label','来源 '+(index+1)+' 目录路径');
        const choose=workspaceButton('选择目录','',()=>openSourcePicker(source.kind,(id,name)=>{if(state!==libraryEditorState||!state.sources.includes(source))return;source.root=id;source.label=name;source.selected=true;renderLibraryEditorSources();}),'button small');choose.disabled=!source.kind;
        pathRow.append(icon('folder'),path,choose);pathLabel.append(element('span','','目录路径'),pathRow);row.append(heading,columns,pathLabel);target.append(row);
    });
}
byId('library-source-add').addEventListener('click',()=>{if(!libraryEditorState||libraryEditorState.sources.length>=32)return;libraryEditorState.sources.push({kind:'',root:'',label:'',selected:false});renderLibraryEditorSources();});
byId('library-edit-form').addEventListener('submit',async event=>{
    event.preventDefault();const state=libraryEditorState;if(!state||state.busy)return;
    if(state.sources.some(source=>!source.kind||!source.selected)){byId('library-edit-error').textContent='请为每个来源选择挂载源和目录，或删除不需要的来源。';return;}
    const body={name:byId('library-editor-name').value.trim(),media_type:state.mediaType,enabled:byId('library-editor-enabled').checked};
    if(state.item)body.revision=state.item.revision;body.sources=state.sources.map(source=>({id:source.id||0,revision:source.revision||0,name:source.name||'',kind:source.kind,root_path:source.root,display_path:source.label||''}));
    if(state.coverDirty||!state.item){body.cover_url=byId('library-cover-url').value.trim();body.cover_data_url=state.coverData;}
    state.busy=true;byId('library-edit-save').disabled=true;byId('library-edit-close').disabled=true;byId('library-edit-cancel').disabled=true;byId('library-edit-error').textContent='';libraryEditor.setAttribute('aria-busy','true');
    const identity=currentUser,version=libraryEditorVersion;
    try{
        const result=await request('/api/v1/admin/libraries'+(state.item?'/'+state.item.id:''),catalogJSON(state.item?'PATCH':'POST',body));
        if(identity!==currentUser||version!==libraryEditorVersion)return;
        state.busy=false;libraryEditor.close();
        if(page==='media'){
            const id=state.item?.id||result.id,select=byId('media-library');if(![...select.options].some(option=>option.value===String(id)))select.append(new Option(body.name,String(id)));select.value=String(id);mediaWorkspaceView='sources';catalogFolder={source:0,directory:''};mediaMountKind='';mediaFolderOffset=0;offsets.media=0;await loadPage();
            if(!state.item&&body.enabled&&result.source_ids?.length)openLibraryIngestPrompt(id,result.source_ids,true);
        }
    }catch(error){if(identity===currentUser&&version===libraryEditorVersion)byId('library-edit-error').textContent=error.message;}
    finally{state.busy=false;libraryEditor.removeAttribute('aria-busy');byId('library-edit-save').disabled=false;byId('library-edit-close').disabled=false;byId('library-edit-cancel').disabled=false;}
});

function resetLibraryWorkbench(){libraryEditor.close();libraryRailCollapsed=false;applyLibraryRail();libraryGlobalMenu.open=false;}
