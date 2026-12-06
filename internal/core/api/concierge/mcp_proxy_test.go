package conciergeapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go-concierge/internal/harness/provedores/mcp"
)

func TestProxyMCPExigeCredenciaisEProtegeChave(t *testing.T) {
	var chamadas int
	var autorizacao, chave string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chamadas++
		autorizacao = r.Header.Get("Authorization")
		chave = r.Header.Get(cabecalhoChaveMCP)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	proxy, _, err := proxyMCP(&mcp.Client{URL: upstream.URL + "/mcp/gruvi/bff"})
	if err != nil {
		t.Fatal(err)
	}
	amb := novoAmbienteRotas(t)
	amb.s.chaveMCPProxy = []byte("12345678901234567890123456789012")
	h := amb.s.rotear(proxy)
	for _, c := range []struct {
		nome, chave, autorizacao string
		status                   int
	}{
		{"sem credenciais", "", "", http.StatusUnauthorized},
		{"chave ausente", "", "Bearer token-original", http.StatusUnauthorized},
		{"chave errada", "incorreta", "Bearer token-original", http.StatusUnauthorized},
		{"bearer ausente", string(amb.s.chaveMCPProxy), "", http.StatusUnauthorized},
		{"bearer incorreto", string(amb.s.chaveMCPProxy), "Basic token-original", http.StatusUnauthorized},
		{"válido", string(amb.s.chaveMCPProxy), "Bearer token-original", http.StatusNoContent},
	} {
		t.Run(c.nome, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/mcp/gruvi/bff", nil)
			if c.chave != "" {
				r.Header.Set(cabecalhoChaveMCP, c.chave)
			}
			if c.autorizacao != "" {
				r.Header.Set("Authorization", c.autorizacao)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != c.status {
				t.Fatalf("status = %d, esperado %d", w.Code, c.status)
			}
		})
	}
	for _, cabecalho := range []string{cabecalhoChaveMCP, "Authorization"} {
		r := httptest.NewRequest(http.MethodPost, "/mcp/gruvi/bff", nil)
		r.Header.Set(cabecalhoChaveMCP, string(amb.s.chaveMCPProxy))
		r.Header.Set("Authorization", "Bearer token-original")
		r.Header.Add(cabecalho, "valor-extra")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("cabeçalho %s repetido: status = %d", cabecalho, w.Code)
		}
	}
	if chamadas != 1 || autorizacao != "Bearer token-original" || chave != "" {
		t.Fatalf("upstream: chamadas=%d autorização=%q chave=%q", chamadas, autorizacao, chave)
	}
	amb.s.chaveMCPProxy = nil
	w := httptest.NewRecorder()
	amb.s.rotear(proxy).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/mcp/gruvi/bff", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("proxy sem chave: status = %d", w.Code)
	}
}
