// Uses the same authenticated request/iframe relay as the existing management UI.
export function setupCLI({request, action, connected}) {
 const section=document.createElement('section'); section.id='cli-panel';section.className='panel';
 const heading=document.createElement('h2');heading.textContent='Antigravity CLI';
 const intro=document.createElement('p');intro.textContent='从 Google 官方来源检查和更新 CLI，校验 SHA-512；保留账号。镜像升级与 CLI 更新相互独立。';
 const facts=document.createElement('p');
 const current=document.createElement('code');current.id='cli-current';current.textContent='待连接';
 const available=document.createElement('code');available.id='cli-available';available.textContent='尚未检查';
 const label=document.createElement('span');label.textContent='当前版本：';
 const next=document.createElement('span');next.textContent='　官方可用：';facts.append(label,current,next,available);
 const actions=document.createElement('div');actions.className='actions';
 const message=document.createElement('p');message.id='cli-message';message.className='footnote';message.setAttribute('role','status');message.setAttribute('aria-live','polite');
 const buttons={};let data={},pending=false;
 function controls(){const locked=!connected()||pending||data.state==='updating'||data.state==='checking';for(const b of Object.values(buttons))b.disabled=locked;buttons.rollback.disabled=locked||!data.previous_version;}
 function render(value){data=value||{};current.textContent=data.current_version||'未安装';available.textContent=data.available_version||'尚未检查';message.textContent=data.error?String(data.error):data.state==='updating'?'正在下载并验证，完成后新进程使用新版本。':data.state==='checking'?'正在检查官方版本…':data.previous_version?'可回退至 '+data.previous_version:'新请求使用当前版本，更新不强杀正在进行的请求。';controls();}
 async function poll(){controls();if(!connected()||pending)return;try{render(await request('/cli/status'));}catch(error){message.textContent=error.message;}}
 for(const [key,title] of [['check','检查官方版本'],['update','更新 CLI'],['rollback','回退上个版本']]){
  const button=document.createElement('button');button.id='cli-'+key;button.type='button';button.textContent=title;button.disabled=true;buttons[key]=button;
  button.addEventListener('click',()=>action(async()=>{if(pending||!connected())return;pending=true;controls();try{render(await request('/cli/'+key,'POST',{}));}finally{pending=false;controls();}}));actions.append(button);
 }
 section.append(heading,intro,facts,actions,message);document.getElementById('accounts-panel').before(section);
 setInterval(poll,5000);controls();
}
