// Real Chromium, actual static modules, simulated HTTP boundary (NOT an official Google catalog test).
// NODE_PATH=<scratch-deps>/node_modules node --test management-center/modelPolicyBrowser.test.cjs
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const {chromium}=require('playwright');
const web=path.join(__dirname,'../cmd/plugin/web');
const A='antigravity-acp/gemini-4-argon',B='antigravity-acp/gemini-'+ 'future-'.repeat(16)+'2029';
for(const width of [320,390,1280])test(`catalog-only policy, keyboard, scoped bulk, persistence, CSP and touch layout at ${width}px (HTTP fixtures)`,async()=>{
 const browser=await chromium.launch({headless:true,args:['--no-sandbox']});
 try{
 const page=await browser.newPage({viewport:{width,height:900}}),errors=[],violations=[];
 page.on('pageerror',e=>errors.push(e.message));page.on('console',msg=>{if(msg.text().includes('Content Security Policy'))violations.push(msg.text());});
 let policy={mode:'all',allowlist:[],denylist:['gemini-retired-'+ 'stale-'.repeat(20)]},saved,catalogFail=false,refreshes=0;
 await page.route('https://cpa.test/**',async route=>{
  const url=new URL(route.request().url()),name=url.pathname.split('/').pop();
  if(url.pathname.startsWith('/v0/management/')){
   let data={};
   if(name==='status'&&!url.pathname.includes('/cli/'))data={plugin_version:'fixture',bridge:{online:true,version:'fixture',active_requests:0},catalog:{models:[A],checked_at:'2026-01-01'},checked_at:'2026-01-01'};
   if(url.pathname.endsWith('/models/refresh')){refreshes++;if(catalogFail)return route.fulfill({status:502,json:{error:'No OAuth account (HTTP fixture)',catalog:{models:[A],checked_at:'2026-01-01'}}});data={catalog:{models:[A,B],checked_at:'2026-01-02'}};}
   if(name==='accounts')data={accounts:[]};
   if(name==='model-policy'){if(route.request().method()==='POST'){policy=route.request().postDataJSON();saved=policy;}data={policy,invalid:false};}
   if(url.pathname.includes('/cli/'))data={status:'idle',installed:'fixture'};
   return route.fulfill({json:data});
  }
  const asset=name==='overview'?'index.html':name;
  if(!['index.html','app.js','cli.js','account-helpers.js','style.css','logo.svg'].includes(asset))return route.fulfill({status:404,body:''});
  return route.fulfill({body:fs.readFileSync(path.join(web,asset)),headers:{'Content-Security-Policy':"default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'"},contentType:asset.endsWith('.js')?'application/javascript':asset.endsWith('.css')?'text/css':asset.endsWith('.svg')?'image/svg+xml':'text/html'});
 });
 async function connect(){await page.fill('#management-key','fixture-admin');await page.click('#connect');await page.waitForFunction(()=>!document.querySelector('#policy-editor').disabled);}
 await page.goto('https://cpa.test/overview');await connect();assert.equal(refreshes,1);assert.equal(await page.locator('.model-select input').count(),2);
 const checkbox=page.locator('.model-select input').first();await checkbox.focus();await page.keyboard.press('Space');assert.equal(await checkbox.isChecked(),true);
 assert.equal(await checkbox.evaluate(e=>e===document.activeElement),true,'checkbox toggle lost keyboard focus');
 assert.equal(await page.locator('#policy-stale button').isEnabled(),true,'stale record must be removable after loading');
 await page.fill('#model-search','argon');await page.click('#policy-clear-view');assert.equal(await checkbox.isChecked(),false);
 await page.selectOption('#policy-mode','allowlist');await page.click('#policy-select-view');assert.equal(await checkbox.isChecked(),true);
 await page.click('#save-policy');await page.waitForFunction(()=>document.querySelector('#save-policy').disabled);
 assert.deepEqual(saved,{mode:'allowlist',allowlist:['gemini-4-argon'],denylist:['gemini-retired-'+ 'stale-'.repeat(20)]});
 await page.click('#reload-policy');await page.waitForFunction(()=>!document.querySelector('#reload-policy').disabled);assert.equal(await checkbox.isChecked(),true);
 await page.fill('#model-search','');await page.reload();await connect();assert.equal(await page.locator('#policy-mode').inputValue(),'allowlist');assert.equal(await page.locator('.model-select input').first().isChecked(),true);
 const layout=await page.evaluate(()=>({width:document.documentElement.clientWidth,scroll:document.documentElement.scrollWidth,targets:[...document.querySelectorAll('#save-policy,#reload-policy,#policy-select-view,#policy-clear-view,#refresh-models,#policy-stale button,.model-row button,.model-select')].map(e=>({label:e.textContent,height:e.getBoundingClientRect().height}))}));
 assert.ok(layout.scroll<=layout.width,JSON.stringify(layout));assert.ok(layout.targets.every(e=>e.height>=44),JSON.stringify(layout));
 catalogFail=true;await page.click('#refresh-models');await page.waitForFunction(()=>!document.querySelector('#catalog-error').hidden);assert.equal(await page.locator('#login-panel').isVisible(),false);assert.match(await page.locator('#catalog-error').textContent(),/OAuth/);assert.equal(await page.locator('#save-policy').isDisabled(),true);
 catalogFail=false;await page.click('#refresh-models');await page.waitForFunction(()=>!document.querySelector('#policy-editor').disabled);assert.equal(await page.locator('.model-select input').first().isChecked(),true);
 assert.deepEqual(errors,[]);assert.deepEqual(violations,[]);
 }finally{await browser.close();}
});
