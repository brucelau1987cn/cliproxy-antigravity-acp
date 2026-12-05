// Boundary-mocked HTTP only: these execute the actual UI in jsdom, not official provider integration.
// NODE_PATH=<scratch-deps>/node_modules node --test management-center/modelPolicyUI.test.cjs
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const {JSDOM}=require('jsdom');
const web=path.join(__dirname,'../cmd/plugin/web');
const settle=()=>new Promise(resolve=>setTimeout(resolve,40));
const A='antigravity-acp/gemini-4-argon', B='antigravity-acp/gemini-4-hydrogen';
function setup(options={}){
 const dom=new JSDOM(fs.readFileSync(path.join(web,'index.html'),'utf8'),{url:'https://cpa.test/overview',runScripts:'outside-only'});
 const w=dom.window,calls=[];
 const state={policy:{mode:'all',allowlist:[],denylist:['gemini-4-hydrogen']},models:[A,B],...options};
 w.confirm=()=>true;
 w.fetch=async(url,options)=>{
  const route=url.split('antigravity-acp')[1],body=options.body?JSON.parse(options.body):undefined;calls.push({route,method:options.method,body,headers:options.headers});
  let data={},status=200;
  if(route==='/status')data={bridge:{online:true,active_requests:0,version:'fixture'},catalog:{models:state.statusModels||[A],checked_at:'2026-01-01'},checked_at:'2026-01-01'};
  if(route==='/models/refresh'){data={catalog:{models:state.models,checked_at:'2026-01-02'}};if(state.catalogFail){status=502;data={error:'官方 CLI 未登录',catalog:{models:[A],checked_at:'2026-01-01',error:'读取失败'}};}}
  if(route==='/accounts'){data={accounts:state.accounts||[]};if(state.accountsFail){status=502;data={error:'账号读取失败'};}}
  if(route==='/prompt-rules'&&state.rulesFail){status=502;data={error:'规则读取失败'};}
  if(route==='/accounts/select')data={accounts:state.accounts||[]};
  if(route==='/model-policy'){
   if(state.policyFail){status=500;data={error:'策略读取失败'};}
   else if(options.method==='POST'&&state.saveFail){status=500;data={error:'保存失败测试'};}
   else {if(options.method==='POST'){state.policy=body;if(state.readbackFail)state.policyFail=true;}data={policy:state.policy,invalid:false};}
  }
  return {status,ok:status===200,json:async()=>data};
 };
 const source=fs.readFileSync(path.join(web,'app.js'),'utf8').replace(/^import .*;\n/gm,'').replace(/^setupCLI\(.*\);?$/gm,'');
 w.eval(fs.readFileSync(path.join(web,'account-helpers.js'),'utf8').replace(/export\{[^}]+\};?/,'const deriveAuthFileIdentity=d,resolveAntigravityBucketLabelKey=h,resolveAntigravityGroupLabelKey=_;')+'\n'+source);
 const $=id=>w.document.getElementById(id);
 const event=(id,type)=>$(id).dispatchEvent(new w.Event(type,{cancelable:true,bubbles:true}));
 async function connect(){ $('management-key').value='fixture-admin';event('login-form','submit');await settle(); }
 const check=id=>[...w.document.querySelectorAll('.model-select input')].find(e=>e.dataset.model===id.replace(/^antigravity-acp\//,''));
 function toggle(id,value){const input=check(id);assert.ok(input,'missing discovered model '+id);input.checked=value;input.dispatchEvent(new w.Event('change',{bubbles:true}));}
 const posts=()=>calls.filter(c=>c.route==='/model-policy'&&c.method==='POST');
 return {dom,w,$,calls,connect,state,event,check,toggle,posts};
}
test('discovers the unfiltered catalog on connect; block selections save exact returned IDs without manual editors',async()=>{
 const s=setup();try{await s.connect();
 assert.equal(s.calls.filter(c=>c.route==='/models/refresh').length,1,'must discover automatically, not trust filtered status cache');
 assert.equal(s.$('policy-allowlist'),null);assert.equal(s.$('policy-denylist'),null);
 assert.equal(s.$('policy-mode').selectedOptions[0].textContent,'屏蔽勾选的模型，其余可用');
 assert.equal(s.check(A).checked,false);assert.equal(s.check(B).checked,true,'blocked model remains visible');
 s.toggle(A,true);s.event('model-policy-form','submit');await settle();
 assert.deepEqual(s.posts()[0].body,{mode:'all',allowlist:[],denylist:['gemini-4-hydrogen','gemini-4-argon']});
 assert.equal(s.posts()[0].headers.Authorization,'Bearer fixture-admin');
 assert.equal(s.calls.filter(c=>c.route==='/model-policy'&&c.method==='GET').length,2,'save must read persisted policy back');
 assert.equal(s.$('save-policy').disabled,true);
 }finally{s.dom.window.close();}
});

test('filtered bulk controls count selected/enabled/blocked models; mode changes remain explicit unsaved drafts',async()=>{
 const s=setup();try{await s.connect();
 assert.match(s.$('policy-summary')?.textContent||'',/已勾选 1.*可用 1.*屏蔽 1/);
 s.$('model-search').value='argon';s.event('model-search','input');
 assert.match(s.$('policy-view-count').textContent,/当前搜索结果 1/);
 s.$('policy-select-view').click();assert.equal(s.check(A).checked,true);
 s.$('policy-clear-view').click();assert.equal(s.check(A).checked,false);
 s.$('model-search').value='';s.event('model-search','input');assert.equal(s.check(B).checked,true,'outside filtered view must stay selected');
 s.$('policy-mode').value='allowlist';s.event('policy-mode','change');
 assert.match(s.$('policy-explanation').textContent,/勾选 = 使用/);assert.match(s.$('policy-save-state').textContent,/未保存/);
 assert.equal(s.posts().length,0);s.$('policy-select-view').click();
 assert.equal(s.check(A).checked,true);assert.equal(s.check(B).checked,true,'selecting allowed item clears its old deny override');
 assert.match(s.$('policy-summary').textContent,/已勾选 2.*可用 2.*屏蔽 0/);
 s.$('policy-clear-view').click();s.event('model-policy-form','submit');await settle();
 assert.deepEqual(s.posts()[0].body,{mode:'allowlist',allowlist:[],denylist:[]},'empty allowlist must remain saveable');
 s.state.saveFail=true;s.toggle(A,true);s.event('model-policy-form','submit');await settle();assert.equal(s.check(A).checked,true);assert.equal(s.$('save-policy').disabled,false);assert.match(s.$('notice').textContent,/保存失败测试/);
 }finally{s.dom.window.close();}
});


test('failed discovery keeps management session, persisted policy and OAuth retry usable without calling cached IDs available',async()=>{
 const s=setup({catalogFail:true,accountsFail:true,rulesFail:true});try{await s.connect();
 assert.equal(s.$('login-panel').hidden,true,'auxiliary API failures must not disconnect authenticated session');
 assert.equal(s.$('policy-mode').value,'all');assert.ok(s.calls.some(c=>c.route==='/model-policy'));
 assert.ok(s.calls.some(c=>c.route==='/models/refresh'),'independent discovery still runs');
 assert.equal(s.$('save-policy').disabled,true);assert.equal(s.$('refresh-models').disabled,false);assert.equal(s.$('add-account').disabled,false);
 assert.match(s.$('catalog-error').textContent,/OAuth/);assert.match(s.$('policy-summary').textContent,/未验证/);
 assert.equal(s.w.document.querySelectorAll('.model-select input:not(:disabled)').length,0);
 s.event('model-policy-form','submit');await settle();assert.equal(s.posts().length,0,'synthetic submit cannot overwrite policy before catalog success');
 s.state.catalogFail=false;s.$('refresh-models').click();await settle();assert.equal(s.check(B).checked,true);assert.equal(s.$('save-policy').disabled,true);
 s.toggle(A,true);s.state.catalogFail=true;s.$('refresh-models').click();await settle();
 assert.equal(s.check(A).checked,true,'failed refresh must retain dirty draft');assert.equal(s.$('save-policy').disabled,true);assert.match(s.$('catalog-time').textContent,/上次成功.*未验证/);
 s.state.catalogFail=false;s.$('refresh-models').click();await settle();assert.equal(s.check(A).checked,true);assert.equal(s.$('save-policy').disabled,false);
 }finally{s.dom.window.close();}
});

test('catalog changes preserve dirty drafts and expose absent persisted IDs only as removable stale chips',async()=>{
 const s=setup({policy:{mode:'allowlist',allowlist:['gemini-4-argon','gemini-retired'],denylist:['gemini-hidden']}});try{await s.connect();
 assert.match(s.$('policy-stale')?.textContent||'',/gemini-retired/);assert.match(s.$('policy-stale').textContent,/未出现在当前官方目录/);
 assert.equal(s.w.document.querySelectorAll('#policy-stale input').length,0);
 assert.equal(s.check('gemini-retired'),undefined);
 s.toggle(B,true);s.state.models=[B,'antigravity-acp/gemini-New_exact.1'];s.$('refresh-models').click();await settle();
 assert.equal(s.check(B).checked,true);assert.match(s.$('policy-stale').textContent,/gemini-4-argon/);
 s.toggle('antigravity-acp/gemini-New_exact.1',true);
 s.$('refresh-status').click();await settle();assert.equal(s.check(A),undefined,'status cache must not overwrite dedicated unfiltered discovery');assert.equal(s.check(B).checked,true);
 s.w.confirm=()=>false;s.$('reload-policy').click();await settle();assert.equal(s.check(B).checked,true);
 const remove=[...s.w.document.querySelectorAll('#policy-stale button')].find(b=>b.dataset.model==='gemini-retired');assert.ok(remove);remove.click();
 s.event('model-policy-form','submit');await settle();assert.deepEqual(s.posts()[0].body,{mode:'allowlist',allowlist:['gemini-4-argon','gemini-4-hydrogen','gemini-New_exact.1'],denylist:['gemini-hidden']});
 s.state.catalogFail=true;s.$('refresh-models').click();await settle();s.state.catalogFail=false;s.$('refresh-models').click();await settle();assert.match(s.$('policy-summary').textContent,/可用 2/,'successful identical catalog must leave stale state');
 }finally{s.dom.window.close();}
});

test('switching accounts automatically rediscovers official models while preserving the policy draft',async()=>{
 const s=setup({accounts:[{id:'fixture-second',label:'Fixture second',email:'fixture@example.test',active:false}]});try{await s.connect();s.toggle(A,true);
 s.state.models=[B];const button=[...s.w.document.querySelectorAll('.account-actions button')].find(b=>b.textContent==='切换使用');assert.ok(button);button.click();await settle();
 assert.equal(s.calls.filter(c=>c.route==='/models/refresh').length,2);assert.equal(s.check(A),undefined);assert.equal(s.check(B).checked,true);
 assert.match(s.$('policy-stale').textContent,/gemini-4-argon/);assert.equal(s.$('save-policy').disabled,false);
 }finally{s.dom.window.close();}
});

test('persisted deny overrides are visible in use mode and removable without silently changing saved semantics',async()=>{
 const s=setup({policy:{mode:'allowlist',allowlist:['gemini-4-argon'],denylist:['gemini-4-argon','gemini-4-hydrogen','gemini-retired']}});try{await s.connect();
 assert.match(s.check(A).closest('.model-row').textContent,/屏蔽优先/);assert.match(s.$('policy-overrides')?.textContent||'',/gemini-4-hydrogen/);
 assert.equal(s.$('policy-stale').querySelector('button').disabled,false,'initial stale controls must unlock after async connect completes');
 assert.match(s.$('policy-summary').textContent,/可用 0/);assert.equal(s.$('save-policy').disabled,true);
 const remove=s.$('policy-overrides').querySelector('button');assert.ok(remove);remove.click();
 assert.match(s.$('policy-summary').textContent,/可用 1/);assert.equal(s.posts().length,0);
 }finally{s.dom.window.close();}
});
test('policy load failure prevents saving while catalog discovery still succeeds; reload recovers',async()=>{
 const s=setup({policyFail:true});try{await s.connect();assert.equal(s.$('login-panel').hidden,true);assert.equal(s.$('policy-editor').disabled,true);assert.equal(s.$('save-policy').disabled,true);assert.ok(s.check(A));
 s.event('model-policy-form','submit');await settle();assert.equal(s.posts().length,0);
 s.state.policyFail=false;s.$('reload-policy').click();await settle();assert.equal(s.$('policy-editor').disabled,false);assert.equal(s.check(B).checked,true);
 }finally{s.dom.window.close();}
});

test('failed persistence readback keeps the draft dirty and never reports verified save',async()=>{
 const s=setup();try{await s.connect();s.state.readbackFail=true;s.toggle(A,true);s.event('model-policy-form','submit');await settle();assert.equal(s.posts().length,1);assert.equal(s.check(A).checked,true);assert.equal(s.$('save-policy').disabled,false);assert.match(s.$('policy-save-state').textContent,/未保存/);assert.match(s.$('notice').textContent,/策略读取失败/);
 }finally{s.dom.window.close();}
});
test('discovered IDs are rendered literally as text, never normalized into a different selectable model',async()=>{
 const injected='antigravity-acp/gemini-<img src=x onerror=alert(1)>',odd='x/antigravity-acp/gemini-Exact';
 const s=setup({models:[injected,odd]});try{await s.connect();assert.equal(s.$('models').querySelector('img'),null);assert.match(s.$('models').textContent,/<img src=x/);
 const check=[...s.w.document.querySelectorAll('.model-select input')].find(e=>e.dataset.model===odd);assert.ok(check,'only a leading known prefix may be stripped');
 s.toggle(injected,true);s.event('model-policy-form','submit');await settle();assert.equal(s.posts().length,0);assert.doesNotMatch(s.$('notice').textContent,/请输入/);assert.match(s.$('notice').textContent,/目录.*不符合/);
 }finally{s.dom.window.close();}
});

test('successful discovery without a loaded policy does not mislabel known models as blocked',async()=>{
 const s=setup({policyFail:true});try{await s.connect();assert.match(s.$('policy-summary').textContent,/等待策略加载/);assert.doesNotMatch(s.$('policy-summary').textContent,/可用 0.*屏蔽 2/);
 s.$('refresh-status').click();await settle();assert.match(s.$('notice').textContent,/策略读取失败/,'status success must not mask independent policy load errors');
 }finally{s.dom.window.close();}
});
