import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import type { Capability, CapabilityRegistry, CapabilitySourceConfig, CapabilityViewsServerConfig, LoadedSource } from './types.js';
import { assertSource, identityOf, isLoopback } from './config.js';
import { hierarchySegments } from './views.js';

function operationMethods(item: Record<string, any>): Array<[string, Record<string, any>]> {
  return Object.entries(item).filter(([method, operation]) => ['get', 'post', 'put', 'patch', 'delete', 'head', 'options', 'trace'].includes(method.toLowerCase()) && operation && typeof operation === 'object') as Array<[string, Record<string, any>]>;
}

function enabledFor(spec: Record<string, any>, item: Record<string, any>, operation: Record<string, any>): boolean {
  const enabled = operation['x-mcp'] ?? item['x-mcp'] ?? spec['x-mcp'] ?? true;
  if (typeof enabled !== 'boolean') throw new Error('x-mcp deve ser boolean');
  return enabled;
}

function normalizeToolNamePart(value: string): string {
  return value.replace(/\[(\d+)\]/g, '_$1').replace(/[^a-zA-Z0-9_.-]/g, '_');
}

function routeNameSuffix(method: string, path: string): string {
  const normalizedMethod = method.toLowerCase();
  const hash = createHash('sha256').update(method.toUpperCase() + ' ' + path).digest('hex').slice(0, 8);
  const lastLiteral = path.split('/').filter(Boolean).reverse().find(segment => !/^\{[^{}]+\}$/.test(segment));
  const slug = normalizeToolNamePart(lastLiteral?.replace(/[{}]/g, '') || 'route');
  const maxSlugLength = 64 - normalizedMethod.length - hash.length - 2;
  return normalizedMethod + '.' + hash + '.' + slug.slice(-maxSlugLength);
}

function createToolName(prefix: string, operationId: string, suffix?: string): string {
  const base = normalizeToolNamePart(operationId) || 'tool';
  const tail = suffix ? '.' + normalizeToolNamePart(suffix).slice(0, 64) : '';
  const baseLength = 128 - prefix.length - tail.length;
  if (baseLength < 1) throw new Error('Prefixo de tool excede o limite MCP');
  const name = prefix + base.slice(0, baseLength) + tail;
  if (!/^[a-zA-Z0-9_.-]{1,128}$/.test(name)) throw new Error('Nome de tool MCP inválido: ' + name);
  return name;
}

async function loadDocument(config: CapabilitySourceConfig, timeoutMs: number, maxBytes: number): Promise<Record<string, any>> {
  const document = config.document ?? { file: config.openapiPath! };
  try {
    if (document.file !== undefined) return JSON.parse(await readFile(document.file, 'utf8'));
    const url = new URL(document.url!);
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.hash || (url.protocol === 'http:' && !isLoopback(url.hostname))) throw new Error('URL inválida');
    const response = await fetch(url, { signal: AbortSignal.timeout(timeoutMs), redirect: 'error', headers: { accept: 'application/json' } });
    if (!response.ok) throw new Error('HTTP ' + response.status);
    const declared = Number(response.headers.get('content-length'));
    if (Number.isFinite(declared) && declared > maxBytes) { await response.body?.cancel(); throw new Error('limite excedido'); }
    const chunks: Uint8Array[] = [];
    let size = 0;
    if (response.body) {
      const reader = response.body.getReader();
      try {
        while (true) {
          const chunk = await reader.read();
          if (chunk.done) break;
          size += chunk.value.byteLength;
          if (size > maxBytes) { await reader.cancel(); throw new Error('limite excedido'); }
          chunks.push(chunk.value);
        }
      } finally { reader.releaseLock(); }
    }
    return JSON.parse(Buffer.concat(chunks).toString('utf8'));
  } catch {
    throw new Error('Falha ao carregar OpenAPI da source ' + config.id + ' (' + (document.file !== undefined ? 'arquivo' : 'URL') + ')');
  }
}

