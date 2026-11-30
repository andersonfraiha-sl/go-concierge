import assert from 'node:assert/strict';
import { once } from 'node:events';
import { createServer, request as httpRequest } from 'node:http';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { CapabilityViewsServer, capabilityViewsConfigFromEnv, type CapabilitySourceIdentity, type OperationHandler } from '../src/mcp-capability-views/server.js';
import type { TokenVerifier } from '@prefecthq/fastmcp-ts/server';
import { connectMcpCatalog } from './catalog-client.js';
import { mcpCatalogAgentServerConfigFromEnv } from '../mcp-catalog-agent/server.js';
import { buildMcpToolName } from '../mcp-catalog-agent/tool-names.js';

const bearerA = 'fixture-bearer-alpha-secret';
const bearerB = 'fixture-bearer-beta-secret';
const appCheck = 'fixture-app-check-secret';

function toolName(input: { source: CapabilitySourceIdentity; operationId: string; method: string; path: string; duplicateOperationId: boolean }): string {
  return buildMcpToolName({ hierarchy: input.source.hierarchy, operationId: input.operationId, method: input.method, path: input.path, duplicateOperationId: input.duplicateOperationId });
}

function accessTokenVerifier(): TokenVerifier {
  return {
    async verify(token) {
      if (![bearerA, bearerB].includes(token)) throw new Error('Invalid fixture token');
      return { token, scopes: [], claims: {} };
    },
  };
}

async function startFixtureUpstream(marker: string, options: { barrierCount?: number; echoAuthorization?: boolean } = {}) {
  const requests: Array<{ method: string; url: string; authorization?: string; appCheck?: string; prepared?: string; body: unknown }> = [];
  let arrivals = 0;
  let releaseBarrier = () => {};
  const barrier = new Promise<void>(resolve => { releaseBarrier = resolve; });
  const server = createServer(async (request, response) => {
    const chunks: Buffer[] = [];
    for await (const chunk of request) chunks.push(Buffer.from(chunk));
    const raw = Buffer.concat(chunks).toString('utf8');
    let body: unknown;
    try { body = raw ? JSON.parse(raw) : null; } catch { body = raw; }
    requests.push({
      method: request.method ?? 'GET',
      url: request.url ?? '/',
      authorization: request.headers.authorization,
      appCheck: request.headers['x-app-check-token'] as string | undefined,
      prepared: request.headers['x-prepared'] as string | undefined,
      body,
    });
    if (options.barrierCount) {
      arrivals++;
      if (arrivals === options.barrierCount) releaseBarrier();
      await barrier;
    }
    response.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ result: options.echoAuthorization ? request.headers.authorization ?? '' : 'fixture-ok', marker }));
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  return {
    requests,
    url: 'http://127.0.0.1:' + address.port,
    async close() {
      server.closeAllConnections();
      await new Promise<void>(resolve => server.close(() => resolve()));
    },
  };
}

async function writeFixtureOpenApi(directory: string): Promise<string> {
  const path = join(directory, 'fixture-openapi.json');
  await writeFile(path, JSON.stringify({
    openapi: '3.0.3',
    info: { title: 'Fixture MCP', version: '1' },
    paths: {
      '/items/{companyId}': {
        post: {
          operationId: 'CreateCatalogFixtureController_handle',
          description: 'Cria um registro no fixture usando o schema íntegro.',
          parameters: [
            { name: 'companyId', in: 'path', required: true, schema: { type: 'string', pattern: '^company-[a-z0-9-]+$' } },
            { name: 'x-app-check-token', in: 'header', required: true, schema: { type: 'string' } },
          ],
          requestBody: { required: true, content: { 'application/json': { schema: { $ref: '#/components/schemas/FixtureRequest' } } } },
          responses: {
            '200': {
              description: 'Criado',
              content: { 'application/json': { schema: { type: 'object', properties: { result: { type: 'string' }, marker: { type: 'string' } } } } },
            },
          },
        },
      },
    },
    components: {
      schemas: {
        FixtureRequest: { type: 'object', required: ['filter'], additionalProperties: false, properties: { filter: { $ref: '#/components/schemas/FixtureFilter' } } },
        FixtureFilter: {
          type: 'object', required: ['status', 'tags', 'settings'], additionalProperties: false,
          properties: {
            status: { type: 'string', enum: ['open', 'closed'] },
            tags: { type: 'array', items: { type: 'string', pattern: '^tag-[a-z]+$' } },
            settings: { $ref: '#/components/schemas/FixtureSettings' },
          },
        },
        FixtureSettings: { type: 'object', required: ['enabled'], additionalProperties: false, properties: { enabled: { type: 'boolean' } } },
      },
    },
  }));
  return path;
}

