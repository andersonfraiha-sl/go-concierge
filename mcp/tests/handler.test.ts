import assert from 'node:assert/strict';
import { AsyncLocalStorage } from 'node:async_hooks';
import { once } from 'node:events';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import type { CallToolResult } from '@modelcontextprotocol/server';
import type { FastMCP } from '@prefecthq/fastmcp-ts/server';
import type { InspectorTrace } from '../src/inspector-trace.js';
import { registerOperationExecution } from '../src/mcp-capability-views/execution.js';
import { CapabilityViewsServer } from '../src/mcp-capability-views/server.js';
import type { CapabilitySourceConfig, ExecutionState, LoadedSource, OperationHandler, RouteMetadata, RuntimeContext } from '../src/mcp-capability-views/types.js';
import { connectMcpCatalog } from './catalog-client.js';

function fixture(handler: OperationHandler) {
  const runtime = new AsyncLocalStorage<RuntimeContext>();
  const execution = new AsyncLocalStorage<ExecutionState>();
  const traces: InspectorTrace[] = [];
  let middleware!: (context: { request: { name: string; arguments: Record<string, unknown> } }, next: () => Promise<CallToolResult>) => Promise<unknown>;
  const server = { use(value: { onCallTool: typeof middleware }) { middleware = value.onCallTool; } } as unknown as FastMCP;
  const source = { config: { handlers: { 'GET /items': handler }, headerEnv: { 'x-configured': 'SECRET' } } } as unknown as LoadedSource;
  const route = {
    capability: { source: { id: 'fixture' }, execution: { method: 'GET', path: '/items' } },
    argumentAliases: new Map(), pathArguments: [], missingRequiredHeaders: [], requiredPreparedHeaders: [], upstreamHeaders: {},
    validate: () => ({ valid: true }),
  } as unknown as RouteMetadata;
  registerOperationExecution(server, source, new Map([['items', route]]), runtime, execution, (_entry, trace) => traces.push(trace));
  const call = (args: Record<string, unknown>, next: () => Promise<CallToolResult>) => runtime.run(
    { accessToken: 'bearer-secret', secrets: ['bearer-secret'], signal: new AbortController().signal, viewPath: '/mcp' },
    () => middleware({ request: { name: 'items', arguments: args } }, next),
  );
  return { runtime, traces, call };
}

test('handlers preservam dados e isolam headers e segredos em execuções paralelas', async () => {
  const secretA = 'fixture-key-alpha';
  const secretB = 'fixture-key-beta';
  const observed: Array<{ headers: Record<string, string> | undefined; secrets: string[] }> = [];
  let arrived = 0;
  let release = () => {};
  const barrier = new Promise<void>(resolve => { release = resolve; });
  const instance = fixture(async ({ execute }) => {
    const results = await Promise.all([
      execute({ 'x-priority': '1', 'x-mode': 'text', 'x-api-key': secretA }),
      execute({ 'x-priority': '2', 'x-mode': 'text', 'x-api-key': secretB }),
    ]);
    return { content: [{ type: 'text', text: JSON.stringify(results) }], structuredContent: { count: 1, mode: 'text', leaked: secretA } };
  });
  const result = await instance.call({ supplied: secretB }, async () => {
    const current = instance.runtime.getStore()!;
    observed.push({ headers: current.upstreamHeaders, secrets: [...current.secrets] });
    if (++arrived === 2) release();
    await barrier;
    return { content: [{ type: 'text', text: current.upstreamHeaders!['x-api-key']! }], structuredContent: { count: 1, mode: 'text' } };
  }) as CallToolResult;
  assert.equal(observed.length, 2);
  for (const call of observed) {
    const ownSecret = call.headers!['x-api-key']!;
    assert.ok(call.secrets.includes(ownSecret));
    assert.ok(!call.secrets.includes(ownSecret === secretA ? secretB : secretA));
  }
  assert.deepEqual(observed.map(call => call.headers!['x-priority']), ['1', '2']);
  assert.deepEqual(result.structuredContent, { count: 1, mode: 'text', leaked: '[OCULTO]' });
  assert.equal(result.content[0]!.type, 'text');
  const text = result.content[0]!.type === 'text' ? result.content[0]!.text : '';
  const inner = JSON.parse(text);
  assert.equal(inner[0].structuredContent.count, 1);
  assert.equal(inner[0].structuredContent.mode, 'text');
  for (const value of [result, instance.traces]) {
    assert.ok(!JSON.stringify(value).includes(secretA));
    assert.ok(!JSON.stringify(value).includes(secretB));
  }
});

