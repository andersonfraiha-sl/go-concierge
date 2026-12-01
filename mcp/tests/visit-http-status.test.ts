import assert from 'node:assert/strict';
import { once } from 'node:events';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { CapabilityViewsServer } from '../src/mcp-capability-views/server.js';
import { connectMcpCatalog } from './catalog-client.js';

test('create-visit reflete o status HTTP da API final em isError MCP', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'mcp-visit-status-'));
  const upstream = createServer((request, response) => {
    const status = Number(new URL(request.url!, 'http://localhost').pathname.split('/').at(-1));
    if (status === 204) response.writeHead(status).end();
    else response.writeHead(status, { 'content-type': 'application/json' }).end(JSON.stringify({ status }));
  });
  let server: CapabilityViewsServer | undefined;
  let client: Awaited<ReturnType<typeof connectMcpCatalog>> | undefined;
  try {
    upstream.listen(0, '127.0.0.1');
    await once(upstream, 'listening');
    const address = upstream.address();
    assert.ok(address && typeof address !== 'string');
    const file = join(directory, 'openapi.json');
    const responses = Object.fromEntries([200, 201, 202, 204, 400, 500].map(status => [String(status), { description: 'status' }]));
    await writeFile(file, JSON.stringify({
      openapi: '3.0.3',
      info: { title: 'Visit status fixture', version: '1' },
      paths: { '/visits/{status}': { post: {
        operationId: 'CreateVisit',
        parameters: [{ name: 'status', in: 'path', required: true, schema: { type: 'integer', enum: [200, 201, 202, 204, 400, 500] } }],
        responses,
      } } },
    }));
    server = new CapabilityViewsServer({
      sources: [{ id: 'fixture', hierarchy: { domain: 'test' }, document: { file }, upstreamBaseUrl: `http://127.0.0.1:${address.port}` }],
      requestTokenVerifier: { async verify(token) { return { token, scopes: [], claims: {} }; } },
      port: 0,
    });
    await server.start();
    client = await connectMcpCatalog([{ name: 'fixture', url: server.url }], {}, { getBearerToken: () => 'fixture-token' });
    const tool = client.list().find(item => item.name.endsWith('CreateVisit'))!;
    const call = (status: number) => client!.get(tool.name)!.client.callTool({ name: tool.name, arguments: { status } });
    for (const status of [200, 201, 202, 204]) {
      const result = await call(status);
      assert.notEqual(result.isError, true, `HTTP ${status} deve ser sucesso MCP`);
    }
    for (const status of [400, 500]) {
      const result = await call(status);
      assert.equal(result.isError, true, `HTTP ${status} deve ser erro MCP`);
    }
  } finally {
    await client?.close();
    await server?.close();
    upstream.closeAllConnections();
    if (upstream.listening) await new Promise<void>(resolve => upstream.close(() => resolve()));
    await rm(directory, { recursive: true });
  }
});