export async function loadRegistry(sourceConfigs: CapabilitySourceConfig[], resolvedSourceHeaders: Record<string, Record<string, string>> = {}, toolNameBuilder?: CapabilityViewsServerConfig['toolNameBuilder'], timeoutMs = 10000, maxBytes = 1048576): Promise<{ registry: CapabilityRegistry; loaded: LoadedSource[] }> {
  if (!sourceConfigs.length) throw new Error('Registre ao menos uma OpenAPI source');
  const identities = new Set<string>();
  const globalNames = new Map<string, string>();
  const loaded: LoadedSource[] = [];
  const registry: CapabilityRegistry = { sources: [], capabilities: [], excluded: 0, excludedBySource: {} };
  for (const rawConfig of sourceConfigs) {
    const config = assertSource(rawConfig);
    if (identities.has(config.id)) throw new Error('ID de source duplicado: ' + config.id);
    identities.add(config.id);
    const identity = identityOf(config);
    const spec = await loadDocument(config, timeoutMs, maxBytes);
    if (!spec.paths || typeof spec.paths !== 'object') throw new Error('OpenAPI sem paths na source ' + config.id);
    const exposure = new Map<string, boolean>();
    const candidates: Array<{ operationId: string; method: string; path: string }> = [];
    const capabilities: Capability[] = [];
    const operations = new Set<string>();
    for (const [path, rawItem] of Object.entries(spec.paths as Record<string, Record<string, any>>)) {
      const item = rawItem as Record<string, any>;
      for (const [method, operation] of operationMethods(item)) {
        const key = method.toUpperCase() + ' ' + path;
        operations.add(key);
        const allowedBySpec = enabledFor(spec, item, operation);
        const published = allowedBySpec ? (config.publish ? config.publish({ method: method.toUpperCase(), path, operationId: operation.operationId }) : true) : false;
        if (typeof published !== 'boolean') throw new Error('Política de publicação deve retornar boolean na source ' + config.id);
        const enabled = allowedBySpec && published;
        exposure.set(key, enabled);
        if (!enabled) {
          registry.excluded++;
          registry.excludedBySource[config.id] = (registry.excludedBySource[config.id] ?? 0) + 1;
          continue;
        }
        const operationId = operation.operationId;
        if (typeof operationId !== 'string' || !operationId.trim()) throw new Error('operationId ausente na source ' + config.id);
        candidates.push({ operationId, method: method.toUpperCase(), path });
      }
    }
    for (const [key, handler] of Object.entries(config.handlers ?? {})) {
      if (!operations.has(key) || typeof handler !== 'function') throw new Error('Handler para operação inválida na source ' + config.id + ': ' + key);
    }
    for (const key of Object.keys(config.preparedHeaders ?? {})) {
      if (!operations.has(key) || !exposure.get(key) || typeof config.handlers?.[key] !== 'function') throw new Error('Headers preparados requerem operação publicada e handler válido na source ' + config.id + ': ' + key);
    }
    const prefix = config.toolNamePrefix ?? hierarchySegments(identity.hierarchy).join('.') + '.';
    const groupedCandidates = new Map<string, Array<{ operationId: string; method: string; path: string }>>();
    for (const candidate of candidates) {
      const baseName = toolNameBuilder ? candidate.operationId : normalizeToolNamePart(candidate.operationId) || 'tool';
      const group = groupedCandidates.get(baseName) ?? [];
      group.push(candidate);
      groupedCandidates.set(baseName, group);
    }
    for (const candidate of candidates) {
        const baseName = toolNameBuilder ? candidate.operationId : normalizeToolNamePart(candidate.operationId) || 'tool';
        const group = groupedCandidates.get(baseName)!;
        const suffix = group.length > 1 ? routeNameSuffix(candidate.method, candidate.path) : undefined;
        const toolName = toolNameBuilder
          ? toolNameBuilder({ source: identity, ...candidate, duplicateOperationId: group.length > 1 })
          : createToolName(prefix, candidate.operationId, suffix);
        const previousSource = globalNames.get(toolName);
        if (globalNames.has(toolName)) throw new Error('Colisão de tool MCP "' + toolName + '" entre as sources ' + previousSource + ' e ' + config.id + '; configure toolNamePrefix explicitamente');
        globalNames.set(toolName, config.id);
        const capability: Capability = {
          source: identity,
          operationId: candidate.operationId,
          toolName,
          execution: { method: candidate.method, path: candidate.path },
        };
        capabilities.push(capability);
        registry.capabilities.push(capability);
    }
    registry.sources.push(identity);
    const headers = Object.fromEntries(Object.entries(resolvedSourceHeaders[config.id] ?? {}).map(([name, value]) => [name.toLowerCase(), value]));
    loaded.push({ config, identity, spec, baseUrl: new URL(config.upstreamBaseUrl), headers, exposure, capabilities });
  }
  return { registry, loaded };
}
