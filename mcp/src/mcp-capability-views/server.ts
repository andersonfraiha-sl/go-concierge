import { AsyncLocalStorage } from 'node:async_hooks';
import { once } from 'node:events';
import { createServer as createHttpServer, type IncomingMessage, type Server as NodeHttpServer, type ServerResponse } from 'node:http';
import { FastMCP } from '@prefecthq/fastmcp-ts/server';
import { isLoopback } from './config.js';
import { loadRegistry } from './registry.js';
import { CapabilityInspector } from './inspector.js';
import { createSourceProvider } from './provider.js';
import { redactSecrets } from './upstream.js';
import { addCapabilityMetadata, buildViews, type CapabilityPublishedTool } from './views.js';
import type { CapabilityRegistry, CapabilityViewsServerConfig, ExecutionState, RouteMetadata, RuntimeContext } from './types.js';
export { capabilityViewsConfigFromEnv } from './config.js';
export type * from './types.js';

function send(response: ServerResponse, status: number, message: string, headers: Record<string, string> = {}): void {
  response.writeHead(status, { 'cache-control': 'no-store', 'content-type': 'text/plain; charset=utf-8', ...headers });
  response.end(message);
}

async function readBody(request: IncomingMessage, maxBytes: number): Promise<Buffer> {
  const declaredSize = Number(request.headers['content-length']);
  if (Number.isFinite(declaredSize) && declaredSize > maxBytes) throw new Error('REQUEST_TOO_LARGE');
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of request) {
    const buffer = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
    size += buffer.byteLength;
    if (size > maxBytes) throw new Error('REQUEST_TOO_LARGE');
    chunks.push(buffer);
  }
  return Buffer.concat(chunks);
}

export class CapabilityViewsServer {
  private httpServer?: NodeHttpServer;
  private readonly runtime = new AsyncLocalStorage<RuntimeContext>();
  private readonly execution = new AsyncLocalStorage<ExecutionState>();
  private readonly sourceServers = new Map<string, FastMCP>();
  private readonly routes = new Map<string, RouteMetadata>();
  private views = new Map<string, { server: FastMCP; sourceIds: string[] }>();
  private controllers = new Set<AbortController>();
  private readonly inspector = new CapabilityInspector(() => ({ views: this.views, registry: this.registry, routes: this.routes, url: () => this.url }));
  registry?: CapabilityRegistry;

  constructor(private readonly config: CapabilityViewsServerConfig) {}

  get url(): string {
    const address = this.httpServer?.address();
    if (!address || typeof address === 'string') throw new Error('O servidor Capability Views não está em execução');
    return 'http://' + (address.address.includes(':') ? '[' + address.address + ']' : address.address) + ':' + address.port + '/mcp';
  }

  get viewPaths(): string[] {
    return [...this.views.keys()].sort();
  }

  get inspectorUrl(): string {
    return this.url.replace(/\/mcp$/, '/');
  }

  get viewUrls(): string[] {
    return this.viewPaths.map(path => new URL(path, this.url).href);
  }

