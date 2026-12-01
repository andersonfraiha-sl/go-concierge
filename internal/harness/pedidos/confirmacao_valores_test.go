package pedidos

import (
	"encoding/json"
	"testing"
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
