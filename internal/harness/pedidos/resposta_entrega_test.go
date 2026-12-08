package pedidos

import "testing"

func TestResponderEntregaInterpretacaoConservadora(t *testing.T) {
	casos := []struct{ texto, resposta string }{
		{"Recebi.", "recebido"}, {"Chegou sim", "recebido"}, {"Já recebi o PDF, obrigado!", "recebido"}, {"sim, recebi", "recebido"},
		{"Não recebi.", "nao_recebido"}, {"não recebi o PDF", "nao_recebido"}, {"ainda não chegou o boleto", "nao_recebido"},
		{"Reenvie, por favor.", "reenviar"}, {"reenvia", "reenviar"}, {"pode reenviar?", "reenviar"}, {"Por favor, reenvie o PDF", "reenviar"}, {"manda o arquivo de novo", "reenviar"},
		{"Qual é o horário da piscina?", ""}, {"chegou?", ""}, {"recebi?", ""}, {"não recebi?", ""}, {"sim", ""}, {"não", ""}, {"talvez não recebi", ""}, {"não sei se chegou", ""}, {"não reenvie", ""}, {"não recebi, mas chegou", ""}, {"reenvie para a unidade 102", ""}, {"não recebi o PDF da unidade 102", ""}, {"reenvie o boleto de outubro", ""}, {"chegou sim, mas a unidade é 102", ""}, {"o mês é janeiro", ""}, {"reenvie, qual o horário da piscina?", ""},
	}
	for _, tc := range casos {
		t.Run(tc.texto, func(t *testing.T) {
			p := &Pedido{Estado: Executando, Fluxo: &EstadoFluxo{Esperando: true}}
			ok := ResponderEntrega(p, tc.texto)
			if ok != (tc.resposta != "") || p.Fluxo.Resposta != tc.resposta || p.Fluxo.Esperando != (tc.resposta == "") {
				t.Fatalf("ok=%v resposta=%q esperando=%v, esperado %q", ok, p.Fluxo.Resposta, p.Fluxo.Esperando, tc.resposta)
			}
		})
	}
}

func TestResponderEntregaSemEsperaOuPedidoEncerrado(t *testing.T) {
	for _, p := range []*Pedido{nil, {Estado: Concluido, Fluxo: &EstadoFluxo{Esperando: true}}, {Estado: ComAtendente, Fluxo: &EstadoFluxo{Esperando: true}}, {Estado: Executando, Fluxo: &EstadoFluxo{}}, {Estado: Executando}} {
		if ResponderEntrega(p, "Reenvie, por favor") {
			t.Fatal("resposta aceita sem espera ativa")
		}
	}
}

func TestRespostaDaEsperaDecideRotaDoBoleto(t *testing.T) {
	for _, tc := range []struct{ fala, tipo string }{{"Reenvie, por favor", "entrega"}, {"reenvia", "entrega"}, {"não recebi o PDF", "entrega"}, {"chegou sim", "concluido"}} {
		t.Run(tc.fala, func(t *testing.T) {
			ct := contratoSemente(t, "boleto")
			p := pedidoMidia(ct)
			a := &ambienteMidia{fee: map[string]any{"fee": map[string]any{"is_available": true, "pdf_url": "https://exemplo.test/boleto"}}}
			primeira := avancarMidia(ct, p, a)
			registrarMidia(t, p, primeira, "incerta")
			oferta := avancarMidia(ct, p, a)
			registrarMidia(t, p, oferta, "enviada")
			espera := avancarMidia(ct, p, a)
			if espera.Tipo != "espera_entrega" || !ResponderEntrega(p, tc.fala) {
				t.Fatalf("espera não reconhecida: %+v", espera)
			}
			s := avancarMidia(ct, p, a)
			if s.Tipo != tc.tipo {
				t.Fatalf("rota de %q: %+v", tc.fala, s)
			}
			if s.Tipo == "entrega" && (s.Entrega == nil || s.Entrega.Chave == primeira.Entrega.Chave || s.Entrega.Conteudo.URL != primeira.Entrega.Conteudo.URL) {
				t.Fatalf("reenvio incorreto: %+v", s)
			}
		})
	}
}
