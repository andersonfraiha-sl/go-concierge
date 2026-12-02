# Repasse MCP

O Backdoor encaminha `/mcp/` ao Concierge sem acrescentar credenciais. O repasse só é registrado quando `MCP_URL` e `MCP_PROXY_CHAVE` estão configurados; a chave deve ter ao menos 32 caracteres. Sem chave, a rota responde 404.

Cada cliente envia `X-Concierge-MCP-Key` com a chave de serviço e `Authorization: Bearer <token do provider>`. A chave é validada pelo Concierge e removida antes do repasse; o Bearer original é encaminhado intacto ao servidor MCP. Chave ausente ou inválida, ou Bearer ausente, recebem 401 antes de alcançar o MCP. O MCP configurado valida o formato do Bearer e o encaminha ao serviço de destino, responsável pela autorização.

O Inspector e outros clientes que acessavam o repasse devem configurar os dois cabeçalhos. A chave de serviço não é compartilhada com o servidor MCP nem substitui o token do provider.
