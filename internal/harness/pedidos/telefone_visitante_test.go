package pedidos

import (
	"context"
	"testing"

	okf "go-concierge/internal/harness/conteudo"
)

func TestSlotTelefoneLegado(t *testing.T) {
	for _, teste := range []struct{ tipo, validacao, esperado string }{
		{"", "phone", "phone"}, {"text", "phone", "text"}, {"phone", "", "phone"},
	} {
		slot := slotDeParam(okf.CasoParam{Name: "telefone", Type: teste.tipo, Validate: teste.validacao})
		if slot.Tipo != teste.esperado {
			t.Fatalf("tipo=%q validate=%q: obtido %q", teste.tipo, teste.validacao, slot.Tipo)
		}
	}
}

func TestTelefoneVisitanteContrato(t *testing.T) {
	for _, teste := range []struct {
		entrada, normalizado string
		valido               bool
	}{
		{"123456789", "55123456789", false},
		{"(11) 2345-6789", "5511923456789", true},
		{"(11) 98765-4321", "5511987654321", true},
		{"121234567890", "121234567890", false},
		{"5511987654321", "5511987654321", true},
	} {
		_, _, motivo := (&Slot{Tipo: "phone", PhoneLengths: []int{11, 13}}).Validar(teste.entrada, nil)
		if obtido := NormalizarTelefone(teste.entrada); obtido != teste.normalizado || (motivo == "") != teste.valido {
			t.Fatalf("telefone %q: normalizado=%q, motivo=%q", teste.entrada, obtido, motivo)
		}
	}
}

func TestTelefonePersistidoReabreSomenteInvalido(t *testing.T) {
	for _, teste := range []struct {
		telefone string
		invalido bool
	}{{"123", true}, {"(11) 98765-4321", false}} {
		slot := &Slot{Nome: "visitante_telefone", Tipo: "phone", Pergunta: "Qual telefone com DDD?", Obrigatorio: true}
		ct := &Contrato{Caso: &okf.Caso{ID: "liberacao_visitante"}, Slots: map[string]*Slot{slot.Nome: slot}, Ordem: []string{slot.Nome}, Passos: []Passo{{Tipo: "coletar", Coleta: []string{slot.Nome}}}}
		p := &Pedido{Estado: Coletando, Valores: map[string]any{slot.Nome: teste.telefone, "outro": "preservado"}, Rotulos: map[string]string{slot.Nome: teste.telefone}, Origens: map[string]string{slot.Nome: OrigemMorador}, Confirmacao: &Confirmacao{Resposta: "sim"}}
		saida := Avancar(context.Background(), ct, p, nil, &ambienteFalso{})
		if teste.invalido {
			if saida.Slot != slot.Nome || p.Confirmacao != nil || p.Valores["outro"] != "preservado" {
				t.Fatalf("pedido inválido: saída=%+v pedido=%+v", saida, p)
			}
		} else if saida.Tipo != "concluido" || p.Valores[slot.Nome] != NormalizarTelefone(teste.telefone) || p.Rotulos[slot.Nome] != teste.telefone || p.Origens[slot.Nome] != OrigemMorador || p.Confirmacao.Resposta != "sim" {
			t.Fatalf("pedido válido alterado: saída=%+v pedido=%+v", saida, p)
		}
	}
}
