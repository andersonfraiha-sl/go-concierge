import { AsyncLocalStorage } from 'node:async_hooks';
import { randomUUID } from 'node:crypto';
import { FastMCP } from '@prefecthq/fastmcp-ts/server';
import type { CallToolResult } from '@modelcontextprotocol/server';
import { isCredentialKey, tracePreview, type InspectorTrace } from '../inspector-trace.js';
import { configuredHeaderEnv, isReservedHeader } from './config.js';
import { redactSecrets } from './upstream.js';
import type { CapabilityExecution, ExecutionState, LoadedSource, RouteMetadata, RuntimeContext } from './types.js';

function redactValue(input: unknown, secrets: string[], preserveContentTypes = false): unknown {
  const redact = (value: unknown, contentItem = false, root = false): unknown => {
    if (typeof value === 'string') {
      try {
        const parsed: unknown = JSON.parse(value);
        if (parsed && typeof parsed === 'object') {
          const sanitized = redact(parsed);
          return JSON.stringify(parsed) !== JSON.stringify(sanitized) ? JSON.stringify(sanitized) : value;
        }
      } catch {}
      return redactSecrets(value, secrets);
    }
    if (Array.isArray(value)) return value.map(item => redact(item));
    if (value && typeof value === 'object') return Object.fromEntries(Object.entries(value).map(([key, item]) => {
      if (preserveContentTypes && contentItem && key === 'type' && ['text', 'image', 'audio', 'resource', 'resource_link'].includes(String(item))) return [key, item];
      if (preserveContentTypes && root && key === 'content' && Array.isArray(item)) return [key, item.map(block => redact(block, true))];
      return [key, redact(item)];
    }));
    return value;
  };
  return redact(input, false, true);
}

export function registerOperationExecution(server: FastMCP, source: LoadedSource, routes: Map<string, RouteMetadata>, runtime: AsyncLocalStorage<RuntimeContext>, execution: AsyncLocalStorage<ExecutionState>, recordExecution: (entry: CapabilityExecution, trace: InspectorTrace) => void): void {
  server.use({
    onCallTool: async (context, next) => {
      const request = context.request as { name: string; arguments?: Record<string, unknown> };
      const route = routes.get(request.name);
      const args = request.arguments ?? {};
      const runtimeContext = runtime.getStore();
      const routeSecrets = Object.values(route?.upstreamHeaders ?? {});
      const secrets = [...new Set([...(runtimeContext?.secrets ?? []), ...routeSecrets])];
      const state: ExecutionState = { kind: 'tool_error', trace: {} };
      const started = performance.now();
      if (route) state.trace.route = { method: route.capability.execution.method, path: route.capability.execution.path };
      state.trace.arguments = tracePreview(args, secrets);
      const finish = () => {
        if (!route) return;
        recordExecution({
          id: randomUUID(),
          timestamp: new Date().toISOString(),
          view: runtimeContext?.viewPath ?? '/mcp',
          sourceId: route.capability.source.id,
          toolName: request.name,
          durationMs: Math.round(performance.now() - started),
          kind: state.kind,
          ...(typeof state.status === 'number' ? { status: state.status } : {}),
          ...(state.errorCode ? { errorCode: state.errorCode } : {}),
        }, redactValue(state.trace, secrets) as InspectorTrace);
      };
      const invoke = () => execution.run(state, async () => {
        try {
          const validation = route?.validate(args);
          if (!route || !validation?.valid || route.pathArguments.some(name => ['.', '..'].includes(String(args[name])))) {
            state.kind = 'argument_error';
            const result = { isError: true, content: [{ type: 'text' as const, text: 'Argumentos inválidos: ' + (validation?.errorMessage ?? 'parâmetro de path inseguro') }] };
            state.trace.result = tracePreview(result, secrets);
            return result;
          }
          if (route.missingRequiredHeaders.length) {
            state.kind = 'auth_error';
            state.errorCode = 'SOURCE_HEADER_NOT_CONFIGURED';
            state.trace.error = state.errorCode;
            const result = { isError: true, content: [{ type: 'text' as const, text: 'Configure a variável ' + route.missingRequiredHeaders.join(', ') + ' no servidor MCP para executar esta tool.' }] };
            state.trace.result = tracePreview(result, secrets);
            return result;
          }
          for (const [alias, original] of route.argumentAliases) {
            if (!Object.hasOwn(args, alias)) continue;
            args[original] = args[alias];
            delete args[alias];
          }
          const handler = source.config.handlers?.[route.capability.execution.method + ' ' + route.capability.execution.path];
          const execute = async (headers: Record<string, string> = {}) => {
            const supplied = new Map<string, string>();
            for (const [name, value] of Object.entries(headers)) {
              if (!/^[a-zA-Z0-9-]+$/.test(name) || isReservedHeader(name) || configuredHeaderEnv(source.config, name) || typeof value !== 'string' || /[\r\n]/.test(value) || supplied.has(name.toLowerCase())) throw new Error('Header de handler inválido');
              supplied.set(name.toLowerCase(), value);
            }
            const missing = route.requiredPreparedHeaders.filter(name => !supplied.get(name.toLowerCase())?.trim());
            if (missing.length) {
              state.kind = 'tool_error';
              state.errorCode = 'HANDLER_HEADER_NOT_PREPARED';
              state.trace.error = state.errorCode;
              return { isError: true, content: [{ type: 'text' as const, text: 'Handler não preparou os headers obrigatórios: ' + missing.join(', ') }] };
            }
            const current = runtime.getStore();
            if (!current) throw new Error('REQUEST_AUTH_CONTEXT_MISSING');
            const headerSecrets = Object.entries(headers).filter(([name]) => isCredentialKey(name)).map(([, value]) => value);
            const callSecrets = [...new Set([...current.secrets, ...headerSecrets])];
            secrets.push(...headerSecrets);
            return runtime.run({ ...current, secrets: callSecrets, upstreamHeaders: { ...current.upstreamHeaders, ...headers } }, async () => await next() as CallToolResult);
          };
          let result: CallToolResult;
          if (handler) {
            try {
              const raw = await handler({ arguments: args, execute });
              result = redactValue(raw, secrets, true) as CallToolResult;
            } catch { throw new Error('Falha ao executar handler da operação'); }
          } else result = await execute();
          state.trace.result = tracePreview(result, secrets);
          if (result.isError && state.kind === 'http_response') state.kind = 'tool_error';
          return result;
        } catch (error) {
          state.trace.error = state.errorCode ?? 'TOOL_EXECUTION_ERROR';
          throw error;
        } finally { finish(); }
      });
      const callContext = runtimeContext && route
        ? { ...runtimeContext, secrets: [...secrets], upstreamHeaders: route.upstreamHeaders }
        : runtimeContext;
      return callContext ? runtime.run(callContext, invoke) : invoke();
    },
  });
}