async function startFixtureViews(openapiPath: string, upstreamUrl: string, options: { requestTokenVerifier?: TokenVerifier } = {}) {
  const server = new CapabilityViewsServer({
    sources: [{
      id: 'fixture-source',
      hierarchy: { domain: 'gruvi', service: 'bff', module: 'fixture' },
      openapiPath,
      upstreamBaseUrl: upstreamUrl,
      headerEnv: { 'x-app-check-token': 'MCP_APP_CHECK_TOKEN' },
    }],
    requestTokenVerifier: options.requestTokenVerifier ?? accessTokenVerifier(),
    resolvedSourceHeaders: { 'fixture-source': { 'x-app-check-token': appCheck } },
    toolNameBuilder: input => toolName(input),
    host: '127.0.0.1',
    port: 0,
  });
  await server.start();
  return server;
}

test('servidor inicia sem token de usuário; o cliente troca Bearer por request em tools', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-request-bearer-'));
  let upstream: Awaited<ReturnType<typeof startFixtureUpstream>> | undefined;
  let server: CapabilityViewsServer | undefined;
  let catalog: Awaited<ReturnType<typeof connectMcpCatalog>> | undefined;
  try {
    const activeUpstream = await startFixtureUpstream('request-bearer-marker', { echoAuthorization: true });
    upstream = activeUpstream;
    const openapiPath = await writeFixtureOpenApi(directory);
    const serverEnv = {
      UPSTREAM_BASE_URL: activeUpstream.url,
      UPSTREAM_AUTH_MODE: 'request_bearer',
      MCP_VIEWS_OPENAPI_PATH: openapiPath,
    };
    assert.equal('B2C_CLIENT_KEYCLOAK_TOKEN' in serverEnv, false);
    const serverConfig = capabilityViewsConfigFromEnv(serverEnv);
    const activeServer = await startFixtureViews(openapiPath, activeUpstream.url, { requestTokenVerifier: serverConfig.requestTokenVerifier });
    server = activeServer;
    const endpoint = new URL('/mcp/gruvi/bff/fixture', activeServer.url);
    assert.equal((await fetch(endpoint)).status, 401);
    assert.equal((await fetch(endpoint, { headers: { authorization: 'Basic malformed' } })).status, 401);
    assert.equal((await fetch(endpoint, { headers: { authorization: 'Bearer invalid token' } })).status, 401);
    assert.equal(activeUpstream.requests.length, 0);
    await assert.rejects(connectMcpCatalog([{ name: 'fixture', url: endpoint.href, tokenEnv: 'MISSING_TOKEN' }], {}), /Bearer válido/);

    let activeToken = bearerA;
    const tokensRead: string[] = [];
    const activeCatalog = await connectMcpCatalog([{ name: 'fixture', url: endpoint.href }], {}, {
      getBearerToken: () => activeToken,
      onBearerToken: token => tokensRead.push(token),
    });
    catalog = activeCatalog;
    const definition = activeCatalog.list()[0]!;
    activeToken = bearerB;
    const entry = activeCatalog.get(definition.name)!;
    const result = await entry.client.callTool({
      name: definition.name,
      arguments: { companyId: 'company-1', filter: { status: 'open', tags: ['tag-one'], settings: { enabled: true } } },
    });
    assert.ok(tokensRead.length >= 2);
    const firstB = tokensRead.indexOf(bearerB);
    assert.ok(firstB >= 0);
    assert.ok(tokensRead.slice(0, firstB).every(token => token === bearerA));
    assert.ok(tokensRead.slice(firstB).every(token => token === bearerB));
    assert.deepEqual(activeUpstream.requests.map(request => request.authorization), ['Bearer ' + bearerB]);
    assert.ok(!JSON.stringify(result).includes(bearerA));
    assert.ok(!JSON.stringify(result).includes(bearerB));

    const executionsUrl = new URL('/api/executions', activeServer.url);
    executionsUrl.searchParams.set('view', '/mcp/gruvi/bff/fixture');
    const executions = await (await fetch(executionsUrl)).json() as { executions: Array<{ id: string }> };
    assert.equal(executions.executions.length, 1);
    const traceUrl = new URL('/api/execution', activeServer.url);
    traceUrl.searchParams.set('view', '/mcp/gruvi/bff/fixture');
    traceUrl.searchParams.set('id', executions.executions[0]!.id);
    const trace = await (await fetch(traceUrl)).text();
    assert.ok(!trace.includes(bearerA));
    assert.ok(!trace.includes(bearerB));
  } finally {
    await catalog?.close();
    await server?.close();
    await upstream?.close();
    await rm(directory, { recursive: true });
  }
});

