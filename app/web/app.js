import { speedDialog } from './speed.js';
import { firewallDialog } from './firewall.js';
import { request } from './api.js';
import { servicePicker } from './service-picker.js';
import { connectionDialog } from './connections.js';
const $=id=>document.getElementById(id);
const all=s=>Array.from(document.querySelectorAll(s));
let revision=0, syncError='';
async function rpc(action, settings, signal){
 const result=await request(action,settings,revision,signal);
 if(['load','save','start','stop','map'].includes(action)) revision=result.Revision;
 return result.Data;
}
const text=(id,value)=>{if($(id).textContent!==value) $(id).textContent=value};
const icon=(node,name)=>{
 if(node.getAttribute('data-active')===name) return;
 node.setAttribute('data-active',name);
 node.innerHTML='<svg aria-hidden="true"><use href="#i-'+name+'"></use></svg>';
};
let config, state={}, busy=false, dirty=false, toastTimer, formError='';
const speed=speedDialog($,rpc);
const windows=document.documentElement.dataset.os==='windows';
const firewall=firewallDialog($,()=>revision);
if(document.documentElement.dataset.os==='linux'){
 text('trayNote','请保持 ptun 进程运行，可从启动终端重新打开管理地址');
 text('backgroundHelp','关闭标签页后隧道继续运行。通过启动终端中的地址重新打开管理页，按 Ctrl+C 退出程序。');
}
const server=()=>config.Role==='B';
let lanes=4,editing=-1,removing=-1,tableKey='',lookup;
const rules=()=>server()?config.Services:config.Mappings;
const local=m=>server()?m.Target:m.Local;
const enabled=()=>rules().filter(m=>m.Enabled);
const port=value=>/^[0-9]{1,5}$/.test(value)?Number(value):0;
function toast(msg){
 clearTimeout(toastTimer); text('toast',msg); $('toast').hidden=false;
 toastTimer=setTimeout(()=>$('toast').hidden=true,2600);
}
async function copy(value,msg){
 if(!value)return;
 try{await navigator.clipboard.writeText(value);toast(msg)}
 catch{toast('复制失败，请显示内容后手动复制')}
}
function conceal(id,visible=false){
 $(id).type=visible?'text':'password';
 const btn=document.querySelector('[data-eye="'+id+'"]');
 icon(btn.querySelector('i'),visible?'hide':'eye');
 btn.title=(visible?'隐藏':'显示')+(id==='Pair'?'配对码':' Token');
 btn.setAttribute('aria-label',btn.title);
}
function populate(){
 $('Pair').value=config.Pair;
 conceal('Pair');conceal('Token');
 render();
}
function read(){
 return {...config,Pair:$('Pair').value};
}
function edit(){
 dirty=true;formError='';render();
}
function bytes(n){
 const units=['B','KB','MB','GB','TB'];
 let i=0;
 while(n>=1024 && i<4){n/=1024;i++}
 return n.toFixed(i===0?0:1)+' '+units[i];
}
function clock(seconds){
 return [Math.floor(seconds/3600),Math.floor(seconds/60)%60,seconds%60].map(n=>String(n).padStart(2,'0')).join(':');
}
const latency=ms=>ms?ms+' ms':'< 1 ms';
const showConnections=connectionDialog({bytes,clock,latency});
function renderLanes(list){
 const panel=$('laneStats');
 const labels={healthy:'正常',timeout:'超时',connecting:'连接中',reconnecting:'重连中'};
 panel.hidden=!list.length;
 while(panel.childElementCount>list.length)panel.lastElementChild.remove();
 list.forEach(({Number,State,RTT},i)=>{
  let row=panel.children[i];
  if(!row){
   row=document.createElement('li');
   row.innerHTML='<span></span><b></b><span class="state"></span>';
   panel.append(row);
  }
  row.dataset.state=State;
  row.children[0].textContent='第 '+Number+' 路';
  row.children[1].textContent=State==='healthy'?latency(RTT):'—';
  row.children[2].textContent=labels[State]||'未知';
 });
}
function renderRows(locked){
 const list=rules(), b=server();
 const key=JSON.stringify([b,list,locked]);
 if(tableKey!==key){
  tableKey=key;
  const body=$('rows');
  body.replaceChildren();
  $('empty').hidden=!!list.length;
  for(const [i,m] of list.entries()){
   const row=body.insertRow();
   row.innerHTML='<td><span class="label"></span></td><td class="aOnly"><span class="port"></span></td><td class="aOnly"><i></i></td><td><span class="port"></span></td><td><span class="state"></span><button class="sessions" hidden aria-haspopup="dialog"></button></td><td></td><td></td>';
   const name=m.Name||'TCP '+m.Target;
   const details=row.querySelector('.sessions');
   details.title='查看会话详情 · '+name;
   details.onclick=()=>showConnections(m,b,revision);
   const label=row.querySelector('.label');
   label.textContent=name;label.title=name;
   icon(row.querySelector('i'),'arr');
   const ports=row.querySelectorAll('.port');
   ports[0].textContent=m.Local;ports[1].textContent=m.Target;
   function button(parent,title,action,symbol,handler){
    const el=document.createElement('button');
    el.title=title;el.setAttribute('aria-label',title+' '+name);el.dataset.action=action;
    el.disabled=locked && action!=='copy';
    if(symbol){
     el.className='bare';el.append(document.createElement('i'));icon(el.firstChild,symbol);
    }
    el.onclick=handler;
    parent.append(el);return el;
   }
   const address='127.0.0.1:'+local(m);
   const lan=!b&&m.AllowLAN;
   button(ports[b?1:0],(lan?'复制本机地址 ':'复制 ')+address,'copy','copy',()=>copy(address,'已复制 '+address));
   if(lan){
    const tag=document.createElement('span');
    tag.className='lanTag';tag.textContent='局域网';
    tag.title='其他设备可通过 A 端的局域网 IP 和端口 '+m.Local+' 访问';
    ports[0].after(tag);
   }
   const sw=button(row.cells[5],m.Enabled?'停用':'启用','toggle',null,()=>{
    if(!m.Enabled&&duplicate(local(m),i)){toast('端口已被另一条启用的配置使用');return}
    m.Enabled=!m.Enabled;edit();
   });
   sw.className='switch';sw.setAttribute('role','switch');sw.setAttribute('aria-checked',m.Enabled);
   button(row.cells[6],'编辑','edit','edit',()=>openRule(i));
   button(row.cells[6],'删除','delete','trash',()=>{
    removing=i;
    text('removeName',name+' · '+(b?'本机 TCP '+m.Target:'A '+m.Local+' → B '+m.Target));
    $('remove').showModal();
   });
  }
 }
 list.forEach((m,i)=>{
  const badge=$('rows').rows[i].querySelector('.state');
  const details=$('rows').rows[i].querySelector('.sessions');
  const status=state.Ports?.[local(m)];
  const active=m.Enabled && state.Running && !state.Stopping && status?.Active;
  details.hidden=!active;
  if(active)details.textContent=active+' 个会话';
  badge.hidden=!!active&&!status.Error;
  let value='待启动',tone='';
  if(!m.Enabled){value='已停用';tone='off'}
  else if(state.Running&&!state.Stopping){
   if(status?.Error){value=status.Error;tone='error'}
   else if(state.Paths){value=b?'已共享':'监听中';tone='on'}
   else value='等待直连';
  }
  badge.textContent=value;badge.dataset.tone=tone;
 });
}
function render(){
 if(!config)return;
 const b=server(), running=!!state.Running, locked=running||busy, paired=!!$('Pair').value;
 const direct=!!(running && state.Paths), count=enabled().length;
 document.body.dataset.role=config.Role;
 for(const id of ['roleA','roleB','save','generate']) $(id).disabled=locked;
 $('Pair').disabled=locked||b;
 $('Pair').placeholder=b?'请生成配对码':'粘贴 B 端生成的配对码';
 $('roleA').setAttribute('aria-pressed',!b);$('roleB').setAttribute('aria-pressed',b);
 $('generate').hidden=!b || running;
 $('copyPair').hidden=!b || !paired;
 text('generate',paired?'重新生成':'生成配对码');
 text('transportTitle',b?'直连端口':'并行连接');
 text('transportText',b?'UDP '+config.UDP:'QUIC · '+config.Lanes+' 路');
 text('nodeA',b?'A · 访问端':'A · 本机');
 text('nodeB',b?'B · 本机':'B · 共享端');
 text('mapTitle',b?'共享服务':'端口映射');
 text('count',String(rules().length));
 text('targetHead',b?'本机端口 · B':'服务端口 · B');
 text('emptyTitle',b?'尚未共享服务':'尚未添加映射');
 text('emptyHint',b?'添加希望 A 端访问的本机 TCP 服务。':'添加映射时可选择 B 端共享服务，也可手动输入端口。');
 text('listHint',running?'停止隧道后可以编辑或删除已有配置。':b?'只开放已启用的本机 TCP 端口，A 端按端口号访问。':'默认仅本机可访问。标有「局域网」的映射也可通过 A 端的局域网 IP 访问。');
 $('add').hidden=running&&b;
 $('add').disabled=busy||!!state.Stopping;
 $('add').querySelector('span').textContent=b?'添加服务':'添加映射端口';
 text('saved',dirty?'有未保存的更改':running?'配置已保存':'');
 $('save').hidden=running;
 renderRows(locked);
 let title='未连接',phase='idle';
 let desc=!config.Host||!config.Token?'首次使用，请先在设置中配置 FRP 服务器。':
 !paired?'粘贴 B 端的配对码，完成设备配对。':
 count?(b?'准备共享 '+count+' 个本机服务。':'已启用 '+count+' 条映射，可以开始连接。'):
 (b?'未共享端口，可直接开始共享以供 A 端测速。':'可直接连接测速，也可先添加端口映射。');
 let issue=formError||(!dirty && state.Error)||'';
 if(!running && state.Error && !dirty){title='启动失败';desc='请根据提示调整配置后重试。';phase='problem'}
 if(running) {
  phase='wait';
  const frpProblem={auth:'FRP 认证失败，请停止后检查 Token。',unreachable:'服务器连接失败，正在重试。请检查地址和端口。',conflict:'STCP 启动失败，请检查配对码是否在其他共享端使用。',restart:'frpc 异常退出，正在自动重启。'}[state.FRP];
  if(direct){
   phase='direct';title='已直连';desc=b?'已共享 '+count+' 个本机服务':
    count?'已启用 '+count+' 条端口映射':'可在下方测速，或添加端口映射。';
   if(frpProblem) issue=frpProblem+' 当前直连仍可用。';
  }else if(frpProblem){
   title='地址通道异常';desc=frpProblem;phase='problem';
  }else if(state.Lanes?.some(l=>l.State==='timeout'||l.State==='reconnecting')){
   title='正在恢复直连';desc=b?'等待访问端重新连接。':'暂无健康连接，正在自动重试。';
  }else if(state.Exchanged){
   title='正在直连';desc=b&&windows?'地址已交换。若一直未连接，点击「检查防火墙」排查 UDP '+config.UDP+'。':'地址已交换。若长时间未连接，请检查 B 端的 UDP 放行规则。';
  }else if(state.FRP!=='ready'){
   title='正在连接';desc=state.FRP==='login'?'FRP 登录成功，正在建立地址通道。':'正在登录 FRP 服务器…';
  }else if(b && !state.Mapped){
   title='正在获取地址';desc='正在通过 STUN 获取可供直连的 UDP 地址。';
  }else{
   title=b?'等待 A 端':'等待 B 端';desc=b?'请在 A 端粘贴本机配对码并开始连接。':'请确认 B 端已开始共享，且两端配对码一致。';
  }
  if(state.Stopping){title='正在停止';desc='正在释放本地端口并关闭 frpc。';phase='wait';issue=''}
 }
 $('hero').dataset.state=phase;
 text('title',title);text('desc',desc);
 issue=syncError||issue;
 text('issue',issue);$('issue').hidden=!issue;
 $('toggle').disabled=busy||!!state.Stopping;
 $('toggle').classList.toggle('stop',running);
 $('toggle').querySelector('span').textContent=running?(b?'停止共享':'停止连接'):(b?'开始共享':'开始连接');
 icon($('toggle').querySelector('i'),running?'stop':'play');
 speed(state,b);
 firewall(state,windows&&b&&running&&!state.Stopping&&!busy,syncError);
 const list=state.Lanes||[];
 $('stats').hidden=!running||(!direct&&!list.length);
 if(!$('stats').hidden){
  text('duration',direct?clock(state.Seconds):'—');text('rx',bytes(state.Received));text('tx',bytes(state.Sent));
  text('paths',state.Paths+' / '+(b?list.length:config.Lanes)+' 路');text('rtt',direct?latency(state.RTT):'—');
  renderLanes(list);
 }
 const logs=(state.Events||[]).join('\n')||'暂无运行记录。启动后会在这里显示连接进度。';
 if($('logText').textContent!==logs){
  text('logText',logs);$('logText').scrollTop=$('logText').scrollHeight;
 }
}
async function changeRole(role){
 if(config.Role===role||busy||state.Running)return;
 config=read();config.Role=role;formError='';
 if(server()&&!config.Pair){
  busy=true;render();
  try{config.Pair=await rpc('newPair')}catch(e){formError=e.message}finally{busy=false}
 }
 dirty=true;populate();
}
async function generate(){
 try{
  $('Pair').value=await rpc('newPair');
  conceal('Pair');edit();toast('新配对码已生成，请复制给 A 端');
 }catch(e){toast(e.message)}
}
async function perform(action){
 if(!config||busy)return;
 if(action==='start'){
  if(!config.Host||!config.Token){openSettings();return}
 }
 busy=true;formError='';render();
 try{
  if(action==='stop') state=await rpc('stop');
  else{
   config=await rpc(action,read());
   dirty=false;
   state=await rpc('status');
   populate();
   if(action==='save')toast('配置已加密保存');
  }
 }catch(e){
  formError=e.message;
 }finally{
  busy=false;render();
  if(formError||action==='start')window.scrollTo(0,0);
 }
}
async function refresh(){
 const previous=revision;
 try{
  if(busy)return;
  const result=await request('status');
  if(previous!==revision||busy)return;
  if(result.Revision!==revision){
   if(dirty||document.querySelector('dialog[open]')){
    syncError='其他页面已更新配置，请刷新页面以载入最新配置。';
    render();return;
   }
   const saved=await request('load');
   if(previous!==revision||busy||dirty||document.querySelector('dialog[open]'))return;
   config=saved.Data;revision=saved.Revision;
   populate();
  }
  state=result.Data;syncError='';render();
 }catch(e){syncError=e.message;render()}
 finally{setTimeout(refresh,state.Running?800:2000)}
}
function importConfig(event){
 const raw=event.clipboardData.getData('text/plain');
 if(event.target.id==='Host'&&!raw.includes('\n')&&!raw.includes('='))return;
 event.preventDefault();
 if(state.Running||busy)return;
 try{
  const values={};
  for(const line of raw.trim().split(/\r?\n/)){
   if(!line.trim()||line.trim().startsWith('#'))continue;
   const m=line.match(/^\s*(serverAddr|serverPort|auth\.token)\s*=\s*("(?:[^"\\]|\\.)*"|'[^']*'|\d+)\s*\\?\s*(?:#.*)?$/);
   if(!m || m[1] in values)throw Error();
   values[m[1]]=m[2][0]==="'"?m[2].slice(1,-1):JSON.parse(m[2]);
  }
  if(typeof values.serverAddr!=='string'||typeof values['auth.token']!=='string'||!Number.isInteger(values.serverPort)||!port(String(values.serverPort)))throw Error();
  if(/[\r\n\0]/.test(values['auth.token']+values.serverAddr))throw Error();
  $('Host').value=values.serverAddr;$('Port').value=values.serverPort;$('Token').value=values['auth.token'];
  conceal('Token');$('importer').close();text('settingsError','');$('Host').focus();
 }catch{
  const msg='请按示例粘贴三行配置，地址和 Token 需要使用引号。';
  if($('importer').open)text('pasteError',msg);else toast(msg);
 }
}
for(const node of all('[data-icon]'))icon(node,node.dataset.icon);
for(const node of all('dialog')){
 const close=document.createElement('button');
 close.className='bare';close.title='关闭';close.setAttribute('aria-label','关闭');
 close.innerHTML='<i></i>';icon(close.firstChild,'close');node.append(close);
 close.onclick=()=>node.close();
}
for(const btn of all('[data-open]'))btn.onclick=()=>{
 if(!config)return;
 const id=btn.dataset.open;
 if(id==='settings'){openSettings();return}
 if(id==='importer'){text('pasteError','');$('paste').value=''}
 $(id).showModal();
 if(id==='logs')$('logText').scrollTop=$('logText').scrollHeight;
};
for(const btn of all('[data-dismiss]'))btn.onclick=()=>btn.closest('dialog').close();
for(const btn of all('[data-eye]'))btn.onclick=e=>{
 e.preventDefault();const id=btn.dataset.eye;conceal(id,$(id).type==='password');
};
$('roleA').onclick=()=>changeRole('A');$('roleB').onclick=()=>changeRole('B');
$('Pair').oninput=edit;
$('copyPair').onclick=()=>copy($('Pair').value,'配对码已复制，仅分享给可信的 A 端');
$('generate').onclick=e=>{
 e.preventDefault();
 if($('Pair').value)$('confirm').showModal();else generate();
};
$('replace').onclick=()=>{$('confirm').close();generate()};
function duplicate(value,except){
 return rules().some((m,i)=>i!==except&&m.Enabled&&value===local(m));
}
function updateExample(){
 if(!server()&&$('allowLAN').checked){
  const l=port($('localPort').value)||'本地端口';
  text('example','其他设备可连接 A 端的局域网 IP:'+l+'。此端口会监听所有 IPv4 网卡，请用防火墙限制来源，仅允许可信设备访问。');
  return;
 }
 if($('targetField').hidden&&!$('targetPort').value){
  text('example','选择服务后会自动使用 B 端配置的端口。你只需确认 A 端的本地端口。');
  return;
 }
 const t=port($('targetPort').value)||5173,l=port($('localPort').value)||15173;
 text('example',server()?'允许 A 端访问本机的 127.0.0.1:'+t+'，请确保服务已启动。':'访问本机 127.0.0.1:'+l+' 时，连接将转发到 B 端的 127.0.0.1:'+t+'。');
}
const picker=servicePicker($('sharedService'),$('service-options'),service=>{
 const target=$('targetPort'),local=$('localPort');
 $('ruleName').value=service.Name||'';
 target.value=service.Target;
 if(!local.value||local.value===local.dataset.suggested){
  local.value=target.value;
  local.dataset.suggested=target.value;
 }
 text('ruleError','');
 updateExample();
});
function showManual(message=''){
 lookup?.abort();
 picker.close();
 $('targetField').hidden=$('aliasField').hidden=false;
 $('picker').hidden=true;
 text('pickerHint',message);
 text('ruleError','');
 updateExample();
}
$('manual').onclick=()=>{showManual();$('targetPort').focus()};
async function loadServices(){
 lookup?.abort();
 lookup=new AbortController();
 const {signal}=lookup;
 picker.setServices([]);
 text('serviceCount','');
 try{
  const c=read();
  if(!c.Host||!c.Token)throw Error('先在设置中填写 FRP 配置');
  if(!c.Pair.trim())throw Error('请先填写 B 端配对码');
  const list=await rpc('services',c,signal);
  if(signal.aborted||!$('rule').open)return;
  if(!list.length){showManual('B 端暂无已启用的服务，可以手动填写。');return}
  text('serviceCount',list.length+' 项可选');
  picker.setServices(list);
 }catch(e){
  if(!signal.aborted&&$('rule').open)showManual(e.message+'。仍可手动填写端口。');
 }
}
$('rule').addEventListener('close',()=>{
 if($('rule').open)return;
 lookup?.abort();
 picker.setServices([]);
});
function openRule(i=-1){
 editing=i;
 const m=rules()[i];
 const adding=!server()&&!m;
 $('picker').hidden=!adding;
 text('pickerHint','');
 $('targetField').hidden=$('aliasField').hidden=adding;
 text('ruleError','');
 text('ruleTitle',adding?'添加映射端口':(m?'编辑':'添加')+(server()?'服务':'映射'));
 text('commit',m?'确定':state.Running?'保存并启用':'添加');
 $('ruleName').value=m?.Name||'';
 $('allowLAN').checked=!server()&&!!m?.AllowLAN;
 $('localPort').value=m?.Local||'';
 $('localPort').dataset.suggested='';
 $('targetPort').value=m?.Target||'';
 $('targetPort').readOnly=false;
 text('targetLabel',server()?'本机 TCP 服务端口':'B 端服务端口');
 updateExample();
 $('rule').showModal();
 if(adding)loadServices();
}
$('allowLAN').onchange=$('localPort').oninput=$('targetPort').oninput=updateExample;
$('add').onclick=()=>openRule();
$('ruleForm').onsubmit=async e=>{
 e.preventDefault();
 if(busy)return;
 if($('targetField').hidden&&!$('targetPort').value){text('ruleError','请选择要访问的 B 端服务');return}
 const m={Name:$('ruleName').value.trim(),Local:server()?0:port($('localPort').value),Target:port($('targetPort').value),Enabled:rules()[editing]?.Enabled??true,AllowLAN:!server()&&$('allowLAN').checked};
 if(!local(m)||!m.Target||local(m)>65535||m.Target>65535){text('ruleError','端口须为 1 到 65535 之间的整数');return}
 if(m.Enabled&&duplicate(local(m),editing)){text('ruleError','本机端口 '+local(m)+' 已被其他映射或服务使用');return}
 if(state.Running){
  busy=true;$('commit').disabled=true;
  try{
   config=await rpc('map',{Mappings:[m]});
   $('rule').close();dirty=false;toast(m.AllowLAN?'已启用端口 '+m.Local+' 的局域网访问':'已保存并启用 127.0.0.1:'+m.Local);
  }catch(err){text('ruleError',String(err))}
  finally{busy=false;$('commit').disabled=false;render()}
  return;
 }
 if(editing<0)rules().push(m);else rules()[editing]=m;
 $('rule').close();edit();
};
$('removeOk').onclick=()=>{
 rules().splice(removing,1);
 $('remove').close();edit();
};
function selectLanes(n){
 lanes=n;
 for(const btn of all('#laneChoices button'))btn.setAttribute('aria-pressed',Number(btn.textContent)===n);
}
for(let n=1;n<=8;n++){
 const btn=document.createElement('button');
 btn.textContent=String(n);btn.onclick=()=>selectLanes(n);
 $('laneChoices').append(btn);
}
function openSettings(){
 if(!config||busy)return;
 for(const f of ['Host','Port','Token','Router','UDP']) $(f).value=config[f];
 conceal('Token');
 $('laneSettings').hidden=server();
 $('serviceSettings').hidden=!server();
 selectLanes(config.Lanes);
 const locked=!!state.Running;
 for(const el of all('#settings input,#laneChoices button,#importBtn'))el.disabled=locked;
 $('apply').hidden=locked;
 text('settingsCancel',locked?'关闭':'取消');
 text('settingsError',locked?'停止隧道后可以修改设置。':'');
 $('settings').showModal();
}
$('settings').onclose=()=>{conceal('Token');$('Token').value=''};
$('apply').onclick=async()=>{
 if(busy||state.Running)return;
 const c={...read(),Host:$('Host').value.trim(),Port:port($('Port').value),Token:$('Token').value,
  UDP:port($('UDP').value),Router:$('Router').value.trim(),Lanes:lanes};
 busy=true;$('apply').disabled=true;
 try{
  config=await rpc('save',c);
  state={};dirty=false;formError='';$('settings').close();populate();toast('设置已加密保存');
 }catch(e){text('settingsError',e.message)}
 finally{busy=false;$('apply').disabled=false;render()}
};
$('paste').onpaste=$('Host').onpaste=importConfig;
$('paste').oninput=()=>$('paste').value='';
$('save').onclick=()=>perform('save');
$('toggle').onclick=()=>perform(state.Running?'stop':'start');
window.addEventListener('beforeunload',e=>{
 if(dirty){e.preventDefault();e.returnValue=true}
});
window.addEventListener('blur',()=>{conceal('Token');conceal('Pair')});
async function init(){
 try{
  config=await rpc('load');state=await rpc('status');populate();setTimeout(refresh,800);
 }catch(e){
  text('desc','读取本机配置失败');text('issue',e.message);$('issue').hidden=false;
  for(const el of all('main button,main input'))el.disabled=true;
 }
}
init();
