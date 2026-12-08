package pedidos

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"go-concierge/internal/harness/conteudo"
)

type ambienteMidia struct {
	codigo   any
	fee      any
	erro     bool
	chamadas []string
}

func (a *ambienteMidia) Chamar(_ context.Context, _ string, recurso string, _ map[string]any, _ string) (any, error) {
	a.chamadas = append(a.chamadas, recurso)
	if a.erro {
		return nil, errors.New("indisponível")
	}
	switch {
	case strings.Contains(recurso, "get-company-by-document"):
		return []any{map[string]any{"unit": "101", "id_fastpass": float64(10)}}, nil
	case strings.Contains(recurso, "fetch-unit-packages"):
		return []any{map[string]any{"description": "Caixa", "id": "pacote"}}, nil
	case strings.Contains(recurso, "get-package-delivery-code"):
		return map[string]any{"delivery_code": a.codigo}, nil
	case strings.Contains(recurso, "get-unit-fee"):
		return a.fee, nil
	}
	return nil, errors.New("recurso desconhecido")
}
func contratoSemente(t *testing.T, nome string) *Contrato {
	t.Helper()
	raw, err := os.ReadFile("../../../seeds/catalogo/agentes/concierge/agentes/" + nome + "/caso.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := conteudo.ParseCaso(raw)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := ContratoDe(c)
	if err != nil {
		t.Fatal(err)
	}
	return ct
}
func pedidoMidia(ct *Contrato) *Pedido {
	return &Pedido{Protocolo: "P-TESTE", Estado: Coletando, Valores: map[string]any{"mes_vencimento": "2026-12"}, Rotulos: map[string]string{"mes_vencimento": "2026-12"}, Origens: map[string]string{}, Dados: map[string]any{}}
}
func avancarMidia(ct *Contrato, p *Pedido, a *ambienteMidia) Saida {
	return Avancar(context.Background(), ct, p, nil, a)
}
func registrarMidia(t *testing.T, p *Pedido, s Saida, res string) {
	t.Helper()
	if s.Tipo != "entrega" || s.Entrega == nil {
		t.Fatalf("esperava entrega: %+v", s)
	}
	if err := RegistrarEntrega(p, s.Entrega.Chave, res); err != nil {
		t.Fatal(err)
	}
}
func TestFluxoRetiradaEntregaEFallback(t *testing.T) {
	ct := contratoSemente(t, "codigo-retirada")
	a := &ambienteMidia{codigo: "  código exato  "}
	p := pedidoMidia(ct)
	s := avancarMidia(ct, p, a)
	if s.Entrega == nil || s.Entrega.Conteudo.Tipo != "imagem" || s.Entrega.Conteudo.QR != "  código exato  " {
		t.Fatalf("QR: %+v", s)
	}
	registrarMidia(t, p, s, "incerta")
	s = avancarMidia(ct, p, a)
	if s.Entrega == nil || s.Entrega.Conteudo.Tipo != "texto" || !strings.Contains(s.Entrega.Conteudo.Texto, "código exato") {
		t.Fatalf("fallback: %+v", s)
	}
	registrarMidia(t, p, s, "enviada")
	if s = avancarMidia(ct, p, a); s.Tipo != "concluido" || s.Texto != "" {
		t.Fatalf("fim: %+v", s)
	}
}
func TestFluxoRetiradaCodigoAusente(t *testing.T) {
	ct := contratoSemente(t, "codigo-retirada")
	p := pedidoMidia(ct)
	s := avancarMidia(ct, p, &ambienteMidia{codigo: "  "})
	if s.Entrega == nil || s.Entrega.Conteudo.Tipo != "texto" || !strings.Contains(s.Entrega.Conteudo.Texto, "indisponível") {
		t.Fatalf("ausente: %+v", s)
	}
}
func TestFluxoBoletoEsperaReenvioEPersistencia(t *testing.T) {
	ct := contratoSemente(t, "boleto")
	a := &ambienteMidia{fee: map[string]any{"fee": map[string]any{"is_available": true, "pdf_url": "https://exemplo.test/boleto"}}}
	p := pedidoMidia(ct)
	s := avancarMidia(ct, p, a)
	if s.Entrega == nil || s.Entrega.Conteudo.Tipo != "documento" {
		t.Fatalf("PDF: %+v", s)
	}
	primeira := s.Entrega.Chave
	raw, _ := json.Marshal(p)
	var salvo Pedido
	if err := json.Unmarshal(raw, &salvo); err != nil {
		t.Fatal(err)
	}
	p = &salvo
	if s = avancarMidia(ct, p, a); s.Entrega == nil || s.Entrega.Chave != primeira {
		t.Fatalf("retomada: %+v", s)
	}
	registrarMidia(t, p, s, "incerta")
	s = avancarMidia(ct, p, a)
	if s.Entrega == nil || s.Entrega.Conteudo.Tipo != "texto" {
		t.Fatalf("oferta: %+v", s)
	}
	registrarMidia(t, p, s, "enviada")
	if s = avancarMidia(ct, p, a); s.Tipo != "espera_entrega" {
		t.Fatalf("espera: %+v", s)
	}
	if ResponderEntrega(p, "qual o horário da piscina?") || !p.Fluxo.Esperando {
		t.Fatal("assunto diverso não deve causar reenvio")
	}
	if !ResponderEntrega(p, "não recebi") {
		t.Fatal("resposta não reconhecida")
	}
	s = avancarMidia(ct, p, a)
	if s.Entrega == nil || s.Entrega.Chave == primeira || s.Entrega.Conteudo.URL != "https://exemplo.test/boleto" {
		t.Fatalf("segunda entrega: %+v", s)
	}
	registrarMidia(t, p, s, "incerta")
	if s = avancarMidia(ct, p, a); s.Tipo != "transbordo" || s.Motivo == "" {
		t.Fatalf("transbordo: %+v", s)
	}
	if len(a.chamadas) != 2 {
		t.Fatalf("consultas repetidas: %v", a.chamadas)
	}
}
func TestFluxoBoletoCobrancaEConsulta(t *testing.T) {
	ct := contratoSemente(t, "boleto")
	for _, tc := range []struct {
		nome string
		fee  any
		erro bool
		tipo string
	}{{"nula", map[string]any{"fee": nil}, false, "entrega"}, {"indisponível", map[string]any{"fee": map[string]any{"is_available": false}}, false, "entrega"}, {"malformada", map[string]any{}, false, "transbordo"}, {"flag inválida", map[string]any{"fee": map[string]any{"is_available": "true"}}, false, "transbordo"}, {"sem PDF", map[string]any{"fee": map[string]any{"is_available": true}}, false, "transbordo"}, {"erro", nil, true, "transbordo"}} {
		t.Run(tc.nome, func(t *testing.T) {
			s := avancarMidia(ct, pedidoMidia(ct), &ambienteMidia{fee: tc.fee, erro: tc.erro})
			if s.Tipo != tc.tipo {
				t.Fatalf("%+v", s)
			}
		})
	}
}
func TestValidacaoFluxoRejeitaRotasECampos(t *testing.T) {
	for _, yaml := range []string{"id: x\nsteps:\n - id: a\n   finish: concluido\n   desconhecido: true\n", "id: x\nsteps:\n - id: a\n   effect: {type: send, content: {kind: text, text: oi}}\n   routes: {enviada: b, falha: b}\n - id: b\n   finish: concluido\n", "id: x\nsteps:\n - id: a\n   switch: [{when: {surpresa: x}, next: b}, {next: b}]\n - id: b\n   finish: concluido\n"} {
		c, err := conteudo.ParseCaso([]byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = ContratoDe(c); err == nil {
			t.Fatalf("aceitou fluxo inválido: %s", yaml)
		}
	}
}

func TestResultadoTardioNaoReabreNemRepete(t *testing.T) {
	ct := contratoSemente(t, "boleto")
	a := &ambienteMidia{fee: map[string]any{"fee": map[string]any{"is_available": true, "pdf_url": "https://exemplo.test/a"}}}
	p := pedidoMidia(ct)
	s := avancarMidia(ct, p, a)
	chave := s.Entrega.Chave
	registrarMidia(t, p, s, "incerta")
	s = avancarMidia(ct, p, a)
	registrarMidia(t, p, s, "enviada")
	avancarMidia(ct, p, a)
	if !ResponderEntrega(p, "recebi") {
		t.Fatal("recebimento não reconhecido")
	}
	if s = avancarMidia(ct, p, a); s.Tipo != "concluido" {
		t.Fatalf("fim: %+v", s)
	}
	if err := RegistrarEntrega(p, chave, "enviada"); err != nil {
		t.Fatal(err)
	}
	if err := RegistrarEntrega(p, chave, "enviada"); err != nil {
		t.Fatal(err)
	}
	if p.Estado != Concluido || p.Fluxo.Entregas[chave] != "incerta" || p.Fluxo.EvidenciasTardias[chave] != "enviada" {
		t.Fatalf("resultado tardio: %+v", p.Fluxo)
	}
}

func TestFluxoAlteradoNaoRetoma(t *testing.T) {
	ct := contratoSemente(t, "boleto")
	p := pedidoMidia(ct)
	a := &ambienteMidia{fee: map[string]any{"fee": nil}}
	s := avancarMidia(ct, p, a)
	if s.Tipo != "entrega" {
		t.Fatalf("entrega: %+v", s)
	}
	ct.VersaoFluxo = "outra"
	if s = avancarMidia(ct, p, a); s.Tipo != "erro" || p.Estado != Falhou {
		t.Fatalf("versão alterada: %+v", s)
	}
}

func TestDeclarativoRecusaTiposInvalidosSemPanico(t *testing.T) {
	for _, yaml := range []string{
		"id: x\nsteps:\n - id: a\n   effect: {type: [], content: {kind: text, text: oi}}\n   routes: {enviada: b, falha: b, incerta: b}\n - id: b\n   finish: concluido\n",
		"id: x\nsteps:\n - id: a\n   effect: {type: send, content: {kind: [], text: oi}}\n   routes: {enviada: b, falha: b, incerta: b}\n - id: b\n   finish: concluido\n",
		"id: x\nsteps:\n - id: a\n   finish: []\n",
	} {
		c, err := conteudo.ParseCaso([]byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = ContratoDe(c); err == nil {
			t.Fatalf("aceitou tipo inválido: %s", yaml)
		}
	}
	if _, err := conteudo.ParseCaso([]byte("id: x\nextra_desconhecido: 1\nsteps: [{id: a, finish: concluido}]\n")); err == nil {
		t.Fatal("aceitou campo desconhecido")
	}
}
