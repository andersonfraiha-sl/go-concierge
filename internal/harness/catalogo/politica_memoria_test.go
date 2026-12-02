package catalogo_test

import (
	"strings"
	"testing"

	"go-concierge/internal/harness/catalogo"
	semente "go-concierge/seeds/catalogo"
)

func TestPoliticaDeMemoriaNaoEntraNaProjecao(t *testing.T) {
	cat, err := catalogo.Novo(map[string][]byte{
		"agentes/concierge/agent.yaml":                        []byte("nome: concierge\ntipo: operador\n"),
		"agentes/concierge/rules/politicas.md":                []byte("regra comum"),
		"agentes/concierge/" + semente.CaminhoPoliticaMemoria: []byte("instrucao exclusiva do extrator"),
	}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := cat.ResolveAgente("agentes/concierge")
	if err != nil {
		t.Fatal(err)
	}
	a, err := cat.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := cat.ProjecaoCom(a, nil)
	if strings.Contains(p, "instrucao exclusiva do extrator") || !strings.Contains(p, "regra comum") {
		t.Fatalf("projeção = %s", p)
	}
}
