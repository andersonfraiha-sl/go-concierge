package canaiscore

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-concierge/internal/entrada"
)

func TestATENDEPayloadMidia(t *testing.T) {
	for _, tc := range []struct {
		conteudo entrada.ConteudoSaida
		esperado map[string]string
	}{
		{entrada.ConteudoSaida{Tipo: "imagem", URL: "https://example.test/qr", Legenda: "Retirada"}, map[string]string{"type": "image", "mediaUrl": "https://example.test/qr", "mimeType": "image/png", "caption": "Retirada"}},
		{entrada.ConteudoSaida{Tipo: "documento", URL: "https://example.test/boleto.pdf", NomeArquivo: "boleto.pdf"}, map[string]string{"type": "document", "mediaUrl": "https://example.test/boleto.pdf", "filename": "boleto.pdf"}},
	} {
		t.Run(tc.conteudo.Tipo, func(t *testing.T) {
			var corpo struct {
				Contact map[string]string `json:"contact"`
				Message map[string]string `json:"message"`
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/integrations/messages" || r.Header.Get("x-api-key") != "teste" {
					t.Error("requisição inesperada")
				}
				if err := json.NewDecoder(r.Body).Decode(&corpo); err != nil {
					t.Error(err)
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			s := ATENDESender{BaseURL: srv.URL, APIKey: "teste"}
			if err := s.EnviarConteudo(context.Background(), entrada.Destino{Telefone: "5511"}, tc.conteudo); err != nil {
				t.Fatal(err)
			}
			if corpo.Contact["phone"] != "5511" || len(corpo.Message) != len(tc.esperado) {
				t.Fatalf("payload=%v", corpo)
			}
			for k, v := range tc.esperado {
				if corpo.Message[k] != v {
					t.Fatalf("payload=%v", corpo.Message)
				}
			}
		})
	}
}
func TestATENDEClassificaIncerteza(t *testing.T) {
	for _, tc := range []struct {
		status  int
		incerta bool
	}{{400, false}, {408, true}, {500, true}, {502, true}} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status) }))
			defer srv.Close()
			err := (&ATENDESender{BaseURL: srv.URL, APIKey: "teste"}).EnviarConteudo(context.Background(), entrada.Destino{Telefone: "1"}, entrada.ConteudoSaida{Tipo: "documento", URL: "https://example.test/a.pdf"})
			var incerta *entrada.EntregaIncerta
			if err == nil || errors.As(err, &incerta) != tc.incerta {
				t.Fatalf("erro=%v", err)
			}
		})
	}
}
