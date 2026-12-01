import type { CapabilitySourceConfig } from '../mcp-capability-views/server.js';

export function buildingOperationSource(env: NodeJS.ProcessEnv): CapabilitySourceConfig {
  return {
    id: 'bff-building-operation',
    hierarchy: { domain: 'gruvi', service: 'bff', module: 'building-operation' },
    openapiPath: env.MCP_VIEWS_OPENAPI_PATH?.trim() || env.OPENAPI_PATH || 'building-operation.json',
    upstreamBaseUrl: env.MCP_VIEWS_UPSTREAM_BASE_URL?.trim() || env.UPSTREAM_BASE_URL || '',
  };
}