test('credenciais iguais a nomes e tipos MCP não corrompem o envelope', async () => {
  for (const secret of ['text', 'content']) {
    const instance = fixture(async ({ execute }) => {
      await execute({ 'x-api-key': secret });
      return { content: [{ type: 'text', text: secret }, { type: 'text', text: '{"content":"ok"}' }], structuredContent: { content: 'ok', count: 1 } };
    });
    const result = await instance.call({}, async () => ({ content: [{ type: 'text', text: 'ok' }] })) as CallToolResult;
    assert.deepEqual(result, { content: [{ type: 'text', text: '[OCULTO]' }, { type: 'text', text: '{"content":"ok"}' }], structuredContent: { content: 'ok', count: 1 } });
  }
});

test('credenciais com caracteres escapados são ocultadas em JSON textual e no inspector', async () => {
  const secret = 'fixture-"key"';
  const instance = fixture(async ({ execute }) => {
    await execute({ 'x-api-key': secret });
    return { content: [{ type: 'text', text: JSON.stringify({ value: secret }) }] };
  });
  const result = await instance.call({ payload: JSON.stringify({ value: secret }) }, async () => ({ content: [] })) as CallToolResult;
  assert.deepEqual(result, { content: [{ type: 'text', text: '{"value":"[OCULTO]"}' }] });
  assert.ok(!JSON.stringify(instance.traces).includes('fixture-'));
});

test('execute rejeita headers reservados, configurados e inválidos antes do upstream', async () => {
  const invalidHeaders: Record<string, string>[] = [
    { authorization: 'bearer' }, { 'X-Configured': 'override' }, { 'bad name': 'value' },
    { 'x-value': 'first\r\nsecond' }, { host: 'example' }, { 'x-forwarded-for': '127.0.0.1' }, { 'x-value': 'one', 'X-Value': 'two' },
  ];
  for (const headers of invalidHeaders) {
    const instance = fixture(async ({ execute }) => execute(headers));
    let called = false;
    await assert.rejects(instance.call({}, async () => { called = true; return { content: [] }; }), /Falha ao executar handler da operação/);
    assert.equal(called, false);
    assert.equal(instance.traces[0]?.error, 'TOOL_EXECUTION_ERROR');
  }
});

