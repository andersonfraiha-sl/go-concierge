import type { TokenVerifier } from '@prefecthq/fastmcp-ts/server';
import type { CallToolResult } from '@modelcontextprotocol/server';
import type { InspectorTrace } from '../inspector-trace.js';

export type OperationHandler = (input: { arguments: Record<string, unknown>; execute: (headers?: Record<string, string>) => Promise<CallToolResult> }) => Promise<CallToolResult>;

export interface CapabilityHierarchy {
  domain: string;
  service?: string;
  module?: string;
}

export interface CapabilitySourceConfig {
  id: string;
  hierarchy: CapabilityHierarchy;
  openapiPath?: string;
  document?: { file: string; url?: never } | { url: string; file?: never };
  upstreamBaseUrl: string;
  toolNamePrefix?: string;
  headerEnv?: Record<string, string>;
  publish?: (operation: { method: string; path: string; operationId?: string }) => boolean;
  handlers?: Record<string, OperationHandler>;
  preparedHeaders?: Record<string, string[]>;
}

export interface CapabilitySourceIdentity {
  id: string;
  hierarchy: CapabilityHierarchy;
}

export interface CapabilityToolDefinition {
  name: string;
  description?: string;
  inputSchema: Record<string, unknown>;
  outputSchema?: Record<string, unknown>;
}

export interface Capability {
  source: CapabilitySourceIdentity;
  operationId: string;
  toolName: string;
  definition?: CapabilityToolDefinition;
  execution: { method: string; path: string };
}

export interface CapabilityRegistry {
  sources: CapabilitySourceIdentity[];
  capabilities: Capability[];
  excluded: number;
  excludedBySource: Record<string, number>;
}

export interface LoadedSource {
  config: CapabilitySourceConfig;
  identity: CapabilitySourceIdentity;
  spec: Record<string, any>;
  baseUrl: URL;
  headers: Record<string, string>;
  exposure: Map<string, boolean>;
  capabilities: Capability[];
}

export interface RouteMetadata {
  capability: Capability;
  pathArguments: string[];
  argumentAliases: Map<string, string>;
  parameters: Record<string, { name: string; in: string }>;
  upstreamHeaders: Record<string, string>;
  missingRequiredHeaders: string[];
  requiredPreparedHeaders: string[];
  validate: (input: unknown) => { valid: boolean; errorMessage?: string };
}

export interface RuntimeContext {
  accessToken: string;
  secrets: string[];
  signal: AbortSignal;
  viewPath: string;
  upstreamHeaders?: Record<string, string>;
}

export interface ExecutionState {
  status?: number;
  errorCode?: string;
  kind: string;
  trace: InspectorTrace;
}

export interface CapabilityExecution {
  id: string;
  timestamp: string;
  view: string;
  sourceId: string;
  toolName: string;
  durationMs: number;
  kind: string;
  status?: number;
  errorCode?: string;
}

export interface CapabilityViewsServerConfig {
  sources: CapabilitySourceConfig[];
  requestTokenVerifier: TokenVerifier;
  toolNameBuilder?: (input: { source: CapabilitySourceIdentity; operationId: string; method: string; path: string; duplicateOperationId: boolean }) => string;
  host?: string;
  port?: number;
  httpTimeoutMs?: number;
  httpMaxResponseBytes?: number;
  maxRequestBodyBytes?: number;
  resolvedSourceHeaders?: Record<string, Record<string, string>>;
}
