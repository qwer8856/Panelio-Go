'use strict';

const originalScanButton=byId('scan'),libraryScanButton=originalScanButton.cloneNode(true);originalScanButton.replaceWith(libraryScanButton);
libraryScanButton.addEventListener('click',()=>page==='media'?scanMediaLibraries(Number(byId('media-library').value)||null):originalScanButton.click());

let sourcePickerState=null,sourcePickerVersion=0;
const sourcePickerDialog=addWorkspaceDialog('library-folder-dialog','library-folder-dialog',`<div class="dialog-header"><div><h2>选择媒体目录</h2><p class="muted">浏览已经接入的存储，选择媒体库来源</p></div><button type="button" class="icon-button" aria-label="关闭目录选择">×</button></div><div class="dialog-body"><label class="source-drive-select">存储空间<select id="source-space-select"></select></label><div id="source-picker-path" class="source-picker-path"></div><div id="source-picker-list" class="source-picker-list"></div><p id="source-picker-error" class="error-message" role="status"></p><div class="inline-actions"><button id="source-picker-prev" type="button" class="button small">上一页</button><button id="source-picker-next" type="button" class="button small">下一页</button></div></div><div class="dialog-footer"><button id="source-picker-cancel" type="button" class="button">取消</button><button id="source-picker-confirm" type="button" class="button primary">选择当前目录</button></div>`);
function closeSourcePicker(){sourcePickerVersion++;sourcePickerState=null;sourcePickerDialog.close();}
sourcePickerDialog.addEventListener('close',()=>{sourcePickerVersion++;sourcePickerState=null;});
sourcePickerDialog.querySelector('.icon-button').addEventListener('click',closeSourcePicker);byId('source-picker-cancel').addEventListener('click',closeSourcePicker);
function attachLibrarySourcePicker(preferCloud=false){
 const kind=byId('catalog-fields').querySelector('[name=kind]'),input=byId('catalog-fields').querySelector('[name=root_path]');if(!kind||!input)return;
 const summary=element('p','source-selected-path full-width','请选择媒体所在文件夹'),button=workspaceButton('浏览存储目录','folder',()=>openSourcePicker(kind.value,(id,name)=>{if(!input.isConnected)return;input.value=id;summary.textContent='已选目录：'+name;}),'button source-picker-trigger full-width');
 input.closest('label').after(button,summary);
 if(preferCloud&&catalogData.google_drive_configured){kind.value='google_drive';input.value='';kind.dispatchEvent(new Event('change'));}
 kind.addEventListener('change',()=>{input.value=kind.value==='local'?'.':'';summary.textContent='请选择媒体所在文件夹';});
}
async function openSourcePicker(kind,onSelect){
 const identity=currentUser,version=++sourcePickerVersion;sourcePickerState={kind,onSelect,page,folder:kind==='google_drive'?'':'.',tokens:[''],index:0,data:null};
 sourcePickerDialog.querySelector('h2').textContent=kind==='organized'?'选择 MP 整理目录':'选择存储目录';
 byId('source-picker-error').textContent='';byId('source-picker-list').replaceChildren(element('p','muted','正在读取已接入存储…'));byId('source-picker-confirm').disabled=true;sourcePickerDialog.showModal();
 const select=byId('source-space-select');select.replaceChildren();
 try{
  if(kind==='google_drive'){
   const spaces=await request('/api/v1/admin/drive/spaces');if(identity!==currentUser||version!==sourcePickerVersion)return;
   for(const [id,name]of [[spaces.folder_id,spaces.folder_name],...(spaces.shared_drives||[]).filter(d=>d.id!==spaces.folder_id).map(d=>[d.id,d.name+' · 共享盘'])])select.append(new Option(name,id));sourcePickerState.folder=spaces.folder_id;
  }else select.append(new Option(kind==='organized'?'MP 整理目录 /organized':'本地磁盘 /media','.'));
  await loadSourceDirectory();
 }catch(error){if(identity===currentUser&&version===sourcePickerVersion){byId('source-picker-list').replaceChildren();byId('source-picker-error').textContent=error.message;}}
}
async function loadSourceDirectory(){
 const state=sourcePickerState;if(!state)return;const version=++sourcePickerVersion,identity=currentUser;state.data=null;
 byId('source-picker-prev').disabled=true;byId('source-picker-next').disabled=true;
 byId('source-picker-confirm').disabled=true;byId('source-picker-error').textContent='';byId('source-picker-list').replaceChildren(element('p','muted','正在读取文件夹…'));
 try{
  const data=await request(state.kind==='google_drive'?'/api/v1/admin/drive/files?'+new URLSearchParams({folder_id:state.folder,page_token:state.tokens[state.index]||''}):'/api/v1/admin/files?'+new URLSearchParams({root:state.kind==='organized'?'organized':'media',path:state.folder,limit:100,offset:state.index*100}));
  if(version!==sourcePickerVersion||identity!==currentUser||sourcePickerState!==state)return;state.data=data;
  const breadcrumbs=state.kind==='google_drive'?data.breadcrumbs:[{id:'.',name:state.kind==='organized'?'/organized':'/media'},...data.path.split('/').filter(p=>p&&p!=='.').map((name,index,parts)=>({id:parts.slice(0,index+1).join('/'),name}))];
  const path=byId('source-picker-path');path.replaceChildren();for(const crumb of breadcrumbs||[]){path.append(workspaceButton(crumb.name,'',()=>sourcePickerNavigate(crumb.id),'button small'));}
  const folders=(data.files||[]).filter(file=>state.kind==='google_drive'?file.mimeType==='application/vnd.google-apps.folder':file.directory&&!file.symlink);
  byId('source-picker-list').replaceChildren(...folders.map(folder=>{const button=workspaceButton(folder.name,'folder',()=>sourcePickerNavigate(state.kind==='google_drive'?folder.id:folder.path),'source-folder-option');button.append(element('span','source-folder-arrow','›'));return button;}));
  if(!folders.length)byId('source-picker-list').append(element('p','muted','本页没有子文件夹，可以选择当前目录。'));
  byId('source-picker-prev').disabled=state.index===0;byId('source-picker-next').disabled=state.kind==='google_drive'?!data.next_page_token:(state.index+1)*100>=data.total;byId('source-picker-confirm').disabled=false;
 }catch(error){if(version===sourcePickerVersion&&identity===currentUser){byId('source-picker-list').replaceChildren();byId('source-picker-error').textContent=error.message;}}
}
function sourcePickerNavigate(folder){if(!sourcePickerState)return;sourcePickerState.folder=folder;sourcePickerState.tokens=[''];sourcePickerState.index=0;void loadSourceDirectory();}
byId('source-space-select').addEventListener('change',event=>sourcePickerNavigate(event.currentTarget.value));
for(const dir of ['prev','next'])byId('source-picker-'+dir).addEventListener('click',()=>{const state=sourcePickerState;if(!state?.data)return;if(dir==='prev')state.index=Math.max(0,state.index-1);else{state.tokens[state.index+1]=state.data.next_page_token||'';state.index++;}void loadSourceDirectory();});
byId('source-picker-confirm').addEventListener('click',()=>{const state=sourcePickerState;if(!state?.data)return;const id=state.kind==='google_drive'?state.data.folder.id:state.data.path;const name=state.kind==='google_drive'?(state.data.breadcrumbs||[]).map(c=>c.name).join(' / '):(state.kind==='organized'?'/organized/':'/media/')+state.data.path;state.onSelect(id,name);closeSourcePicker();});
