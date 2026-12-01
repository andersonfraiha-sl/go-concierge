import { AsyncLocalStorage } from 'node:async_hooks';
import { AjvJsonSchemaValidator } from '@modelcontextprotocol/server/validators/ajv';
import { createOpenAPIServer, FastMCP } from '@prefecthq/fastmcp-ts/server';
import { isCredentialKey, type InspectorTrace } from '../inspector-trace.js';
import { fetchUpstream } from './upstream.js';
import { configuredHeaderEnv, isReservedHeader } from './config.js';
import { registerOperationExecution } from './execution.js';
import type { CapabilityExecution, ExecutionState, LoadedSource, RouteMetadata, RuntimeContext } from './types.js';

function normalizeSchemaTypes(schema: unknown): void {
  if (!schema || typeof schema !== 'object') return;
  if (Array.isArray(schema)) {
    for (const item of schema) normalizeSchemaTypes(item);
    return;
  }
  const record = schema as Record<string, any>;
  if (record.type === 'uuid') {
    record.type = 'string';
    record.format = 'uuid';
  }
  for (const key of ['properties', 'patternProperties', '$defs', 'definitions', 'dependencies', 'dependentSchemas']) {
    const children = record[key];
    if (children && typeof children === 'object') for (const child of Object.values(children)) normalizeSchemaTypes(child);
  }
  for (const key of ['items', 'prefixItems', 'additionalProperties', 'allOf', 'anyOf', 'oneOf', 'not', 'if', 'then', 'else']) {
    if (record[key] && typeof record[key] === 'object') normalizeSchemaTypes(record[key]);
  }
}

function aliasesFor(inputSchema: Record<string, any>): { inputSchema: Record<string, any>; aliases: Map<string, string>; renamed: Map<string, string> } {
  const properties = inputSchema.properties as Record<string, unknown> ?? {};
  const used = new Set(Object.keys(properties).filter(name => /^[a-zA-Z0-9_.-]{1,64}$/.test(name)));
  const aliases = new Map<string, string>();
  const renamed = new Map<string, string>();
  const normalized = Object.entries(properties).map(([name, schema]) => {
    if (/^[a-zA-Z0-9_.-]{1,64}$/.test(name)) return [name, schema];
    const base = name.replace(/[^a-zA-Z0-9_]+/g, '_').replace(/^_+|_+$/g, '').slice(0, 56) || 'argument';
    let alias = base;
    for (let suffix = 2; used.has(alias); suffix++) alias = base + '_' + suffix;
    used.add(alias);
    aliases.set(alias, name);
    renamed.set(name, alias);
    return [alias, schema];
  });
  return {
    inputSchema: {
      ...inputSchema,
      properties: Object.fromEntries(normalized),
      additionalProperties: false,
      ...(Array.isArray(inputSchema.required) ? { required: inputSchema.required.map((name: unknown) => renamed.get(String(name)) ?? name) } : {}),
    },
    aliases,
    renamed,
  };
}

function schemaHasBinaryFormat(schema: unknown): boolean {
  if (!schema || typeof schema !== 'object') return false;
  if (Array.isArray(schema)) return schema.some(schemaHasBinaryFormat);
  const record = schema as Record<string, any>;
  if (record.type === 'string' && record.format === 'binary') return true;
  const mappedChildren = ['properties', 'patternProperties', '$defs', 'definitions', 'dependencies', 'dependentSchemas']
    .flatMap(key => record[key] && typeof record[key] === 'object' ? Object.values(record[key]) : []);
  if (mappedChildren.some(schemaHasBinaryFormat)) return true;
  return ['items', 'prefixItems', 'additionalProperties', 'allOf', 'anyOf', 'oneOf', 'not', 'if', 'then', 'else']
    .some(key => schemaHasBinaryFormat(record[key]));
}