  async start(): Promise<this> {
    if (this.httpServer) throw new Error('O servidor Capability Views já foi iniciado');
    const host = this.config.host ?? '127.0.0.1';
    const port = this.config.port ?? 3336;
    const timeoutMs = this.config.httpTimeoutMs ?? 10000;
    const maxResponseBytes = this.config.httpMaxResponseBytes ?? 1048576;
    const maxRequestBytes = this.config.maxRequestBodyBytes ?? 4194304;
    if (!isLoopback(host)) throw new Error('MCP_VIEWS_HOST deve ser loopback nesta POC local');
    if (!Number.isInteger(port) || port < 0 || port > 65535) throw new Error('MCP_VIEWS_PORT inválida');
    if (![timeoutMs, maxResponseBytes, maxRequestBytes].every(value => Number.isSafeInteger(value) && value > 0)) throw new Error('Limites HTTP devem ser inteiros positivos');
    const { registry, loaded } = await loadRegistry(this.config.sources, this.config.resolvedSourceHeaders, this.config.toolNameBuilder, timeoutMs, maxResponseBytes);
    this.registry = registry;
    try {
      await this.inspector.load();
      this.routes.clear();
      for (const source of loaded) {
        if (!source.capabilities.length) continue;
        const provider = createSourceProvider(source, this.runtime, this.execution, timeoutMs, maxResponseBytes, (entry, trace) => this.inspector.recordExecution(entry, trace));
        this.sourceServers.set(source.identity.id, provider.server);
        for (const [name, metadata] of provider.routes) this.routes.set(name, metadata);
      }
      this.views = buildViews(registry, this.sourceServers);
      for (const { server } of this.views.values()) {
        server.use({
          onListTools: async (_context, next) => {
            const result = await next() as { tools: CapabilityPublishedTool[] };
            result.tools = result.tools.map(tool => {
              const route = this.routes.get(tool.name);
              return route ? addCapabilityMetadata(tool, route) : tool;
            });
            return result;
          },
        });
      }
      const httpServer = createHttpServer((request, response) => { void this.handle(request, response); });
      this.httpServer = httpServer;
      await new Promise<void>((resolve, reject) => {
        const onError = (error: Error) => { httpServer.off('listening', onListening); reject(error); };
        const onListening = () => { httpServer.off('error', onError); resolve(); };
        httpServer.once('error', onError);
        httpServer.once('listening', onListening);
        httpServer.listen(port, host);
      });
      return this;
    } catch (error) {
      await this.close();
      throw error;
    }
  }

  async close(): Promise<void> {
    for (const controller of this.controllers) controller.abort();
    this.controllers.clear();
    const server = this.httpServer;
    this.httpServer = undefined;
    if (server?.listening) {
      const closed = new Promise<void>(resolve => server.close(() => resolve()));
      server.closeAllConnections();
      await closed;
    }
    const all = new Set<FastMCP>([...this.views.values()].map(view => view.server));
    for (const source of this.sourceServers.values()) all.add(source);
    await Promise.all([...all].map(mcp => mcp.close().catch(() => undefined)));
    this.sourceServers.clear();
    this.routes.clear();
    this.views.clear();
    this.registry = undefined;
    this.inspector.clear();
  }

  private allowedOrigins(): Set<string> {
    const address = this.httpServer?.address();
    if (!address || typeof address === 'string') return new Set();
    return new Set(['127.0.0.1', 'localhost', '[::1]'].map(host => 'http://' + host + ':' + address.port));
  }

  private validateHostAndOrigin(request: IncomingMessage): boolean {
    const allowed = this.allowedOrigins();
    const host = request.headers.host;
    if (typeof host !== 'string') return false;
    const address = this.httpServer?.address();
    if (!address || typeof address === 'string') return false;
    const authorities = new Set(['127.0.0.1', 'localhost', '[::1]'].map(name => name + ':' + address.port));
    if (!authorities.has(host.toLowerCase())) return false;
    const requestOrigin = request.headers.origin;
    if (requestOrigin === undefined) return true;
    if (typeof requestOrigin !== 'string') return false;
    try { return allowed.has(new URL(requestOrigin).origin) && new URL(requestOrigin).pathname === '/' && !new URL(requestOrigin).search && !new URL(requestOrigin).hash; } catch { return false; }
  }

