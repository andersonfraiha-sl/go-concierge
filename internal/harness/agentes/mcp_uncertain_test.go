package agentes

import (
	"errors"
	"testing"

	"go-concierge/internal/recurso"
)

func TestValorMCPParaCriarVisitaConfiaNaExecucaoMCP(t *testing.T) {
	const nome = "gruvi.bff.building-operation.create-visit-controller-handle"
	testes := []struct {
		nome  string
		valor any
	}{
		{"pending com link", map[string]any{"visit": map[string]any{"clearance_status": "PENDING", "shareable_link": "https://example.test/visits/1"}}},
		{"status não autorizado", map[string]any{"success": false, "visit": map[string]any{"clearance_status": "NON_AUTHORIZED"}}},
		{"sem campos de visita", map[string]any{}},
		{"corpo vazio", nil},
	}
	for _, teste := range testes {
		t.Run(teste.nome, func(t *testing.T) {
			resultado, err := valorMCP(nome, &recurso.Resultado{Valor: teste.valor})
			if err != nil {
				t.Fatalf("execução MCP bem-sucedida não deve falhar pela forma do corpo: resultado=%v erro=%v", resultado, err)
			}
		})
	}

	_, err := valorMCP(nome, &recurso.Resultado{Falhou: true, Texto: "recusada por regra funcional"})
	var incerto *resultadoMCPIncerto
	if err == nil || errors.As(err, &incerto) {
		t.Fatalf("erro explícito do MCP deve continuar distinto da incerteza, veio %v", err)
	}

	_, err = valorMCP(nome, nil)
	if !errors.As(err, &incerto) {
		t.Fatalf("ausência da resposta da execução deve continuar incerta, veio %v", err)
	}

	_, err = valorMCP("gruvi.bff.building-operation.fetch-visit-reasons-controller-handle", &recurso.Resultado{Valor: map[string]any{"success": false, "error": "motivo indisponível"}})
	if err == nil || errors.As(err, &incerto) {
		t.Fatalf("falha funcional de outra tool deve continuar sendo erro explícito, veio %v", err)
	}
}