test('tools/list e tools/call reais ocultam somente header declarado e exigem preparo em cada execução', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-prepared-header-'));
  const received: Array<{ unidade: string | undefined; negocio: string | undefined; id: string | null }> = [];
  const upstream = createServer((request, response) => {
    received.push({ unidade: request.headers['x-unidade'] as string | undefined, negocio: request.headers['x-negocio'] as string | undefined, id: new URL(request.url!, 'http://localhost').searchParams.get('id') });
    response.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ ok: true }));
  });
  let server: CapabilityViewsServer | undefined;
  let client: Awaited<ReturnType<typeof connectMcpCatalog>> | undefined;
  try {
    upstream.listen(0, '127.0.0.1');
    await once(upstream, 'listening');
    const address = upstream.address();
    assert.ok(address && typeof address !== 'string');
    const file = join(directory, 'openapi.json');
    await writeFile(file, JSON.stringify({ openapi: '3.0.3', info: { title: 'Fixture', version: '1' }, paths: { '/items': { get: {
      operationId: 'GetItems', parameters: [
        { name: 'id', in: 'query', required: true, schema: { type: 'string', minLength: 2 } },
        { name: 'X-Unidade', in: 'header', required: true, schema: { type: 'string' } },
        { name: 'X-Negocio', in: 'header', required: true, schema: { type: 'string' } },
      ], responses: { '200': { description: 'ok' } },
    } }, '/other': { get: {
      operationId: 'GetOther', parameters: [{ name: 'X-Unidade', in: 'header', required: true, schema: { type: 'string' } }],
      responses: { '200': { description: 'ok' } },
    } } } }));
    server = new CapabilityViewsServer({
      sources: [{ id: 'fixture', hierarchy: { domain: 'test' }, document: { file }, upstreamBaseUrl: `http://127.0.0.1:${address.port}`,
        preparedHeaders: { 'GET /items': ['x-unidade'] }, handlers: {
          'GET /items': async ({ arguments: args, execute }) => execute(args.id === 'missing' ? {} : args.id === 'blank' ? { 'X-UNIDADE': '   ' } : { 'X-UNIDADE': 'unidade-' + args.id }),
        } }],
      requestTokenVerifier: { async verify(token) { return { token, scopes: [], claims: {} }; } }, port: 0,
    });
    await server.start();
    client = await connectMcpCatalog([{ name: 'fixture', url: server.url }], {}, { getBearerToken: () => 'bearer-secret' });
    const tool = client.list().find(item => item.name.endsWith('GetItems'))!;
    const other = client.list().find(item => item.name.endsWith('GetOther'))!;
    assert.ok(Object.hasOwn(other.inputSchema.properties as object, 'X-Unidade'));
    assert.ok(other.inputSchema.required?.includes('X-Unidade'));
    const properties = tool.inputSchema.properties as Record<string, unknown>;
    assert.ok(!Object.keys(properties).some(name => name.toLowerCase() === 'x-unidade'));
    assert.ok(Object.hasOwn(properties, 'id'));
    assert.ok(Object.hasOwn(properties, 'X-Negocio'));
    assert.deepEqual(new Set(tool.inputSchema.required), new Set(['id', 'X-Negocio']));
    const call = (args: Record<string, unknown>) => client!.get(tool.name)!.client.callTool({ name: tool.name, arguments: args });
    const result = await call({ id: '42', 'X-Negocio': 'comercial' });
    assert.notEqual(result.isError, true);
    assert.deepEqual(received, [{ unidade: 'unidade-42', negocio: 'comercial', id: '42' }]);
    for (const id of ['missing', 'blank']) {
      const rejected = await call({ id, 'X-Negocio': 'comercial' });
      assert.equal(rejected.isError, true);
      assert.match(JSON.stringify(rejected.content), /Handler não preparou os headers obrigatórios: X-Unidade/);
    }
    for (const args of [{ id: 'x', 'X-Negocio': 'comercial' }, { id: '42' }, { id: '42', 'X-Negocio': 'comercial', 'X-Unidade': 'forjado' }]) {
      const rejected = await call(args);
      assert.equal(rejected.isError, true);
    }
    assert.equal(received.length, 1);
  } finally {
    await client?.close();
    await server?.close();
    upstream.closeAllConnections();
    if (upstream.listening) await new Promise<void>(resolve => upstream.close(() => resolve()));
    await rm(directory, { recursive: true });
  }
});

test('cadastro de headers preparados rejeita operações, headers e configurações inválidos', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-prepared-registration-'));
  try {
    const file = join(directory, 'openapi.json');
    await writeFile(file, JSON.stringify({ openapi: '3.0.3', info: { title: 'Fixture', version: '1' }, paths: { '/items': { get: {
      operationId: 'GetItems', parameters: [{ name: 'X-Unidade', in: 'header', required: true, schema: { type: 'string' } }], responses: { '200': { description: 'ok' } },
    } } } }));
    const handler: OperationHandler = async ({ execute }) => execute();
    const base = { id: 'fixture', hierarchy: { domain: 'test' }, document: { file }, upstreamBaseUrl: 'http://127.0.0.1:9999', handlers: { 'GET /items': handler } };
    const invalid: Array<Partial<CapabilitySourceConfig>> = [
      { preparedHeaders: { 'GET /missing': ['X-Unidade'] } },
      { handlers: {}, preparedHeaders: { 'GET /items': ['X-Unidade'] } },
      { publish: () => false, preparedHeaders: { 'GET /items': ['X-Unidade'] } },
      { preparedHeaders: { 'GET /items': [] } },
      { preparedHeaders: { 'GET /items': ['X-Unidade', 'x-unidade'] } },
      { preparedHeaders: { 'GET /items': ['bad name'] } },
      { preparedHeaders: { 'GET /items': ['Authorization'] } },
      { preparedHeaders: { 'GET /items': ['X-Api-Key'] } },
      { headerEnv: { 'x-unidade': 'UNIDADE' }, preparedHeaders: { 'GET /items': ['X-Unidade'] } },
      { preparedHeaders: { 'GET /items': ['X-Ausente'] } },
    ];
    for (const config of invalid) {
      const server = new CapabilityViewsServer({ sources: [{ ...base, ...config }], requestTokenVerifier: { async verify(token) { return { token, scopes: [], claims: {} }; } }, port: 0 });
      await assert.rejects(server.start(), /[Hh]eader/);
      await server.close();
    }
  } finally {
    await rm(directory, { recursive: true });
  }
});

