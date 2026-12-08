package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestEmuladorRecebeMidia(t *testing.T) {
	e := NewEmulador()
	req := httptest.NewRequest("POST", "/emulador/atende/messages", bytes.NewBufferString(`{"protocol":"P","session_id":"S","conteudo":{"tipo":"documento","url":"https://example.test/b.pdf","nome_arquivo":"boleto.pdf"}}`))
	w := httptest.NewRecorder()
	e.Handler(w, req)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	msgs := e.Recebidas("S")
	if len(msgs) != 1 || msgs[0].Conteudo == nil || msgs[0].Conteudo.NomeArquivo != "boleto.pdf" {
		t.Fatalf("mensagens=%+v", msgs)
	}
	b, err := json.Marshal(msgs)
	if err != nil || !bytes.Contains(b, []byte(`"tipo":"documento"`)) {
		t.Fatalf("JSON=%s erro=%v", b, err)
	}
}
