export const ACP_CHANNEL = 'antigravity-acp-management-v1';

export function resolveACPAction(action: unknown) {
  if (action === 'status') {
    return { method: 'GET' as const, path: '/v0/management/plugins/antigravity-acp/status' };
  }
  if (action === 'refresh-models') {
    return {
      method: 'POST' as const,
      path: '/v0/management/plugins/antigravity-acp/models/refresh',
    };
  }
  const routes: Record<string, { method: 'GET' | 'POST'; path: string }> = {
    'cli-status': {method:'GET',path:'/cli/status'},
    'cli-check': {method:'POST',path:'/cli/check'},
    'cli-update': {method:'POST',path:'/cli/update'},
    'cli-rollback': {method:'POST',path:'/cli/rollback'},
    'model-policy': { method: 'GET', path: '/model-policy' },
    'save-model-policy': { method: 'POST', path: '/model-policy' },
    'prompt-rules': { method: 'GET', path: '/prompt-rules' },
    'save-prompt-rules': { method: 'POST', path: '/prompt-rules' },
    'save-settings': { method: 'POST', path: '/settings' },
    accounts: { method: 'GET', path: '/accounts' },
    'refresh-account': { method: 'POST', path: '/accounts/refresh' },
    'select-account': { method: 'POST', path: '/accounts/select' },
    'rename-account': { method: 'POST', path: '/accounts/rename' },
    'delete-account': { method: 'POST', path: '/accounts/delete' },
    'oauth-start': { method: 'POST', path: '/oauth/start' },
    'oauth-status': { method: 'POST', path: '/oauth/status' },
    'oauth-complete': { method: 'POST', path: '/oauth/complete' },
    'oauth-cancel': { method: 'POST', path: '/oauth/cancel' },
  };
  if (typeof action !== 'string' || !Object.prototype.hasOwnProperty.call(routes, action)) return null;
  return {
    ...routes[action],
    path: '/v0/management/plugins/antigravity-acp' + routes[action].path,
  };
}

export function isACPFrameMessage(
  pluginID: string,
  source: unknown,
  frame: unknown,
  origin: string,
  expectedOrigin: string
) {
  return (
    pluginID === 'antigravity-acp' && frame != null && source === frame && origin === expectedOrigin
  );
}

export function resolveACPPayload(action: unknown, value: unknown) {
  if (action === 'status' || action === 'refresh-models' || action === 'accounts' || action === 'prompt-rules' || action === 'model-policy' || action === 'cli-status') return undefined;
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  const input = value as Record<string, unknown>;
  if (action === 'cli-check' || action === 'cli-update' || action === 'cli-rollback') return Object.keys(input).length === 0 ? {} : null;
  if (action === 'save-model-policy') {
    if (Object.keys(input).length !== 3 || Object.keys(input).some(key => !['mode','allowlist','denylist'].includes(key))) return null;
    if (input.mode !== 'all' && input.mode !== 'allowlist') return null;
    const validList = (list: unknown): list is string[] => Array.isArray(list) && list.length <= 100 && list.every(id => typeof id === 'string' && /^(antigravity-acp\/)?gemini-[A-Za-z0-9][A-Za-z0-9._-]{0,151}$/.test(id));
    if (!validList(input.allowlist) || !validList(input.denylist) || JSON.stringify(input).length > 16384) return null;
    return {mode:input.mode,allowlist:input.allowlist,denylist:input.denylist};
  }
  if (action === 'save-prompt-rules') {
    if (Object.keys(input).some((key) => !['rules', 'revision'].includes(key))) return null;
    if (typeof input.revision !== 'string' || !input.rules || typeof input.rules !== 'object' || Array.isArray(input.rules)) return null;
    return { rules: input.rules, revision: input.revision };
  }
  if (action === 'save-settings') {
    if (Object.keys(input).length !== 1 || typeof input.native_web !== 'boolean') return null;
    return { native_web: input.native_web };
  }
  const fields =
    action === 'oauth-start'
      ? ['label']
      : action === 'rename-account'
        ? ['id', 'label']
        : action === 'oauth-complete'
          ? ['id', 'code']
          : ['id'];
  if (Object.keys(input).some((key) => !fields.includes(key))) return null;
  const body: Record<string, string> = {};
  for (const key of fields) {
    if (action === 'oauth-status' && input[key] === undefined) continue;
    const v = input[key];
    if (typeof v !== 'string' || v.length > (key === 'code' ? 8192 : 160)) return null;
    body[key] = v;
  }
  return body;
}