test('resposta real e inspector preservam dados comuns e ocultam credenciais dos headers concorrentes', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-handler-'));
  const received: Array<{ priority: string | undefined; mode: string | undefined; key: string | undefined }> = [];
  let release = () => {};
  const barrier = new Promise<void>(resolve => { release = resolve; });
  const upstream = createServer(async (request, response) => {
    const key = request.headers['x-api-key'] as string | undefined;
    received.push({ priority: request.headers['x-priority'] as string | undefined, mode: request.headers['x-mode'] as string | undefined, key });
    if (received.length === 2) release();
    await barrier;
    response.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ count: 1, mode: 'text', echoed: key }));
  });
  let server: CapabilityViewsServer | undefined;
  let client: Awaited<ReturnType<typeof connectMcpCatalog>> | undefined;
  try {
    upstream.listen(0, '127.0.0.1');
    await once(upstream, 'listening');
    const address = upstream.address();
    assert.ok(address && typeof address !== 'string');
    const file = join(directory, 'openapi.json');
    await writeFile(file, JSON.stringify({ openapi: '3.0.3', info: { title: 'Fixture', version: '1' }, paths: { '/items': { get: { operationId: 'GetItems', parameters: [{ name: 'id', in: 'query', required: true, schema: { type: 'string' } }], responses: { '200': { description: 'ok' } } } } } }));
    server = new CapabilityViewsServer({
      sources: [{ id: 'fixture', hierarchy: { domain: 'test' }, document: { file }, upstreamBaseUrl: `http://127.0.0.1:${address.port}`, handlers: {
        'GET /items': async ({ arguments: args, execute }) => execute({ 'x-priority': '1', 'x-mode': 'text', 'x-api-key': 'fixture-secret-' + args.id }),
      } }],
      requestTokenVerifier: { async verify(token) { return { token, scopes: [], claims: {} }; } }, port: 0,
    });
    await server.start();
    client = await connectMcpCatalog([{ name: 'fixture', url: server.url }], {}, { getBearerToken: () => 'bearer-secret' });
    const tool = client.list()[0]!;
    const results = await Promise.all(['alpha', 'beta'].map(id => client!.get(tool.name)!.client.callTool({ name: tool.name, arguments: { id } })));
    assert.deepEqual(received.map(item => item.priority), ['1', '1']);
    assert.deepEqual(received.map(item => item.mode), ['text', 'text']);
    assert.deepEqual(received.map(item => item.key).sort(), ['fixture-secret-alpha', 'fixture-secret-beta']);
    for (const result of results) {
      assert.notEqual(result.isError, true);
      const content = result.content[0];
      assert.equal(content?.type, 'text');
      assert.deepEqual(JSON.parse(content.type === 'text' ? content.text : ''), { count: 1, mode: 'text', echoed: '[OCULTO]' });
      assert.ok(!JSON.stringify(result).includes('fixture-secret-'));
    }
    const list = await (await fetch(new URL('/api/executions?view=%2Fmcp', server.url))).json() as { executions: Array<{ id: string }> };
    assert.equal(list.executions.length, 2);
    for (const entry of list.executions) {
      const url = new URL('/api/execution', server.url);
      url.searchParams.set('view', '/mcp');
      url.searchParams.set('id', entry.id);
      const trace = await (await fetch(url)).text();
      assert.ok(!trace.includes('fixture-secret-'));
      assert.ok(!trace.includes('bearer-secret'));
    }
  } finally {
    await client?.close();
    await server?.close();
    upstream.closeAllConnections();
    if (upstream.listening) await new Promise<void>(resolve => upstream.close(() => resolve()));
    await rm(directory, { recursive: true });
  }
});
