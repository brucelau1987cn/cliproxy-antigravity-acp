// npm install --prefix <scratch-deps> playwright@1.58.2
// NODE_PATH=<scratch-deps>/node_modules node --test management-center/modelPolicyBrowser.test.cjs
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const {chromium}=require('playwright');
const web=path.join(__dirname,'../cmd/plugin/web');
for(const width of [390,1280])test(`model policy keyboard, save/readback and layout at ${width}px`,async()=>{
 const browser=await chromium.launch({headless:true,args:['--no-sandbox']});
 try{
 const page=await browser.newPage({viewport:{width,height:900}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
 let policy={mode:'all',allowlist:[],denylist:[]},saved;
 await page.route('https://cpa.test/**',async route=>{
  const url=new URL(route.request().url()),name=url.pathname.split('/').pop();
  if(url.pathname.startsWith('/v0/management/')){
   let data={};
   if(name==='status'&&!url.pathname.includes('/cli/'))data={bridge:{online:true,version:'fixture',active_requests:0},catalog:{models:['antigravity-acp/gemini-4-argon','antigravity-acp/gemini-'+ 'future-'.repeat(16)+'2029'],checked_at:'2026-01-01'},checked_at:'2026-01-01'};
   if(name==='accounts')data={accounts:[]};
   if(name==='model-policy'){if(route.request().method()==='POST'){policy=route.request().postDataJSON();saved=policy;}data={policy,invalid:false};}
   if(url.pathname.includes('/cli/'))data={status:'idle',installed:'1.5.7'};
   return route.fulfill({json:data});
  }
  const asset=name==='overview'?'index.html':name;
  if(!['index.html','app.js','cli.js','account-helpers.js','style.css','logo.svg'].includes(asset))return route.fulfill({status:404,body:''});
  return route.fulfill({body:fs.readFileSync(path.join(web,asset)),contentType:asset.endsWith('.js')?'application/javascript':asset.endsWith('.css')?'text/css':asset.endsWith('.svg')?'image/svg+xml':'text/html'});
 });
 await page.goto('https://cpa.test/overview');await page.fill('#management-key','fixture-admin');await page.click('#connect');await page.waitForFunction(()=>!document.querySelector('#policy-editor').disabled);
 const checkbox=page.locator('.model-select input').first();await checkbox.focus();await page.keyboard.press('Space');assert.equal(await checkbox.isChecked(),false);
 assert.equal(await checkbox.evaluate(e=>e===document.activeElement),true,'checkbox toggle lost keyboard focus');
 await page.click('#save-policy');await page.waitForFunction(()=>document.querySelector('#save-policy').disabled);assert.deepEqual(saved,{mode:'all',allowlist:[],denylist:['gemini-4-argon']});
 await page.click('#reload-policy');await page.waitForFunction(()=>!document.querySelector('#reload-policy').disabled);assert.equal(await checkbox.isChecked(),false);
 const layout=await page.evaluate(()=>({width:document.documentElement.clientWidth,scroll:document.documentElement.scrollWidth,buttons:[...document.querySelectorAll('#save-policy,#reload-policy')].map(e=>e.getBoundingClientRect().height)}));
 assert.ok(layout.scroll<=layout.width,JSON.stringify(layout));assert.ok(layout.buttons.every(h=>h>=44),JSON.stringify(layout));assert.deepEqual(errors,[]);
 }finally{await browser.close();}
});
