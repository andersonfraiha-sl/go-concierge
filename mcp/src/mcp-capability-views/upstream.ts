import { AsyncLocalStorage } from 'node:async_hooks';
import { isCredentialKey, tracePreview } from '../inspector-trace.js';
import type { ExecutionState, LoadedSource, RuntimeContext } from './types.js';

export function redactSecrets(value: string, secrets: string[]): string {
  return [...secrets].filter(Boolean).sort((left, right) => right.length - left.length).reduce((text, secret) => text.replaceAll(secret, '[OCULTO]'), value);
}

function targetUrl(input: Parameters<typeof fetch>[0], baseUrl: URL): URL {
  const target = new URL(input instanceof Request ? input.url : String(input), baseUrl);
  const basePath = baseUrl.pathname.replace(/\/$/, '');
  if (target.origin !== baseUrl.origin || !(target.pathname === basePath || target.pathname.startsWith(basePath + '/'))) throw new Error('UPSTREAM_TARGET_INVALID');
  return target;
}

export async function fetchUpstream(input: Parameters<typeof fetch>[0], init: RequestInit | undefined, source: LoadedSource, runtime: AsyncLocalStorage<RuntimeContext>, execution: AsyncLocalStorage<ExecutionState>, timeoutMs: number, maxBytes: number): Promise<Response> {
  const request = runtime.getStore();
  if (!request?.accessToken) throw new Error('REQUEST_AUTH_CONTEXT_MISSING');
  const url = targetUrl(input, source.baseUrl);
  const timeoutSignal = AbortSignal.timeout(timeoutMs);
  const signals = [timeoutSignal, request.signal, ...(init?.signal ? [init.signal] : [])];
  const state = execution.getStore();
  if (state) {
    const safeUrl = new URL(url);
    for (const key of safeUrl.searchParams.keys()) if (isCredentialKey(key)) safeUrl.searchParams.set(key, '[OCULTO]');
    const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
    state.trace.request = {
      method: init?.method ?? (input instanceof Request ? input.method : 'GET'),
      url: tracePreview(safeUrl.href, request.secrets).value as string,
      path: tracePreview(url.pathname, request.secrets).value as string,
      query: tracePreview(Object.fromEntries(url.searchParams), request.secrets),
      headers: tracePreview(Object.fromEntries(['content-type', 'accept'].filter(name => headers.has(name)).map(name => [name, headers.get(name)!])), request.secrets).value as Record<string, string>,
      body: tracePreview(typeof init?.body === 'string' ? init.body : null, request.secrets),
    };
  }
  try {
    const upstream = await fetch(url, { ...init, signal: AbortSignal.any(signals), redirect: 'manual' });
    if (state) {
      state.status = upstream.status;
      state.kind = upstream.ok ? 'http_response' : 'http_error';
    }
    const contentType = redactSecrets(upstream.headers.get('content-type') ?? 'text/plain; charset=utf-8', request.secrets);
    const statusText = redactSecrets(upstream.statusText, request.secrets);
    if (state) state.trace.response = { status: upstream.status, headers: tracePreview({ 'content-type': contentType }, request.secrets).value as Record<string, string> };
    const declaredSize = Number(upstream.headers.get('content-length'));
    if (Number.isFinite(declaredSize) && declaredSize > maxBytes) {
      await upstream.body?.cancel();
      throw new Error('UPSTREAM_RESPONSE_TOO_LARGE');
    }
    const chunks: Uint8Array[] = [];
    let size = 0;
    if (upstream.body) {
      const reader = upstream.body.getReader();
      try {
        while (true) {
          const chunk = await reader.read();
          if (chunk.done) break;
          size += chunk.value.byteLength;
          if (size > maxBytes) {
            await reader.cancel();
            throw new Error('UPSTREAM_RESPONSE_TOO_LARGE');
          }
          chunks.push(chunk.value);
        }
      } finally { reader.releaseLock(); }
    }
    const rawBody = Buffer.concat(chunks).toString('utf8');
    const body = Buffer.from(redactSecrets(rawBody, request.secrets));
    if (state?.trace.response) state.trace.response.body = tracePreview(body.toString('utf8'), request.secrets);
    if (!upstream.ok && state) {
      try {
        const payload = JSON.parse(body.toString('utf8'));
        const code = payload?.error?.code;
        if (typeof code === 'string' && /^[A-Z0-9_]{1,80}$/.test(code)) state.errorCode = code;
      } catch {}
    }
    return new Response([204, 205, 304].includes(upstream.status) ? null : body, {
      status: upstream.status,
      statusText,
      headers: { 'content-type': contentType },
    });
  } catch (error) {
    if (state) {
      state.kind = 'transport_error';
      state.errorCode = error instanceof Error && error.message === 'UPSTREAM_RESPONSE_TOO_LARGE' ? error.message : error instanceof Error && error.message === 'UPSTREAM_TARGET_INVALID' ? error.message : 'UPSTREAM_CONNECTION_ERROR';
      state.trace.error = state.errorCode;
    }
    if (request.signal.aborted) throw new Error('UPSTREAM_REQUEST_ABORTED');
    if (error instanceof Error && ['UPSTREAM_RESPONSE_TOO_LARGE', 'UPSTREAM_TARGET_INVALID'].includes(error.message)) throw error;
    throw new Error('UPSTREAM_CONNECTION_ERROR');
  }
}