test('requests MCP concorrentes preservam Bearer A e B até o BFF e redigem as respostas', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-request-bearer-parallel-'));
  let upstream: Awaited<ReturnType<typeof startFixtureUpstream>> | undefined;
  let server: CapabilityViewsServer | undefined;
  let catalogA: Awaited<ReturnType<typeof connectMcpCatalog>> | undefined;
  let catalogB: Awaited<ReturnType<typeof connectMcpCatalog>> | undefined;
  try {
    const activeUpstream = await startFixtureUpstream('parallel-marker', { barrierCount: 2, echoAuthorization: true });
    upstream = activeUpstream;
    const openapiPath = await writeFixtureOpenApi(directory);
    const activeServer = await startFixtureViews(openapiPath, activeUpstream.url);
    server = activeServer;
    const endpoint = new URL('/mcp/gruvi/bff/fixture', activeServer.url).href;
    const envA = { B2C_CLIENT_KEYCLOAK_TOKEN: bearerA };
    const envB = { B2C_CLIENT_KEYCLOAK_TOKEN: bearerB };
    catalogA = await connectMcpCatalog([{ name: 'fixture', url: endpoint, tokenEnv: 'B2C_CLIENT_KEYCLOAK_TOKEN' }], envA);
    catalogB = await connectMcpCatalog([{ name: 'fixture', url: endpoint, tokenEnv: 'B2C_CLIENT_KEYCLOAK_TOKEN' }], envB);
    const name = catalogA.list()[0]!.name;
    const args = { companyId: 'company-1', filter: { status: 'open', tags: ['tag-one'], settings: { enabled: true } } };
    const [resultA, resultB] = await Promise.all([
      catalogA.get(name)!.client.callTool({ name, arguments: args }),
      catalogB.get(name)!.client.callTool({ name, arguments: args }),
    ]);
    assert.deepEqual(activeUpstream.requests.map(request => request.authorization).sort(), ['Bearer ' + bearerA, 'Bearer ' + bearerB].sort());
    assert.ok(!JSON.stringify(resultA).includes(bearerA));
    assert.ok(!JSON.stringify(resultA).includes(bearerB));
    assert.ok(!JSON.stringify(resultB).includes(bearerA));
    assert.ok(!JSON.stringify(resultB).includes(bearerB));
  } finally {
    await catalogA?.close();
    await catalogB?.close();
    await server?.close();
    await upstream?.close();
    await rm(directory, { recursive: true });
  }
});

