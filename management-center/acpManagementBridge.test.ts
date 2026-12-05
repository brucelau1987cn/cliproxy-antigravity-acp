import { describe, expect, test } from 'bun:test';
import { isACPFrameMessage, resolveACPAction, resolveACPPayload } from '../src/features/plugins/acpManagementBridge';
describe('ACP management frame bridge', () => {
  test('only exposes fixed management operations', () => {
    expect(resolveACPAction('status')?.method).toBe('GET');
    expect(resolveACPAction('refresh-models')?.method).toBe('POST');
    for (const input of ['config', 'chat', 'https://evil.test', null, {}])
      expect(resolveACPAction(input)).toBeNull();
  });
  test('requires the selected ACP frame and its origin', () => {
    const frame = {};
    expect(
      isACPFrameMessage('antigravity-acp', frame, frame, 'https://cpa.test', 'https://cpa.test')
    ).toBe(true);
    expect(isACPFrameMessage('other', frame, frame, 'https://cpa.test', 'https://cpa.test')).toBe(
      false
    );
    expect(
      isACPFrameMessage('antigravity-acp', {}, frame, 'https://cpa.test', 'https://cpa.test')
    ).toBe(false);
    expect(
      isACPFrameMessage('antigravity-acp', frame, frame, 'https://evil.test', 'https://cpa.test')
    ).toBe(false);
    expect(
      isACPFrameMessage('antigravity-acp', null, null, 'https://cpa.test', 'https://cpa.test')
    ).toBe(false);
  });
});

test('account actions accept only their bounded payload', () => {
 expect(resolveACPAction('oauth-complete')?.path).toEndWith('/oauth/complete');
 expect(resolveACPPayload('oauth-complete',{id:'login_test',code:'test'})).toEqual({id:'login_test',code:'test'});
 expect(resolveACPPayload('oauth-complete',{id:'test',code:'x'.repeat(8193)})).toBeNull();
 expect(resolveACPPayload('select-account',{id:'test',url:'https://evil.test'})).toBeNull();
 expect(resolveACPPayload('oauth-status',{})).toEqual({});
});

test('native web settings accepts only a boolean switch', () => {
 expect(resolveACPAction('save-settings')?.path).toEndWith('/settings');
 expect(resolveACPPayload('save-settings',{native_web:true})).toEqual({native_web:true});
 expect(resolveACPPayload('save-settings',{native_web:false})).toEqual({native_web:false});
 expect(resolveACPPayload('save-settings',{native_web:'true'})).toBeNull();
 expect(resolveACPPayload('save-settings',{native_web:true,url:'https://example.com'})).toBeNull();
});

test('CLI actions are fixed and accept empty payloads only', () => {
 for(const action of ['cli-status','cli-check','cli-update','cli-rollback']) {
  expect(resolveACPAction(action)?.path).toBe('/v0/management/plugins/antigravity-acp/cli/'+action.replace('cli-',''));
  expect(resolveACPAction(action)?.method).toBe(action==='cli-status'?'GET':'POST');
 }
 expect(resolveACPPayload('cli-status',undefined)).toBeUndefined();
 for(const action of ['cli-check','cli-update','cli-rollback']) {
  expect(resolveACPPayload(action,{})).toEqual({});
  expect(resolveACPPayload(action,{url:'https://evil.test'})).toBeNull();
 }
});

test('model policy uses bounded authenticated relay payloads', () => {
 expect(resolveACPAction('model-policy')).toEqual({method:'GET',path:'/v0/management/plugins/antigravity-acp/model-policy'});
 expect(resolveACPAction('save-model-policy')?.method).toBe('POST');
 expect(resolveACPPayload('model-policy',undefined)).toBeUndefined();
 const value={mode:'allowlist',allowlist:['gemini-4-argon'],denylist:[]};
 expect(resolveACPPayload('save-model-policy',value)).toEqual(value);
 expect(resolveACPPayload('save-model-policy',{mode:'allowlist',allowlist:[],denylist:[]})).toEqual({mode:'allowlist',allowlist:[],denylist:[]});
 for(const invalid of [{...value,mode:'typo'},{...value,allowlist:['claude-x']},{...value,denylist:['gemini-x/path']},{...value,allowlist:Array(101).fill('gemini-x')},{...value,url:'https://evil.test'}]) expect(resolveACPPayload('save-model-policy',invalid)).toBeNull();
});

 test("prompt rules use authenticated relay", () => {
  expect(resolveACPAction("prompt-rules")?.method).toBe("GET");
  expect(resolveACPAction("save-prompt-rules")?.path).toBe("/v0/management/plugins/antigravity-acp/prompt-rules");
  expect(resolveACPPayload("save-prompt-rules", {rules:{words:[]},revision:"fixture"})).toEqual({rules:{words:[]},revision:"fixture"});
  expect(resolveACPPayload("save-prompt-rules", {rules:[],revision:"fixture"})).toBeNull();
 });
