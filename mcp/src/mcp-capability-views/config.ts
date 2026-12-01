import type { TokenVerifier } from '@prefecthq/fastmcp-ts/server';
import type { CapabilitySourceConfig, CapabilitySourceIdentity, CapabilityViewsServerConfig } from './types.js';
import { configuredSources } from '../sources/index.js';
import { isCredentialKey } from '../inspector-trace.js';

export function isReservedHeader(header: string): boolean {
  return /^(authorization|proxy-authorization|host|cookie|set-cookie|connection|content-length|transfer-encoding|upgrade|expect|forwarded|x-forwarded-.+)$/i.test(header);
}

function createRequestBearerVerifier(): TokenVerifier {
  return {
    async verify(token) {
      if (!/^[A-Za-z0-9._~+/-]+=*$/.test(token)) throw new Error('Bearer inválido');
      return { token, clientId: 'request-bearer', scopes: [], claims: {} };
    },
  };
}

export function capabilityViewsConfigFromEnv(env: NodeJS.ProcessEnv = process.env): CapabilityViewsServerConfig {
  const host = env.MCP_VIEWS_HOST ?? '127.0.0.1';
  const port = Number(env.MCP_VIEWS_PORT ?? 3336);
  let sources: CapabilitySourceConfig[];
  const sourcesJson = env.MCP_VIEWS_SOURCES_JSON;
  if (sourcesJson?.trim()) {
    let parsed: unknown;
    try { parsed = JSON.parse(sourcesJson); } catch { throw new Error('MCP_VIEWS_SOURCES_JSON deve ser um JSON válido'); }
    if (!Array.isArray(parsed)) throw new Error('MCP_VIEWS_SOURCES_JSON deve conter uma lista de sources');
    sources = parsed as CapabilitySourceConfig[];
  } else {
    sources = configuredSources(env);
  }
  const resolvedSourceHeaders = Object.fromEntries(sources.map(rawSource => {
    const source = assertSource(rawSource);
    return [source.id, Object.fromEntries(Object.entries(source.headerEnv ?? {}).flatMap(([header, envName]) => {
      const value = env[envName]?.trim();
      return value ? [[header.toLowerCase(), value]] : [];
    }))];
  }));
  return {
    sources,
    requestTokenVerifier: createRequestBearerVerifier(),
    resolvedSourceHeaders,
    host,
    port,
    httpTimeoutMs: Number(env.HTTP_TIMEOUT_MS ?? 10000),
    httpMaxResponseBytes: Number(env.HTTP_MAX_RESPONSE_BYTES ?? 1048576),
    maxRequestBodyBytes: Number(env.MCP_VIEWS_MAX_REQUEST_BYTES ?? 4194304),
  };
}

export function isLoopback(hostname: string): boolean {
  const host = hostname.toLowerCase().replace(/^\[|\]$/g, '');
  return host === 'localhost' || host === '::1' || /^127(?:\.\d{1,3}){3}$/.test(host);
}

export function assertSource(source: CapabilitySourceConfig): CapabilitySourceConfig {
  if (!source || typeof source !== 'object' || Array.isArray(source)) throw new Error('Configuração de source inválida');
  if (!/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(source.id)) throw new Error('ID de source inválido');
  if (!source.hierarchy || typeof source.hierarchy !== 'object') throw new Error('Hierarquia ausente na source ' + source.id);
  const hierarchy = source.hierarchy;
  if (typeof hierarchy.domain !== 'string' || !/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(hierarchy.domain)) throw new Error('Hierarquia inválida na source ' + source.id);
  const segments = [hierarchy.domain, hierarchy.service, hierarchy.module].filter((value): value is string => value !== undefined);
  if (!segments.length || hierarchy.service === undefined && hierarchy.module !== undefined) throw new Error('Hierarquia inválida na source ' + source.id);
  if (segments.some(segment => typeof segment !== 'string' || !/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(segment))) throw new Error('Hierarquia inválida na source ' + source.id);
  const document = source.document ?? (source.openapiPath ? { file: source.openapiPath } : undefined);
  if (!document || typeof document !== 'object' || Array.isArray(document) || (Boolean(document.file) === Boolean(document.url)) || (document.file !== undefined && (typeof document.file !== 'string' || !document.file.trim())) || (document.url !== undefined && (typeof document.url !== 'string' || !document.url.trim()))) throw new Error('OpenAPI ausente ou inválida na source ' + source.id);
  if (source.publish !== undefined && typeof source.publish !== 'function') throw new Error('Política de publicação inválida na source ' + source.id);
  if (source.handlers !== undefined && (!source.handlers || typeof source.handlers !== 'object' || Array.isArray(source.handlers))) throw new Error('Handlers inválidos na source ' + source.id);
  if (source.preparedHeaders !== undefined) {
    if (!source.preparedHeaders || typeof source.preparedHeaders !== 'object' || Array.isArray(source.preparedHeaders)) throw new Error('preparedHeaders inválido na source ' + source.id);
    for (const [operation, headers] of Object.entries(source.preparedHeaders)) {
      if (!Array.isArray(headers) || !headers.length) throw new Error('Headers preparados inválidos na source ' + source.id + ': ' + operation);
      const seen = new Set<string>();
      for (const header of headers) {
        if (typeof header !== 'string' || !/^[a-zA-Z0-9-]+$/.test(header) || isReservedHeader(header) || isCredentialKey(header) || configuredHeaderEnv(source, header) || seen.has(header.toLowerCase())) throw new Error('Header preparado inválido na source ' + source.id + ': ' + operation);
        seen.add(header.toLowerCase());
      }
    }
  }
  const baseUrl = new URL(source.upstreamBaseUrl);
  if (!['http:', 'https:'].includes(baseUrl.protocol) || baseUrl.username || baseUrl.password || baseUrl.search || baseUrl.hash) throw new Error('UPSTREAM_BASE_URL inválida na source ' + source.id);
  if (!isLoopback(baseUrl.hostname) && baseUrl.protocol !== 'https:') throw new Error('UPSTREAM_BASE_URL deve usar HTTPS fora de loopback na source ' + source.id);
  if (source.toolNamePrefix !== undefined && !/^[a-zA-Z0-9_.-]*$/.test(source.toolNamePrefix)) throw new Error('Prefixo de tool inválido na source ' + source.id);
  if (source.headerEnv !== undefined) {
    if (!source.headerEnv || typeof source.headerEnv !== 'object' || Array.isArray(source.headerEnv)) throw new Error('headerEnv inválido na source ' + source.id);
    for (const [header, envName] of Object.entries(source.headerEnv)) {
      if (!/^[a-zA-Z0-9-]+$/.test(header) || isReservedHeader(header)) throw new Error('Header injetado inválido na source ' + source.id);
      if (typeof envName !== 'string' || !/^[A-Z_][A-Z0-9_]*$/.test(envName)) throw new Error('Nome de variável inválido em headerEnv na source ' + source.id);
    }
  }
  return source;
}

export function identityOf(source: CapabilitySourceConfig): CapabilitySourceIdentity {
  return {
    id: source.id,
    hierarchy: {
      domain: source.hierarchy.domain,
      ...(source.hierarchy.service === undefined ? {} : { service: source.hierarchy.service }),
      ...(source.hierarchy.module === undefined ? {} : { module: source.hierarchy.module }),
    },
  };
}


export function configuredHeaderEnv(source: CapabilitySourceConfig, headerName: string): string | undefined {
  return Object.entries(source.headerEnv ?? {}).find(([header]) => header.toLowerCase() === headerName.toLowerCase())?.[1];
}
