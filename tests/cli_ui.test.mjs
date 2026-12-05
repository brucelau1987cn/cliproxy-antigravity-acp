import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const elements = new Map();
function element(tag = 'div') {
 return {tagName:tag, children:[], textContent:'', disabled:false, listeners:{}, attributes:{}, append(...kids){this.children.push(...kids);}, setAttribute(k,v){this.attributes[k]=v;}, addEventListener(k,v){this.listeners[k]=v;}, before(k){this.inserted=k;}, replaceChildren(...kids){this.children=kids;}};
}
const anchor=element(); elements.set('accounts-panel',anchor);
const document={createElement:element, getElementById(id){return elements.get(id) || null;}};
// Capture ID assignment in a tiny DOM boundary; actual Chromium is exercised separately.
const create=document.createElement;
document.createElement=function(tag){const el=create(tag);Object.defineProperty(el,'id',{set(v){elements.set(v,el);},get(){return [...elements].find(([,v])=>v===el)?.[0];}});return el;};
const timers=[];
const context=vm.createContext({document, setInterval(fn){timers.push(fn);}, clearInterval(){}, console});
const source=fs.readFileSync(new URL('../cmd/plugin/web/cli.js',import.meta.url),'utf8').replace('export function setupCLI','function setupCLI');
vm.runInContext(source+'\nglobalThis.setupCLI=setupCLI;',context);
let connected=false;
const calls=[];
let state={current_version:'1.5.7',available_version:'1.5.24',previous_version:'1.5.6',state:'idle'};
const request=async(path,method,body)=>{calls.push({path,method,body});return state;};
const action=async(fn)=>fn();
context.setupCLI({request,action,connected:()=>connected});
assert.equal(elements.get('cli-check').disabled,true);
connected=true;
await timers[0]();
assert.equal(elements.get('cli-current').textContent,'1.5.7');
assert.equal(elements.get('cli-check').disabled,false);
await elements.get('cli-check').listeners.click();
assert.equal(calls.at(-1).path,'/cli/check');
assert.equal(calls.at(-1).method,'POST');
await elements.get('cli-update').listeners.click();
assert.equal(calls.at(-1).path,'/cli/update');
state={...state,state:'updating'};
await timers[0]();
assert.equal(elements.get('cli-update').disabled,true);
connected=false;
await timers[0]();
assert.equal(elements.get('cli-check').disabled,true);
console.log('CLI UI behavior: PASS');
