import { readFile } from 'node:fs/promises';
import type { IncomingMessage, ServerResponse } from 'node:http';
import type { InspectorTrace } from '../inspector-trace.js';
import { serializeCapabilityTool } from './views.js';
import type { CapabilityExecution, CapabilityRegistry, RouteMetadata } from './types.js';

interface InspectorContext {
  views: ReadonlyMap<string, { sourceIds: string[] }>;
  registry?: CapabilityRegistry;
  routes: ReadonlyMap<string, RouteMetadata>;
  url: () => string;
}

function send(response: ServerResponse, status: number, message: string, headers: Record<string, string> = {}): void {
  response.writeHead(status, { 'cache-control': 'no-store', 'content-type': 'text/plain; charset=utf-8', ...headers });
  response.end(message);
}

function sendJson(response: ServerResponse, status: number, value: unknown): void {
  response.writeHead(status, { 'cache-control': 'no-store', 'content-type': 'application/json; charset=utf-8' });
  response.end(JSON.stringify(value));
}

export class CapabilityInspector {
  private executions: CapabilityExecution[] = [];
  private traces = new Map<string, InspectorTrace>();
  private inspectorHtml = '';

  constructor(private readonly context: () => InspectorContext) {}

  async load(): Promise<void> {
    this.inspectorHtml = await readFile(new URL('./inspector.html', import.meta.url), 'utf8');
  }

  clear(): void {
    this.executions = [];
    this.traces.clear();
    this.inspectorHtml = '';
  }

  private viewDetails() {
    const { views, registry } = this.context();
    return [...views.keys()].sort().map(path => {
      const view = views.get(path)!;
      const sources = registry?.sources.filter(source => view.sourceIds.includes(source.id)) ?? [];
      return {
        path,
        label: path === '/mcp' ? 'Catálogo completo' : path.slice(5).split('/').join(' / '),
        sources,
      };
    });
  }

  recordExecution(entry: CapabilityExecution, trace: InspectorTrace): void {
    this.executions.push(entry);
    this.traces.set(entry.id, trace);
    if (this.executions.length > 50) this.traces.delete(this.executions.shift()!.id);
  }

  private executionsForView(viewPath: string): CapabilityExecution[] | undefined {
    const view = this.context().views.get(viewPath);
    if (!view) return undefined;
    if (viewPath === '/mcp') return [...this.executions];
    const sourceIds = new Set(view.sourceIds);
    return this.executions.filter(entry => sourceIds.has(entry.sourceId));
  }

  async handle(request: IncomingMessage, response: ServerResponse, url: URL): Promise<boolean> {
    const inspectorPath = url.pathname === '/' || ['/api/views', '/api/tools', '/api/executions', '/api/execution'].includes(url.pathname);
    if (!inspectorPath) return false;
    if (request.method !== 'GET') {
      send(response, 405, 'Método não permitido', { allow: 'GET' });
      return true;
    }
    if (url.pathname === '/') {
      response.writeHead(200, { 'cache-control': 'no-store', 'content-type': 'text/html; charset=utf-8' });
      response.end(this.inspectorHtml);
      return true;
    }
    if (url.pathname === '/api/views') {
      sendJson(response, 200, { views: this.viewDetails() });
      return true;
    }
    if (url.pathname === '/api/tools') {
      const { views, registry, routes, url: serverUrl } = this.context();
      const viewPath = url.searchParams.get('view') ?? '/mcp';
      const view = views.get(viewPath);
      if (!view) { sendJson(response, 404, { error: 'View MCP não encontrada.' }); return true; }
      const capabilities = registry?.capabilities.filter(capability => view.sourceIds.includes(capability.source.id)) ?? [];
      const tools = capabilities.flatMap(capability => {
        const route = routes.get(capability.toolName);
        const tool = route ? serializeCapabilityTool(capability, route) : undefined;
        return tool ? [tool] : [];
      });
      const mcpUrl = new URL(viewPath, serverUrl());
      const excluded = view.sourceIds.reduce((total, sourceId) => total + (registry?.excludedBySource[sourceId] ?? 0), 0);
      sendJson(response, 200, { tools, mcpUrl: mcpUrl.href, excluded, view: viewPath, sources: this.viewDetails().find(item => item.path === viewPath)?.sources ?? [], implementation: 'fastmcp-ts' });
      return true;
    }
    if (url.pathname === '/api/executions') {
      const viewPath = url.searchParams.get('view') ?? '/mcp';
      const executions = this.executionsForView(viewPath);
      if (!executions) { sendJson(response, 404, { error: 'View MCP não encontrada.' }); return true; }
      sendJson(response, 200, { executions, view: viewPath });
      return true;
    }
    const id = url.searchParams.get('id') ?? '';
    const viewPath = url.searchParams.get('view') ?? '/mcp';
    const allowedExecutions = this.executionsForView(viewPath);
    const execution = allowedExecutions?.find(entry => entry.id === id);
    const trace = execution ? this.traces.get(id) : undefined;
    if (execution && trace) sendJson(response, 200, { execution, trace });
    else sendJson(response, 404, { error: 'Chamada não encontrada, removida ou fora da view selecionada.' });
    return true;
  }
}
