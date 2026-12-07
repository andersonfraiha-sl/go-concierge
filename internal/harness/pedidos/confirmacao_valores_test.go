package pedidos

import (
	"context"
	"encoding/json"
	"testing"

	okf "go-concierge/internal/harness/conteudo"
)

func TestConfirmacaoComparaValoresPersistidos(t *testing.T) {
	c := Confirmacao{Valores: json.RawMessage(`{"visita":{"nome":"Ana","unidade":9007199254740992},"dias":[1,2]}`)}
	for _, caso := range []struct {
		nome     string
		json     string
		igual    bool
		invalido bool
	}{
		{"objetos reordenados", `{"dias":[1,2],"visita":{"unidade":9007199254740992,"nome":"Ana"}}`, true, false},
		{"identificador diferente", `{"dias":[1,2],"visita":{"unidade":9007199254740993,"nome":"Ana"}}`, false, false},
		{"ordem da lista mudou", `{"visita":{"nome":"Ana","unidade":9007199254740992},"dias":[2,1]}`, false, false},
		{"documento com dados extras", string(c.Valores) + "{}", false, true},
	} {
		t.Run(caso.nome, func(t *testing.T) {
			igual, err := c.MesmosValores(json.RawMessage(caso.json))
			if igual != caso.igual || (err != nil) != caso.invalido {
				t.Fatalf("igual=%v, erro=%v", igual, err)
			}
		})
	}
}

func TestConfirmacaoTelefoneLegadoPreservaSnapshotEComparaTodosOsValores(t *testing.T) {
	for _, teste := range []struct {
		nome, snapshot, telefone, outro, saida string
	}{
		{"canônico", `{ "telefone": "5511987654321", "outro": "original" }`, "5511987654321", "original", "concluido"},
		{"legado equivalente", `{ "telefone": "(11) 98765-4321", "outro": "original" }`, "(11) 98765-4321", "original", "concluido"},
		{"snapshot legado equivalente", `{ "telefone": "(11) 98765-4321", "outro": "original" }`, "5511987654321", "original", "concluido"},
		{"telefone diferente", `{ "telefone": "(11) 98765-4321", "outro": "original" }`, "5511987654322", "original", "confirmar"},
		{"outro valor diferente", `{ "telefone": "(11) 98765-4321", "outro": "original" }`, "(11) 98765-4321", "alterado", "confirmar"},
		{"snapshot inválido", `{"telefone":"5511987654321"} lixo`, "5511987654321", "original", "erro"},
		{"snapshot não é objeto", `["5511987654321"]`, "5511987654321", "original", "erro"},
		{"telefone no snapshot não é texto", `{"telefone":{"valor":"5511987654321"},"outro":"original"}`, "5511987654321", "original", "erro"},
	} {
		t.Run(teste.nome, func(t *testing.T) {
			slot := &Slot{Nome: "telefone", Tipo: "phone", Obrigatorio: true}
			ct := &Contrato{Caso: &okf.Caso{ID: "generico"}, Slots: map[string]*Slot{"telefone": slot}, Ordem: []string{"telefone"}, Passos: []Passo{{Tipo: "coletar", Coleta: []string{"telefone"}}, {Tipo: "confirmar", Texto: "Confirma?"}}}
			p := &Pedido{Estado: Confirmando, Valores: map[string]any{"telefone": teste.telefone, "outro": teste.outro}, Rotulos: map[string]string{"telefone": teste.telefone}, Origens: map[string]string{"telefone": OrigemMorador}, Confirmacao: &Confirmacao{Texto: "Confirma?", Resposta: "sim", Valores: json.RawMessage(teste.snapshot)}}
			saida := Avancar(context.Background(), ct, p, nil, &ambienteFalso{})
			if saida.Tipo != teste.saida {
				t.Fatalf("saída=%s, esperada=%s", saida.Tipo, teste.saida)
			}
			if teste.saida != "confirmar" && string(p.Confirmacao.Valores) != teste.snapshot {
				t.Fatalf("snapshot original foi alterado")
			}
		})
	}
}

func TestConfirmacaoPendentePreservaSnapshotOriginal(t *testing.T) {
	slot := &Slot{Nome: "telefone", Tipo: "phone", Obrigatorio: true}
	ct := &Contrato{Caso: &okf.Caso{ID: "generico"}, Slots: map[string]*Slot{"telefone": slot}, Ordem: []string{"telefone"}, Passos: []Passo{{Tipo: "coletar", Coleta: []string{"telefone"}}, {Tipo: "confirmar", Texto: "Confirma?"}}}
	snapshot := `{ "telefone": "(11) 98765-4321" }`
	p := &Pedido{Estado: Confirmando, Valores: map[string]any{"telefone": "5511987654321"}, Confirmacao: &Confirmacao{Texto: "Confirma?", Valores: json.RawMessage(snapshot)}}
	for range 2 {
		saida := Avancar(context.Background(), ct, p, nil, &ambienteFalso{})
		if saida.Tipo != "confirmar" || string(p.Confirmacao.Valores) != snapshot {
			t.Fatalf("saída=%s, snapshot=%s", saida.Tipo, p.Confirmacao.Valores)
		}
	}
}
