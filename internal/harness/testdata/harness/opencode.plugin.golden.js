// managed by kei harness sync
import { spawn } from 'node:child_process';
const report = (payload) => {
  try {
    const child = spawn('kei-proxy', ['hook', 'opencode'], { stdio: ['pipe', 'ignore', 'ignore'] });
    child.on('error', () => {});
    child.stdin.on('error', () => {});
    child.stdin.end(JSON.stringify(payload));
  } catch {}
};
const sessionEvents = { 'session.created': 'SessionStart', 'session.idle': 'Stop', 'session.deleted': 'SessionEnd' };
const replies = { once: 'approved', always: 'approved', reject: 'denied' };
const asks = new Map();
const remember = (map, key, value) => {
  if (!key) return;
  if (map.size >= 256 && !map.has(key)) map.delete(map.keys().next().value);
  map.set(key, value);
};
const callKey = (sessionID, callID) => JSON.stringify([sessionID, callID]);
const onV1Event = (event) => {
  const lifecycle = sessionEvents[event?.type];
  if (lifecycle) { const p = event.properties ?? {}; void report({ hook_event_name: lifecycle, session_id: p.info?.id ?? p.sessionID }); return; }
  if (event?.type !== 'permission.replied') return;
  const p = event.properties ?? {};
  const ask = asks.get(p.permissionID);
  if (!ask) return;
  asks.delete(p.permissionID);
  void report({ phase: 'permission_reply', tool_name: ask.tool_name, session_id: p.sessionID, tool_use_id: ask.tool_use_id, native_decision: replies[p.response] ?? 'unknown' });
};
const KeiAudit = async () => ({
  'tool.execute.before': async (input, output) => { void report({ phase: 'pre', tool_name: input?.tool, session_id: input?.sessionID, tool_use_id: input?.callID, tool_input: output?.args }); },
  'tool.execute.after': async (input) => { void report({ phase: 'post', tool_name: input?.tool, session_id: input?.sessionID, tool_use_id: input?.callID, tool_input: input?.args }); },
  'permission.ask': async (input, output) => { remember(asks, input?.id, { tool_name: input?.type, tool_use_id: input?.callID }); void report({ phase: 'ask', tool_name: input?.type, session_id: input?.sessionID, tool_use_id: input?.callID, native_decision: output?.status }); },
  event: async (input) => { try { onV1Event(input?.event); } catch {} },
});
const v2EventTypes = ['session.created', 'session.idle', 'session.deleted', 'permission.asked', 'permission.replied'];
const onV2Event = (event) => {
  const data = event?.data ?? {};
  const lifecycle = sessionEvents[event?.type];
  if (lifecycle) { void report({ hook_event_name: lifecycle, session_id: data.sessionID }); return; }
  if (event?.type === 'permission.asked') {
    const source = data.source;
    if (source?.type === 'tool') remember(asks, data.id, { tool_name: data.action, session_id: data.sessionID, tool_use_id: source.id });
    return;
  }
  if (event?.type !== 'permission.replied') return;
  const ask = asks.get(data.requestID);
  if (!ask) return;
  asks.delete(data.requestID);
  void report({ phase: 'permission_reply', tool_name: ask.tool_name, session_id: data.sessionID, tool_use_id: ask.tool_use_id, native_decision: replies[data.reply] ?? 'unknown' });
};
const setupV2 = async (ctx) => {
  const calls = new Map();
  const controller = new AbortController();
  await ctx.tool.hook('execute.before', (event) => {
    remember(calls, callKey(event.sessionID, event.id), event.tool);
    void report({ phase: 'pre', tool_name: event.tool, session_id: event.sessionID, tool_use_id: event.id, tool_input: event.input });
  });
  await ctx.tool.hook('execute.after', (event) => {
    void report({ phase: 'post', tool_name: event.tool, session_id: event.sessionID, tool_use_id: event.id, tool_input: event.input, execution_outcome: event.status === 'completed' ? 'success' : event.status === 'error' ? 'error' : undefined });
    calls.delete(callKey(event.sessionID, event.id));
  });
  await ctx.permission.hook('evaluate', (event) => {
    if (event.source?.type !== 'tool') return;
    const key = callKey(event.sessionID, event.source.id);
    const tool = calls.get(key) ?? event.action;
    void report({ phase: 'ask', tool_name: tool, session_id: event.sessionID, tool_use_id: event.source.id, native_decision: event.effect });
  });
  void (async () => {
    try {
      for await (const event of ctx.event.subscribe({ types: v2EventTypes, signal: controller.signal })) {
        try { onV2Event(event); } catch {}
      }
    } catch {}
  })();
  return () => controller.abort();
};
export default {
  id: 'kei.opencode-audit',
  server: KeiAudit,
  setup: setupV2,
};
