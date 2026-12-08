package arquivos

import (
	"bytes"
	"testing"

	"go-concierge/internal/harness/pedidos"
)

func TestEdicaoDoYAMLBoletoPreservaFluxoDeclarativo(t *testing.T) {
	const rel = "agentes/concierge/agentes/boleto"
	c := catalogoDeTeste(t)
	antes, err := c.LerArquivo(rel, CasoYAML)
	if err != nil {
		t.Fatal(err)
	}
	alterado := bytes.Replace(antes, []byte("Não consegui consultar o boleto."), []byte("A consulta do boleto está indisponível."), 1)
	if bytes.Equal(antes, alterado) {
		t.Fatal("texto esperado não encontrado")
	}
	if err := c.SalvarArquivo(rel, CasoYAML, alterado); err != nil {
		t.Fatal(err)
	}
	salvo, err := c.LerArquivo(rel, CasoYAML)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(salvo, alterado) {
		t.Fatal("edição YAML alterada na gravação")
	}
	caso, err := ParseCaso(salvo)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := pedidos.ContratoDe(caso)
	if err != nil || !ct.Declarativo {
		t.Fatalf("fluxo inválido após edição: %v", err)
	}
	lido, err := c.LerFluxo(rel)
	if err != nil || temNivel(lido.Problemas, nivelErro) {
		t.Fatalf("Studio não lê fluxo: %+v %v", lido.Problemas, err)
	}
}