  private async handle(request: IncomingMessage, response: ServerResponse): Promise<void> {
    const controller = new AbortController();
    this.controllers.add(controller);
    const onAborted = () => controller.abort();
    const onClosed = () => { if (!response.writableEnded) controller.abort(); };
    request.once('aborted', onAborted);
    response.once('close', onClosed);
    try {
      if (!this.validateHostAndOrigin(request)) { send(response, 403, 'Host ou Origin não permitido'); return; }
      const host = request.headers.host!;
      const rawTarget = request.url ?? '/';
      if (!rawTarget.startsWith('/') || rawTarget.startsWith('//')) { send(response, 400, 'Request inválida'); return; }
      let url: URL;
      try { url = new URL(rawTarget, 'http://' + host); } catch { send(response, 400, 'Request inválida'); return; }
      if (url.pathname !== rawTarget.split('?', 1)[0]) { send(response, 400, 'Request inválida'); return; }
      if (await this.inspector.handle(request, response, url)) return;
      const view = this.views.get(url.pathname);
      if (!view) { send(response, 404, 'View MCP não encontrada'); return; }
      if (!['POST', 'GET', 'DELETE'].includes(request.method ?? '')) { send(response, 405, 'Método não permitido', { allow: 'POST, GET, DELETE' }); return; }
      if (request.method === 'POST') {
        const contentType = request.headers['content-type'];
        if (typeof contentType !== 'string' || contentType.split(';', 1)[0]!.trim().toLowerCase() !== 'application/json') { send(response, 415, 'Content-Type deve ser application/json'); return; }
      }
      const authorization = request.headers.authorization;
      const match = typeof authorization === 'string' ? /^Bearer ([A-Za-z0-9._~+/-]+=*)$/i.exec(authorization) : null;
      if (!match) { send(response, 401, 'Unauthorized', { 'www-authenticate': 'Bearer' }); return; }
      let verified;
      try { verified = await this.config.requestTokenVerifier.verify(match[1]!); } catch { send(response, 401, 'Unauthorized', { 'www-authenticate': 'Bearer' }); return; }
      const body = request.method === 'POST' ? await readBody(request, this.config.maxRequestBodyBytes ?? 4194304) : Buffer.alloc(0);
      if (controller.signal.aborted) return;
      const bodyText = body.toString('utf8');
      const init: RequestInit & { duplex?: 'half' } = {
        method: request.method,
        headers: request.headers as HeadersInit,
        signal: controller.signal,
        ...(request.method === 'POST' ? { body: bodyText, duplex: 'half' as const } : {}),
      };
      const webRequest = new Request(url, init);
      const authInfo = {
        token: verified.token,
        clientId: verified.clientId ?? 'authenticated-client',
        scopes: verified.scopes,
        expiresAt: verified.expiresAt,
        extra: verified.claims,
      };
      const runtime: RuntimeContext = { accessToken: verified.token, secrets: [verified.token], signal: controller.signal, viewPath: url.pathname };
      const mcpResponse = await this.runtime.run(runtime, () => view.server.fetch(webRequest, { authInfo }));
      if (controller.signal.aborted || response.destroyed) { await mcpResponse.body?.cancel(); return; }
      response.statusCode = mcpResponse.status;
      response.statusMessage = redactSecrets(mcpResponse.statusText, runtime.secrets);
      for (const [name, value] of mcpResponse.headers) response.setHeader(name, redactSecrets(value, runtime.secrets));
      if (!mcpResponse.body) { response.end(); return; }
      const reader = mcpResponse.body.getReader();
      const cancelReader = () => { void reader.cancel().catch(() => undefined); };
      controller.signal.addEventListener('abort', cancelReader, { once: true });
      try {
        while (!controller.signal.aborted) {
          const chunk = await reader.read();
          if (chunk.done) break;
          if (!response.write(Buffer.from(chunk.value))) await once(response, 'drain', { signal: controller.signal });
        }
      } finally {
        controller.signal.removeEventListener('abort', cancelReader);
        reader.releaseLock();
      }
      if (!controller.signal.aborted && !response.writableEnded) response.end();
    } catch (error) {
      if (error instanceof Error && error.message === 'REQUEST_TOO_LARGE') {
        if (!response.headersSent) send(response, 413, 'Request muito grande');
        else response.destroy();
      } else if (controller.signal.aborted || response.destroyed) {
        return;
      } else if (!response.headersSent) {
        send(response, 500, 'Falha ao processar request MCP');
      } else response.destroy();
    } finally {
      request.off('aborted', onAborted);
      response.off('close', onClosed);
      this.controllers.delete(controller);
    }
  }
}
