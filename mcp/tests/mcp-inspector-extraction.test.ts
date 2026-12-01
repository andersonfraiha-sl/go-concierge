import assert from 'node:assert/strict';
import { once } from 'node:events';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer, request as httpRequest, type IncomingMessage, type ServerResponse } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { CapabilityInspector } from '../src/mcp-capability-views/inspector.js';
import { CapabilityViewsServer } from '../src/mcp-capability-views/server.js';
import type { CapabilityExecution } from '../src/mcp-capability-views/types.js';

function createInspector() {
  const views = new Map([
    ['/mcp', { sourceIds: ['a', 'b'] }],
    ['/mcp/a', { sourceIds: ['a'] }],
    ['/mcp/b', { sourceIds: ['b'] }],
  ]);
  return new CapabilityInspector(() => ({ views, routes: new Map(), url: () => 'http://127.0.0.1:3336/mcp' }));
}

async function call(inspector: CapabilityInspector, path: string, method = 'GET') {
  let status = 0;
  let body = '';
  let headers: Record<string, string> = {};
  const response = {
    writeHead(code: number, values: Record<string, string>) { status = code; headers = values; },
    end(value: string) { body = value; },
  } as unknown as ServerResponse;
  const handled = await inspector.handle({ method } as IncomingMessage, response, new URL(path, 'http://localhost'));
  return { handled, status, headers, body };
}

test('inspector retém 50 traces, filtra por source da view e limpa o estado', async () => {
  const inspector = createInspector();
  for (let i = 0; i < 51; i++) {
    const execution: CapabilityExecution = {
      id: String(i), timestamp: '2026-01-01T00:00:00.000Z', view: '/mcp', sourceId: i % 2 ? 'b' : 'a',
      toolName: 'fixture', durationMs: 1, kind: 'fixture',
    };
    inspector.recordExecution(execution, { error: 'trace-' + i });
  }
  const all = JSON.parse((await call(inspector, '/api/executions')).body) as { executions: CapabilityExecution[] };
  assert.equal(all.executions.length, 50);
  assert.equal(all.executions[0]?.id, '1');
  const filtered = JSON.parse((await call(inspector, '/api/executions?view=/mcp/a')).body) as { executions: CapabilityExecution[] };
  assert.equal(filtered.executions.length, 25);
  assert.ok(filtered.executions.every(entry => entry.sourceId === 'a'));
  assert.equal((await call(inspector, '/api/execution?id=0')).status, 404);
  assert.equal((await call(inspector, '/api/execution?id=1&view=/mcp/a')).status, 404);
  const visible = await call(inspector, '/api/execution?id=1&view=/mcp/b');
  assert.equal(visible.status, 200);
  assert.equal(JSON.parse(visible.body).trace.error, 'trace-1');
  assert.equal((await call(inspector, '/api/executions?view=/mcp/inexistente')).status, 404);
  inspector.clear();
  assert.deepEqual(JSON.parse((await call(inspector, '/api/executions')).body).executions, []);
  assert.equal((await call(inspector, '/api/execution?id=1')).status, 404);
});

test('inspector mantém HTML, métodos e rotas desconhecidas', async () => {
  const inspector = createInspector();
  await inspector.load();
  const root = await call(inspector, '/');
  assert.equal(root.status, 200);
  assert.match(root.headers['content-type']!, /^text\/html/);
  assert.match(root.body, /<html/i);
  const denied = await call(inspector, '/api/views', 'POST');
  assert.equal(denied.status, 405);
  assert.equal(denied.headers.allow, 'GET');
  assert.equal((await call(inspector, '/mcp')).handled, false);
  inspector.clear();
  assert.equal((await call(inspector, '/')).body, '');
});

test('falha de escuta limpa o estado e permite reiniciar com proteções intactas', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-inspector-lifecycle-'));
  const blocker = createServer();
  let blockerListening = false;
  let server: CapabilityViewsServer | undefined;
  try {
    const path = join(directory, 'openapi.json');
    await writeFile(path, JSON.stringify({ openapi: '3.0.3', info: { title: 'fixture', version: '1' }, paths: {} }));
    blocker.listen(0, '127.0.0.1');
    await once(blocker, 'listening');
    blockerListening = true;
    const address = blocker.address();
    assert.ok(address && typeof address !== 'string');
    server = new CapabilityViewsServer({
      sources: [{ id: 'fixture', hierarchy: { domain: 'fixture' }, openapiPath: path, upstreamBaseUrl: 'http://127.0.0.1' }],
      requestTokenVerifier: { async verify(token) { return { token, scopes: [], claims: {} }; } },
      host: '127.0.0.1', port: address.port,
    });
    await assert.rejects(server.start(), (error: unknown) => (error as NodeJS.ErrnoException).code === 'EADDRINUSE');
    assert.equal(server.registry, undefined);
    assert.deepEqual(server.viewPaths, []);
    assert.throws(() => server!.url, /não está em execução/);
    await new Promise<void>(resolve => blocker.close(() => resolve()));
    blockerListening = false;
    await server.start();
    assert.equal((await fetch(server.inspectorUrl)).status, 200);
    assert.equal((await fetch(server.inspectorUrl, { headers: { origin: 'http://example.com' } })).status, 403);
    const invalidHostStatus = await new Promise<number>((resolve, reject) => {
      const request = httpRequest(server!.inspectorUrl, { headers: { host: 'example.com' } }, response => { response.resume(); resolve(response.statusCode!); });
      request.on('error', reject);
      request.end();
    });
    assert.equal(invalidHostStatus, 403);
    await server.close();
    await server.start();
    assert.equal((await fetch(new URL('/api/views', server.url))).status, 200);
  } finally {
    await server?.close();
    if (blockerListening) await new Promise<void>(resolve => blocker.close(() => resolve()));
    await rm(directory, { recursive: true });
  }
});