test('Naming canônico separa acrônimos, PascalCase e duplicatas sem depender da ordem', () => {
  assert.equal(buildMcpToolName({
    hierarchy: { domain: 'Gruvi', service: 'BFF', module: 'Building_operation' },
    operationId: 'CreateVisitController_handle',
  }), 'gruvi.bff.building-operation.create-visit-controller-handle');
  assert.equal(buildMcpToolName({ hierarchy: { domain: 'API Core' }, operationId: 'FetchJSONSchema' }), 'api-core.fetch-json-schema');
  const first = buildMcpToolName({ hierarchy: { domain: 'gruvi', service: 'bff', module: 'fixture' }, operationId: 'GetParametersController_handle', method: 'GET', path: '/fixture/{companyId}/communications-parameters', duplicateOperationId: true });
  const second = buildMcpToolName({ hierarchy: { domain: 'gruvi', service: 'bff', module: 'fixture' }, operationId: 'GetParametersController_handle', method: 'GET', path: '/fixture/{companyId}/ticket-parameters', duplicateOperationId: true });
  assert.notEqual(first, second);
  assert.equal(first, buildMcpToolName({ hierarchy: { domain: 'gruvi', service: 'bff', module: 'fixture' }, operationId: 'GetParametersController_handle', method: 'GET', path: '/fixture/{companyId}/communications-parameters', duplicateOperationId: true }));
  assert.throws(() => buildMcpToolName({ hierarchy: { domain: 'x'.repeat(60) }, operationId: 'y'.repeat(70) }), /128 caracteres/);
  assert.throws(() => buildMcpToolName({ hierarchy: { domain: '' }, operationId: 'x' }), /inválidos/);
});

test('Colisão residual após normalização falha explicitamente no startup', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-catalog-collision-'));
  const openapiPath = join(directory, 'collision.json');
  await writeFile(openapiPath, JSON.stringify({
    openapi: '3.0.3',
    info: { title: 'Collision', version: '1' },
    paths: {
      '/one': { get: { operationId: 'FetchFixtureItem', responses: { '200': { description: 'ok' } } } },
      '/two': { get: { operationId: 'fetch_fixture_item', responses: { '200': { description: 'ok' } } } },
    },
  }));
  const server = new CapabilityViewsServer({
    sources: [{ id: 'collision-source', hierarchy: { domain: 'gruvi', service: 'bff', module: 'fixture' }, openapiPath, upstreamBaseUrl: 'http://127.0.0.1:1' }],
    requestTokenVerifier: accessTokenVerifier(),
    toolNameBuilder: input => toolName(input),
    host: '127.0.0.1',
    port: 0,
  });
  try {
    await assert.rejects(server.start(), /Colisão de tool MCP/);
  } finally {
    await server.close();
    await rm(directory, { recursive: true });
  }
});

test('Catálogo BO vem do tools/list real com nomes únicos, descrição integral', async () => {
  const env = {
    UPSTREAM_BASE_URL: 'http://127.0.0.1:1',
    UPSTREAM_AUTH_MODE: 'request_bearer',
    MCP_VIEWS_OPENAPI_PATH: 'building-operation.json',
  };
  const agentEnv = { ...env, B2C_CLIENT_KEYCLOAK_TOKEN: bearerA };
  const config = mcpCatalogAgentServerConfigFromEnv(env);
  assert.equal(config.port, 3337);
  assert.deepEqual(config.sources.map(source => source.id), ['bff-building-operation']);
  const server = new CapabilityViewsServer({ ...config, port: 0 });
  await server.start();
  let catalog: Awaited<ReturnType<typeof connectMcpCatalog>> | undefined;
  try {
    const activeCatalog = await connectMcpCatalog([{ name: 'bff', url: new URL('/mcp/gruvi/bff', server.url).href, tokenEnv: 'B2C_CLIENT_KEYCLOAK_TOKEN' }], agentEnv);
    catalog = activeCatalog;
    const definitions = activeCatalog.list();
    assert.equal(definitions.length, 31);
    assert.equal(new Set(definitions.map(tool => tool.name)).size, definitions.length);
    assert.ok(definitions.every(tool => tool.name.startsWith('gruvi.bff.building-operation.')));
    assert.ok(!definitions.some(tool => tool.name.startsWith('gruvi.bff.mobile.')));
    assert.ok(server.viewPaths.includes('/mcp/gruvi/bff/building-operation'));
    assert.ok(!server.viewPaths.includes('/mcp/gruvi/bff/mobile'));
    assert.ok(definitions.every(tool => /^[a-z0-9]+(?:-[a-z0-9]+)*(?:\.[a-z0-9]+(?:-[a-z0-9]+)*)*$/.test(tool.name)));
    assert.ok(definitions.every(tool => tool.name.length <= 128));
    for (const operation of ['get-company-by-document', 'fetch-unit-packages', 'get-package-delivery-code', 'fetch-visit-reasons', 'create-visit', 'confirm-document-upload', 'get-unit-fee-by-unit-id']) {
      assert.ok(definitions.some(tool => tool.name === `gruvi.bff.building-operation.${operation}-controller-handle`), operation);
    }
    for (const definition of definitions) {
      const original = server.registry?.capabilities.find(capability => capability.toolName === definition.name)?.definition;
      assert.equal(definition.description, original?.description);
    }
    const known = activeCatalog.get(definitions[0]!.name);
    assert.equal(known?.definition.name, definitions[0]!.name);
    assert.equal(activeCatalog.get('gruvi.fake.unknown.operation'), undefined);
    activeCatalog.invalidate();
    assert.throws(() => activeCatalog.list(), /CATALOG_INVALIDATED/);
  } finally {
    await catalog?.close();
    await server.close();
  }
});

