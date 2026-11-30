# Servidor MCP

O servidor TypeScript/FastMCP publica a OpenAPI versionada `building-operation.json` como 31 tools BO. O concierge envia o Bearer em cada request; a API de destino realiza a autorização. As views `/mcp`, `/mcp/gruvi`, `/mcp/gruvi/bff` e `/mcp/gruvi/bff/building-operation` agrupam as mesmas tools por hierarquia. O Inspector local fica em `/`.

No Compose, o MCP usa a rede do concierge e escuta em loopback na porta 3337, sem publicação direta. O repasse pelo host é `http://127.0.0.1:8090/mcp/gruvi/bff`. Para execução local com Node.js 26:

```sh
npm ci
npm run start:mcp:catalog-agent
# desenvolvimento: npm run dev:mcp:catalog-agent
```

Configure `MCP_VIEWS_UPSTREAM_BASE_URL` no ambiente ou no `.env` local. `MCP_VIEWS_OPENAPI_PATH` altera o arquivo BO; `OPENAPI_PATH` e `UPSTREAM_BASE_URL` continuam aceitos como fallback. Veja `.env.example`. Use `npm test` e `npm run typecheck` para validar.

## Fontes

Para cadastrar uma fonte, crie sua definição em `src/sources/` e inclua-a em `configuredSources` de `src/sources/index.ts`. Cada fonte informa `id`, `hierarchy`, `upstreamBaseUrl` e `document: { file: 'arquivo.json' }` ou `document: { url: 'https://exemplo/spec.json' }`. O campo anterior `openapiPath` também é aceito. O arquivo é lido no startup; a URL é baixada uma vez, sem credenciais de negócio, com `HTTP_TIMEOUT_MS` e `HTTP_MAX_RESPONSE_BYTES`. HTTP é aceito somente em loopback; fora dele use HTTPS. Falhas identificam a fonte sem exibir a URL.

`MCP_VIEWS_SOURCES_JSON` substitui o cadastro padrão por uma lista JSON com os mesmos campos de dados, inclusive `headerEnv`, mas funções devem ser cadastradas em TypeScript. `headerEnv` associa nomes de headers a nomes de variáveis de ambiente; seus valores não são argumentos das tools. O Bearer continua vindo exclusivamente da request MCP.

Uma fonte TypeScript pode declarar `publish: ({ method, path, operationId }) => boolean` para restringir a publicação; `x-mcp: false` continua prevalecendo. Também pode declarar `handlers` indexados por `MÉTODO /path` existente na OpenAPI. O handler recebe `arguments` validados e `execute(headers?)`, que chama a operação padrão com os headers adicionais. Não é possível substituir Authorization, headers reservados ou os configurados em `headerEnv`. URL de destino, credenciais, limites e cancelamento permanecem centralizados. O cadastro inválido impede o startup.

Para um handler preparar um header definido na OpenAPI, declare-o em `preparedHeaders`, indexado pela mesma operação publicada. Apenas esses headers deixam de aparecer nos argumentos e em `required`; os demais parâmetros continuam publicados e validados. Em cada chamada a `execute`, os headers declarados como obrigatórios na OpenAPI precisam ter valor não vazio, independentemente de maiúsculas e minúsculas no nome; caso contrário, a chamada retorna erro sem enviar HTTP. A declaração exige handler, operação publicada e headers existentes na operação, sem duplicatas ou conflito com headers reservados, credenciais ou `headerEnv`. Os handlers existentes podem continuar enviando headers adicionais sem declaração.

O tipo público `OperationHandler` recebe e retorna um `CallToolResult` do SDK MCP. Valores de credenciais do contexto, de `headerEnv` e de headers adicionais identificados como credenciais são ocultados nos resultados e diagnósticos; valores de headers comuns são preservados. Cada chamada a `execute` mantém seus próprios headers e segredos, inclusive quando executada em paralelo.

```ts
const fonte = {
  id: 'exemplo',
  hierarchy: { domain: 'exemplo', service: 'api' },
  document: { file: 'exemplo.json' },
  upstreamBaseUrl: 'http://127.0.0.1:3344',
  publish: ({ path }: { path: string }) => path !== '/interno',
  preparedHeaders: { 'GET /itens': ['X-Unidade'] },
  handlers: {
    'GET /itens': async ({ arguments: args, execute }: Parameters<OperationHandler>[0]) =>
      execute({ 'X-Unidade': `unidade-${args.id}` }),
  },
};
```

O exemplo pressupõe que `GET /itens` declara o header `X-Unidade` e o parâmetro de negócio `id` na OpenAPI; importe `OperationHandler` de `mcp-capability-views/server.js`.

O transporte upstream limita tamanho e tempo de resposta, não segue redirects e redige as credenciais conhecidas. A interface JSON não envia arquivos binários reais em campos multipart `format=binary`.

A desconexão da request HTTP cancela a chamada upstream. A notificação MCP `notifications/cancelled` enviada separadamente pelo cliente não interrompe a chamada upstream nesta implementação.
