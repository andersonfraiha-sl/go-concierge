import { FastMCP } from '@prefecthq/fastmcp-ts/server';
import type { Capability, CapabilityHierarchy, CapabilityRegistry, CapabilityToolDefinition, RouteMetadata } from './types.js';

export function hierarchySegments(hierarchy: CapabilityHierarchy): string[] {
  return [hierarchy.domain, hierarchy.service, hierarchy.module].filter((segment): segment is string => segment !== undefined);
}

export type CapabilityPublishedTool = CapabilityToolDefinition & {
  _meta?: Record<string, unknown>;
  annotations?: Record<string, unknown>;
};

export function addCapabilityMetadata(tool: CapabilityPublishedTool, route: RouteMetadata): CapabilityPublishedTool {
  const capability = route.capability;
  return {
    ...tool,
    _meta: {
      ...tool._meta,
      source: capability.source.id,
      hierarchy: capability.source.hierarchy,
      operationId: capability.operationId,
      method: capability.execution.method,
      path: capability.execution.path,
      parameters: route.parameters,
    },
    annotations: {
      ...tool.annotations,
      ...(['GET', 'HEAD'].includes(capability.execution.method) ? { readOnlyHint: true } : {}),
      ...(capability.execution.method === 'DELETE' ? { destructiveHint: true } : {}),
    },
  };
}

export function serializeCapabilityTool(capability: Capability, route: RouteMetadata): CapabilityPublishedTool | undefined {
  if (!capability.definition) return undefined;
  return addCapabilityMetadata({ ...capability.definition }, route);
}

export function buildViews(registry: CapabilityRegistry, sourceServers: Map<string, FastMCP>): Map<string, { server: FastMCP; sourceIds: string[] }> {
  const activeSourceIds = new Set(registry.capabilities.map(capability => capability.source.id));
  const activeSources = registry.sources.filter(source => activeSourceIds.has(source.id));
  const selectors = new Map<string, Set<string>>([['/mcp', new Set(activeSources.map(source => source.id))]]);
  for (const source of activeSources) {
    const segments = hierarchySegments(source.hierarchy);
    for (let index = 1; index <= segments.length; index++) {
      const path = '/mcp/' + segments.slice(0, index).join('/');
      const ids = selectors.get(path) ?? new Set<string>();
      ids.add(source.id);
      selectors.set(path, ids);
    }
  }
  const views = new Map<string, { server: FastMCP; sourceIds: string[] }>();
  for (const [path, ids] of selectors) {
    const view = new FastMCP({ name: path === '/mcp' ? 'capability-view-full' : 'capability-view-' + path.slice(5).replaceAll('/', '-'), version: '0.0.1', http: { cors: false }, dnsRebinding: { enabled: true } });
    for (const id of ids) {
      const source = sourceServers.get(id);
      if (source) view.addProvider(source);
    }
    views.set(path, { server: view, sourceIds: [...ids] });
  }
  return views;
}
