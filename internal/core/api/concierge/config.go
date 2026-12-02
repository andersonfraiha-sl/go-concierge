package conciergeapi

import (
	"errors"
	"strings"
)

// Config é o que o boot confere antes de abrir qualquer porta.
type Config struct {
	Ambiente     string // AMBIENTE: vazio ou dev, hml, prd
	AtendeSecret string // ATENDE_API_SECRET: segredo do HMAC do webhook real
	// GANCHOS_SEGREDO_EXPORTACAO: segredo do HMAC que assina a exportação de regras
	SegredoExportacao string
	// INTEGRACAO_CHAVE: chave de serviço da rota de integração com o Nexus; vazia desliga a rota
	IntegracaoChave string
	MCPProxyChave   string
	ExecucaoChave   string
}

var (
	errSegredoExportacao  = errors.New("GANCHOS_SEGREDO_EXPORTACAO vazio fora de dev: a exportação de regras não teria assinatura")
	errChaveMCPProxyCurta = errors.New("MCP_PROXY_CHAVE com menos de 32 caracteres")
	errChaveExecucaoCurta = errors.New("EXECUCAO_CHAVE com menos de 32 caracteres")
)

func normalizarConfig(c Config) Config {
	c.Ambiente = strings.ToLower(strings.TrimSpace(c.Ambiente))
	c.MCPProxyChave = strings.TrimSpace(c.MCPProxyChave)
	c.ExecucaoChave = strings.TrimSpace(c.ExecucaoChave)
	return c
}

func validarConfig(c Config) error {
	c = normalizarConfig(c)
	if !ehDesenvolvimento(c.Ambiente) && c.SegredoExportacao == "" {
		return errSegredoExportacao
	}
	if c.IntegracaoChave != "" && len(c.IntegracaoChave) < minimoDaChave {
		return errChaveDeIntegracaoCurta
	}
	if c.MCPProxyChave != "" && len(c.MCPProxyChave) < minimoDaChave {
		return errChaveMCPProxyCurta
	}
	if c.ExecucaoChave != "" && len(c.ExecucaoChave) < minimoDaChave {
		return errChaveExecucaoCurta
	}
	return nil
}

// telefoneMockB2C: o token B2C é de um telefone só. Com AMBIENTE=dev (e só nele), o webhook
// real troca o telefone de todo evento por esse, para testar com qualquer número. Fora de
// dev devolve vazio: misturaria os moradores num contato só.
func telefoneMockB2C(ambiente, telefoneB2C string) string {
	if ambiente != "dev" {
		return ""
	}
	return telefoneB2C
}
