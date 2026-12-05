// Test-only dependencies: npm install --prefix <scratch-deps> jsdom@24
// Run with NODE_PATH=<scratch-deps>/node_modules node --test management-center/modelPolicyUI.test.cjs
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const {JSDOM}=require('jsdom');
const web=path.join(__dirname,'../cmd/plugin/web');
const settle=()=>new Promise(resolve=>setTimeout(resolve,30));
function setup(){
 const dom=new JSDOM(fs.readFileSync(path.join(web,'index.html'),'utf8'),{url:'https://cpa.test/overview',runScripts:'outside-only'});
 const w=dom.window,calls=[];
 let policy={mode:'all',allowlist:[],denylist:['gemini-4-hydrogen']},fail=false;
 w.confirm=()=>true;
 w.fetch=async(url,options)=>{
  const route=url.split('antigravity-acp')[1],body=options.body?JSON.parse(options.body):undefined;calls.push({route,method:options.method,body,headers:options.headers});
  let data={};
  if(route==='/status')data={bridge:{online:true,active_requests:0,version:'fixture'},catalog:{models:['antigravity-acp/gemini-4-argon','antigravity-acp/gemini-4-hydrogen'],checked_at:'2026-01-01'},checked_at:'2026-01-01'};
  if(route==='/accounts')data={accounts:[]};
  if(route==='/model-policy'){
   if(options.method==='POST'&&fail)return {status:500,ok:false,json:async()=>({error:'保存失败测试'})};
   if(options.method==='POST')policy=body;
   data={policy,invalid:false};
  }
  return {status:200,ok:true,json:async()=>data};
 };
 const source=fs.readFileSync(path.join(web,'app.js'),'utf8').replace(/^import .*;\n/gm,'').replace(/^setupCLI\(.*\);?$/gm,'');
 w.eval(source);
 const $=id=>w.document.getElementById(id);
 async function connect(){ $('management-key').value='fixture-admin';$('login-form').dispatchEvent(new w.Event('submit',{cancelable:true}));await settle(); }
 return {dom,w,$,calls,connect,fail:()=>{fail=true}};
}
test('model checkboxes save explicit allowlist and retain deny precedence',async()=>{
 const s=setup();try{await s.connect();
 assert.ok(s.$('policy-mode'),'missing policy editor');
 assert.equal(s.$('policy-mode').value,'all');
 const checks=s.w.document.querySelectorAll('.model-select input');assert.equal(checks.length,2);assert.equal(checks[0].checked,true);assert.equal(checks[1].checked,false);
 s.$('policy-mode').value='allowlist';s.$('policy-mode').dispatchEvent(new s.w.Event('change'));
 const first=s.w.document.querySelector('.model-select input');first.checked=true;first.dispatchEvent(new s.w.Event('change'));
 s.$('model-policy-form').dispatchEvent(new s.w.Event('submit',{cancelable:true}));await settle();
 const saved=s.calls.find(c=>c.route==='/model-policy'&&c.method==='POST');assert.ok(saved);assert.deepEqual(saved.body,{mode:'allowlist',allowlist:['gemini-4-argon'],denylist:['gemini-4-hydrogen']});assert.equal(saved.headers.Authorization,'Bearer fixture-admin');
 assert.equal(s.$('save-policy').disabled,true);
 }finally{s.dom.window.close();}
});
test('status refresh preserves dirty entries and reload requires discard confirmation',async()=>{
 const s=setup();try{await s.connect();assert.ok(s.$('policy-allowlist'),'missing allowlist');
 s.$('policy-allowlist').value='gemini-future-2029';s.$('policy-allowlist').dispatchEvent(new s.w.Event('input'));
 s.$('refresh-status').click();await settle();assert.equal(s.$('policy-allowlist').value,'gemini-future-2029');
 s.w.confirm=()=>false;s.$('reload-policy').click();await settle();assert.equal(s.$('policy-allowlist').value,'gemini-future-2029');
 s.w.confirm=()=>true;s.$('reload-policy').click();await settle();assert.equal(s.$('policy-allowlist').value,'');
 }finally{s.dom.window.close();}
});
test('empty allowlist is saved and failed saves retain edits',async()=>{
 const s=setup();try{await s.connect();assert.ok(s.$('policy-mode'),'missing policy editor');
 s.$('policy-mode').value='allowlist';s.$('policy-mode').dispatchEvent(new s.w.Event('change'));
 s.$('model-policy-form').dispatchEvent(new s.w.Event('submit',{cancelable:true}));await settle();assert.deepEqual(s.calls.find(c=>c.route==='/model-policy'&&c.method==='POST').body.allowlist,[]);
 s.fail();s.$('policy-denylist').value='gemini-4-argon';s.$('policy-denylist').dispatchEvent(new s.w.Event('input'));s.$('model-policy-form').dispatchEvent(new s.w.Event('submit',{cancelable:true}));await settle();assert.equal(s.$('policy-denylist').value,'gemini-4-argon');assert.match(s.$('notice').textContent,/保存失败测试/);assert.equal(s.$('save-policy').disabled,false);
 }finally{s.dom.window.close();}
});