test('duas fontes em arquivo e URL preservam views, política, handler e validação', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-sources-'));
  const upstream = await startFixtureUpstream('two-sources');
  const fixturePath = await writeFixtureOpenApi(directory);
  const spec = JSON.parse(await readFile(fixturePath, 'utf8'));
  spec.paths['/excluded'] = { get: { operationId: 'Excluded', 'x-mcp': false, responses: { '200': { description: 'ok' } } } };
  spec.paths['/filtered'] = { get: { operationId: 'Filtered', responses: { '200': { description: 'ok' } } } };
  let downloads = 0;
  let downloadAuthorization: string | undefined;
  const documents = createServer((request, response) => {
    downloads++;
    downloadAuthorization = request.headers.authorization;
    response.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify(spec));
  });
  documents.listen(0, '127.0.0.1');
  await once(documents, 'listening');
  const address = documents.address();
  assert.ok(address && typeof address !== 'string');
  const config = mcpCatalogAgentServerConfigFromEnv({ UPSTREAM_BASE_URL: upstream.url });
  const fixture = {
    id: 'fixture-source', hierarchy: { domain: 'other', service: 'api', module: 'fixture' },
    document: { url: `http://127.0.0.1:${address.port}/spec?token=secret-query` }, upstreamBaseUrl: upstream.url,
    headerEnv: { 'x-app-check-token': 'MCP_APP_CHECK_TOKEN' },
    publish: ({ path }: { path: string }) => path !== '/filtered',
    handlers: { 'POST /items/{companyId}': (async ({ execute }) => execute({ 'x-prepared': 'handler-value' })) satisfies OperationHandler },
  };
  const server = new CapabilityViewsServer({ ...config, sources: [...config.sources, fixture], resolvedSourceHeaders: { 'fixture-source': { 'x-app-check-token': appCheck } }, port: 0 });
  const clients: Array<Awaited<ReturnType<typeof connectMcpCatalog>>> = [];
  try {
    await server.start();
    const connect = async (view: string) => {
      const client = await connectMcpCatalog([{ name: 'view', url: new URL(view, server.url).href }], {}, { getBearerToken: () => bearerA });
      clients.push(client);
      return client;
    };
    const all = await connect('/mcp');
    const bo = await connect('/mcp/gruvi/bff');
    const other = await connect('/mcp/other/api/fixture');
    assert.equal(downloads, 1);
    assert.equal(downloadAuthorization, undefined);
    assert.equal(all.list().length, 32);
    assert.equal(bo.list().length, 31);
    assert.equal(other.list().length, 1);
    assert.equal(server.registry?.excludedBySource['fixture-source'], 2);
    const tool = other.list()[0]!;
    assert.ok(tool.name.startsWith('other.api.fixture.'));
    assert.ok(tool.annotations && !tool.annotations.readOnlyHint);
    const args = { companyId: 'company-1', filter: { status: 'open', tags: ['tag-one'], settings: { enabled: true } } };
    const invalid = await other.get(tool.name)!.client.callTool({ name: tool.name, arguments: { ...args, filter: { ...args.filter, status: 'invalid', extra: 1 } } });
    assert.equal(invalid.isError, true);
    assert.equal(upstream.requests.length, 0);
    const result = await other.get(tool.name)!.client.callTool({ name: tool.name, arguments: args });
    assert.notEqual(result.isError, true);
    assert.equal(upstream.requests[0]?.prepared, 'handler-value');
    assert.equal(upstream.requests[0]?.authorization, 'Bearer ' + bearerA);
    const forbidden = await bo.get(bo.list()[0]!.name)!.client.callTool({ name: tool.name, arguments: args }).catch(() => undefined);
    assert.ok(!forbidden || forbidden.isError);
    assert.equal(upstream.requests.length, 1);
    assert.equal(downloads, 1);
    const fileServer = new CapabilityViewsServer({ ...config, sources: [...config.sources, { ...fixture, document: { file: fixturePath } }], resolvedSourceHeaders: { 'fixture-source': { 'x-app-check-token': appCheck } }, port: 0 });
    try {
      await fileServer.start();
      const fileClient = await connectMcpCatalog([{ name: 'file', url: new URL('/mcp/other/api/fixture', fileServer.url).href }], {}, { getBearerToken: () => bearerA });
      try {
        const fileTool = fileClient.list()[0]!;
        assert.equal(fileClient.list().length, 1);
        const fileResult = await fileClient.get(fileTool.name)!.client.callTool({ name: fileTool.name, arguments: args });
        assert.notEqual(fileResult.isError, true);
        assert.equal(upstream.requests[1]?.prepared, 'handler-value');
      } finally { await fileClient.close(); }
    } finally { await fileServer.close(); }
  } finally {
    await Promise.all(clients.map(client => client.close()));
    await server.close();
    documents.closeAllConnections();
    await new Promise<void>(resolve => documents.close(() => resolve()));
    await upstream.close();
    await rm(directory, { recursive: true });
  }
});

