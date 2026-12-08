import assert from 'node:assert/strict';
import { once } from 'node:events';
import { createServer } from 'node:http';
import { test } from 'node:test';
import { mcpCatalogAgentServerConfigFromEnv } from '../mcp-catalog-agent/server.js';
import { CapabilityViewsServer } from '../src/mcp-capability-views/server.js';
import { connectMcpCatalog } from './catalog-client.js';

test('tools/list da OpenAPI publica boleto e retirada e traduz argumentos no transporte', async () => {
  const chamadas: string[] = [];
  const upstream = createServer((req, res) => {
    chamadas.push(req.url ?? '');
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ data: { fee: null, delivery_code: '1234' } }));
  });
  upstream.listen(0, '127.0.0.1');
  await once(upstream, 'listening');
  const address = upstream.address();
  assert.ok(address && typeof address !== 'string');
  const base = `http://127.0.0.1:${address.port}`;
  const config = mcpCatalogAgentServerConfigFromEnv({ UPSTREAM_BASE_URL: base, MCP_VIEWS_OPENAPI_PATH: 'building-operation.json' });
  const server = new CapabilityViewsServer({ ...config, port: 0 });
  let catalog: Awaited<ReturnType<typeof connectMcpCatalog>> | undefined;
  try {
    await server.start();
    catalog = await connectMcpCatalog([{ name: 'local', url: server.url }], {}, { getBearerToken: () => 'token-sintetico' });
    const boleto = catalog.get('gruvi.bff.building-operation.get-unit-fee-by-unit-id-controller-handle');
    const retirada = catalog.get('gruvi.bff.building-operation.get-package-delivery-code-controller-handle');
    assert.ok(boleto);
    assert.ok(retirada);
    assert.deepEqual(new Set(boleto.definition.inputSchema.required), new Set(['companyId', 'unitId', 'filter_due_month', 'filter_mobile_number']));
    assert.deepEqual(new Set(retirada.definition.inputSchema.required), new Set(['companyId', 'unitId', 'packageId', 'filter_mobile_number']));
    const invalid = await boleto.client.callTool({ name: boleto.definition.name, arguments: { companyId: '5629', unitId: '204', filter_due_month: '2026-13', filter_mobile_number: '5511900000000' } });
    assert.equal(invalid.isError, true);
    assert.equal(chamadas.length, 0);
    const resposta = await boleto.client.callTool({ name: boleto.definition.name, arguments: { companyId: '5629', unitId: '204', filter_due_month: '2026-12', filter_mobile_number: '5511900000000' } });
    assert.notEqual(resposta.isError, true);
    const envio = new URL(chamadas[0]!, base);
    assert.equal(envio.pathname, '/building-operation/companies/5629/units/204/fees');
    assert.equal(envio.searchParams.get('filter[due-month]'), '2026-12');
    assert.equal(envio.searchParams.get('filter[mobile-number]'), '5511900000000');
    const codigo = await retirada.client.callTool({ name: retirada.definition.name, arguments: { companyId: '5629', unitId: '204', packageId: '1234', filter_mobile_number: '5511900000000' } });
    assert.notEqual(codigo.isError, true);
    const consulta = new URL(chamadas[1]!, base);
    assert.equal(consulta.pathname, '/building-operation/companies/5629/unit/204/packages/1234/delivery-code');
    assert.equal(consulta.searchParams.get('filter[mobile-number]'), '5511900000000');
    assert.equal(chamadas.length, 2);
  } finally {
    await catalog?.close();
    await server.close();
    upstream.closeAllConnections();
    await new Promise<void>(resolve => upstream.close(() => resolve()));
  }
});