export function createSourceProvider(source: LoadedSource, runtime: AsyncLocalStorage<RuntimeContext>, execution: AsyncLocalStorage<ExecutionState>, timeoutMs: number, maxBytes: number, recordExecution: (entry: CapabilityExecution, trace: InspectorTrace) => void): { server: FastMCP; routes: Map<string, RouteMetadata> } {
  const routes = new Map<string, RouteMetadata>();
  const errors: string[] = [];
  const validator = new AjvJsonSchemaValidator();
  const byRoute = new Map(source.capabilities.map(capability => [capability.execution.method + ' ' + capability.execution.path, capability]));
  const baseUrl = source.baseUrl.href.replace(/\/$/, '');
  const server = createOpenAPIServer({
    spec: source.spec,
    name: 'capability-source-' + source.identity.id,
    version: '0.0.1',
    validateOutput: false,
    client: {
      baseUrl,
      timeoutMs,
      auth: {
        async getHeaders() {
          const current = runtime.getStore();
          if (!current?.accessToken) throw new Error('REQUEST_AUTH_CONTEXT_MISSING');
          return { ...current.upstreamHeaders, authorization: 'Bearer ' + current.accessToken };
        },
      },
      fetch: (input, init) => fetchUpstream(input, init, source, runtime, execution, timeoutMs, maxBytes),
    },
    routeMapFn: route => source.exposure.get(route.method.toUpperCase() + ' ' + route.path) === true ? 'tool' : 'exclude',
    componentFn: (route, component) => {
      if (component.kind !== 'tool') return;
      const capability = byRoute.get(route.method.toUpperCase() + ' ' + route.path);
      if (!capability) { errors.push('Tool sem capability registrada na source ' + source.identity.id); return; }
      try {
        for (const mapping of Object.values(route.parameterMap)) {
          if (mapping.location === 'header' && isReservedHeader(mapping.openapiName)) {
            errors.push('Header reservado não pode ser argumento de tool: ' + mapping.openapiName + ' na source ' + source.identity.id);
            return;
          }
          if (mapping.location === 'header' && isCredentialKey(mapping.openapiName) && !configuredHeaderEnv(source.config, mapping.openapiName)) {
            errors.push('Header de credencial requer configuração headerEnv na source ' + source.identity.id + ': ' + mapping.openapiName);
            return;
          }
        }
        normalizeSchemaTypes(component.inputSchema);
        component.name = capability.toolName;
        const normalized = aliasesFor(component.inputSchema as Record<string, any>);
        const configuredHeaders = Object.entries(route.parameterMap).flatMap(([name, mapping]) => {
          if (mapping.location !== 'header') return [];
          const envName = configuredHeaderEnv(source.config, mapping.openapiName);
          if (!envName) return [];
          const parameter = route.parameters.find(item => item.location === 'header' && item.name.toLowerCase() === mapping.openapiName.toLowerCase());
          return [{ argumentName: name, headerName: mapping.openapiName.toLowerCase(), envName, required: parameter?.required ?? false }];
        });
        const operationKey = capability.execution.method + ' ' + capability.execution.path;
        const preparedHeaders = (source.config.preparedHeaders?.[operationKey] ?? []).map(header => {
          const mapping = Object.entries(route.parameterMap).find(([, item]) => item.location === 'header' && item.openapiName.toLowerCase() === header.toLowerCase());
          const parameter = route.parameters.find(item => item.location === 'header' && item.name.toLowerCase() === header.toLowerCase());
          if (!mapping || !parameter) throw new Error('Header preparado ausente na OpenAPI: ' + header + ' em ' + operationKey);
          return { argumentName: mapping[0], headerName: parameter.name, required: parameter.required ?? false };
        });
        const properties = normalized.inputSchema.properties as Record<string, unknown>;
        for (const configured of [...configuredHeaders, ...preparedHeaders]) {
          delete properties[normalized.renamed.get(configured.argumentName) ?? configured.argumentName];
          delete route.parameterMap[configured.argumentName];
        }
        if (Array.isArray(normalized.inputSchema.required)) {
          const hiddenNames = new Set([...configuredHeaders, ...preparedHeaders].map(item => normalized.renamed.get(item.argumentName) ?? item.argumentName));
          normalized.inputSchema.required = normalized.inputSchema.required.filter((name: unknown) => !hiddenNames.has(String(name)));
        }
        component.inputSchema = normalized.inputSchema;
        const parameters = Object.fromEntries(Object.entries(route.parameterMap).map(([name, mapping]) => [normalized.renamed.get(name) ?? name, { name: mapping.openapiName, in: mapping.location }]));
        const upstreamHeaders = Object.fromEntries(configuredHeaders.flatMap(item => {
          const value = source.headers[item.headerName];
          return value ? [[item.headerName, value]] : [];
        }));
        const missingRequiredHeaders = configuredHeaders.filter(item => item.required && !source.headers[item.headerName]).map(item => item.envName);
        if (schemaHasBinaryFormat(normalized.inputSchema)) component.description = (component.description ?? '') + ' Limitação: nesta interface MCP baseada em JSON, campos OpenAPI format=binary são enviados como texto no multipart; o envio de arquivo binário não é suportado.';
        routes.set(capability.toolName, {
          capability,
          pathArguments: Object.entries(route.parameterMap).filter(([, mapping]) => mapping.location === 'path').map(([name]) => normalized.renamed.get(name) ?? name),
          argumentAliases: normalized.aliases,
          parameters,
          upstreamHeaders,
          missingRequiredHeaders,
          requiredPreparedHeaders: preparedHeaders.filter(item => item.required).map(item => item.headerName),
          validate: validator.getValidator(component.inputSchema),
        });
        capability.definition = {
          name: capability.toolName,
          ...(typeof component.description === 'string' ? { description: component.description } : {}),
          inputSchema: component.inputSchema as Record<string, unknown>,
          ...(component.outputSchema && typeof component.outputSchema === 'object' ? { outputSchema: component.outputSchema as Record<string, unknown> } : {}),
        };
      } catch (error) { errors.push(error instanceof Error && error.message.startsWith('Header preparado ausente na OpenAPI:') ? error.message : 'Falha ao normalizar a Tool ' + capability.toolName + ' na source ' + source.identity.id); }
    },
    serverOptions: { http: { cors: false }, dnsRebinding: { enabled: true } },
  });
  if (errors.length || routes.size !== source.capabilities.length || source.capabilities.some(capability => !capability.definition)) {
    void server.close();
    throw new Error(errors[0] ?? 'O catálogo gerado está incompleto na source ' + source.identity.id);
  }
  registerOperationExecution(server, source, routes, runtime, execution, recordExecution);
  return { server, routes };
}