test('cancelamento da request MCP interrompe o HTTP da operação', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-abort-'));
  let onStarted: () => void = () => undefined;
  let onClosed: () => void = () => undefined;
  const started = new Promise<void>(resolve => { onStarted = resolve; });
  const closed = new Promise<void>(resolve => { onClosed = resolve; });
  const upstream = createServer((request, response) => {
    request.resume();
    onStarted();
    response.on('close', onClosed);
  });
  upstream.listen(0, '127.0.0.1');
  await once(upstream, 'listening');
  const address = upstream.address();
  assert.ok(address && typeof address !== 'string');
  let server: CapabilityViewsServer | undefined;
  let client: Awaited<ReturnType<typeof connectMcpCatalog>> | undefined;
  try {
    server = await startFixtureViews(await writeFixtureOpenApi(directory), `http://127.0.0.1:${address.port}`);
    client = await connectMcpCatalog([{ name: 'fixture', url: new URL('/mcp/gruvi/bff/fixture', server.url).href }], {}, { getBearerToken: () => bearerA });
    const tool = client.list()[0]!;
    const call = httpRequest(new URL('/mcp/gruvi/bff/fixture', server.url), { method: 'POST', headers: { authorization: 'Bearer ' + bearerA, 'content-type': 'application/json', accept: 'application/json, text/event-stream' } });
    call.on('error', () => undefined);
    call.end(JSON.stringify({ jsonrpc: '2.0', id: 42, method: 'tools/call', params: { name: tool.name, arguments: { companyId: 'company-1', filter: { status: 'open', tags: ['tag-one'], settings: { enabled: true } } } } }));
    await Promise.race([started, new Promise((_, reject) => setTimeout(() => reject(new Error('upstream não iniciou')), 3000))]);
    call.destroy();
    await Promise.race([closed, new Promise((_, reject) => setTimeout(() => reject(new Error('upstream não cancelado')), 3000))]);
  } finally {
    await client?.close();
    await server?.close();
    upstream.closeAllConnections();
    await new Promise<void>(resolve => upstream.close(() => resolve()));
    await rm(directory, { recursive: true });
  }
});

test('startup rejeita URL indisponível sem revelar segredo e handler sem operação', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-source-error-'));
  try {
    const fixturePath = await writeFixtureOpenApi(directory);
    const base = { id: 'fixture-source', hierarchy: { domain: 'other' }, upstreamBaseUrl: 'http://127.0.0.1:1' };
    const badUrl = new CapabilityViewsServer({ sources: [{ ...base, document: { url: 'http://127.0.0.1:1/spec?token=private-value' } }], requestTokenVerifier: accessTokenVerifier(), port: 0 });
    await assert.rejects(badUrl.start(), error => error instanceof Error && /fixture-source.*URL/.test(error.message) && !error.message.includes('private-value'));
    const badHandler = new CapabilityViewsServer({ sources: [{ ...base, document: { file: fixturePath }, handlers: { 'GET /missing': async ({ execute }) => execute() } }], requestTokenVerifier: accessTokenVerifier(), port: 0 });
    await assert.rejects(badHandler.start(), /Handler para operação inválida.*GET \/missing/);
  } finally {
    await rm(directory, { recursive: true });
  }
});

test('aliases de argumentos mantêm o nome OpenAPI no upstream', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-alias-'));
  const upstream = await startFixtureUpstream('alias');
  let server: CapabilityViewsServer | undefined;
  let client: Awaited<ReturnType<typeof connectMcpCatalog>> | undefined;
  try {
    const file = join(directory, 'alias.json');
    await writeFile(file, JSON.stringify({ openapi: '3.0.3', info: { title: 'Alias', version: '1' }, paths: { '/search': { get: { operationId: 'Search', parameters: [{ name: 'filter[name]', in: 'query', required: true, schema: { type: 'string' } }], responses: { '200': { description: 'ok' } } } } } }));
    server = new CapabilityViewsServer({ sources: [{ id: 'alias', hierarchy: { domain: 'test' }, document: { file }, upstreamBaseUrl: upstream.url }], requestTokenVerifier: accessTokenVerifier(), port: 0 });
    await server.start();
    client = await connectMcpCatalog([{ name: 'alias', url: server.url }], {}, { getBearerToken: () => bearerA });
    const tool = client.list()[0]!;
    const properties = (tool.inputSchema as { properties: Record<string, unknown> }).properties;
    assert.ok(Object.hasOwn(properties, 'filter_name'));
    const missing = await client.get(tool.name)!.client.callTool({ name: tool.name, arguments: {} });
    assert.equal(missing.isError, true);
    assert.equal(upstream.requests.length, 0);
    const result = await client.get(tool.name)!.client.callTool({ name: tool.name, arguments: { filter_name: 'valor' } });
    assert.notEqual(result.isError, true);
    assert.equal(new URL(upstream.requests[0]!.url, upstream.url).searchParams.get('filter[name]'), 'valor');
  } finally {
    await client?.close();
    await server?.close();
    await upstream.close();
    await rm(directory, { recursive: true });
  }
});

test('download da OpenAPI respeita timeout e limite de tamanho', async () => {
  const documents = createServer((request, response) => {
    if (request.url === '/large') response.writeHead(200, { 'content-length': '1000' }).end('x'.repeat(1000));
  });
  documents.listen(0, '127.0.0.1');
  await once(documents, 'listening');
  const address = documents.address();
  assert.ok(address && typeof address !== 'string');
  try {
    for (const path of ['/large', '/slow']) {
      const source = { id: 'limited', hierarchy: { domain: 'test' }, document: { url: `http://127.0.0.1:${address.port}${path}` }, upstreamBaseUrl: 'http://127.0.0.1:1' };
      const server = new CapabilityViewsServer({ sources: [source], requestTokenVerifier: accessTokenVerifier(), httpMaxResponseBytes: 100, httpTimeoutMs: 100, port: 0 });
      await assert.rejects(server.start(), /OpenAPI da source limited \(URL\)/);
    }
  } finally {
    documents.closeAllConnections();
    await new Promise<void>(resolve => documents.close(() => resolve()));
  }
});
