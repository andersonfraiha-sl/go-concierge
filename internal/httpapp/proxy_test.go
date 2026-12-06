package httpapp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProxyPreservaContextoERecusaAlvoInvalido(t *testing.T) {
	alvo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/api/skills?company_id=empresa-a" || r.Header.Get("Authorization") != "Bearer exemplo" || r.Header.Get("X-Dev-Usuario") != "operador" {
			t.Errorf("contexto HTTP perdido: %s, headers %v", r.URL, r.Header)
		}
		JSON(w, http.StatusForbidden, map[string]string{"codigo": "SEM_PERMISSAO"})
	}))
	defer alvo.Close()
	proxy, err := NovoProxy(alvo.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/skills?company_id=empresa-a", nil)
	r.Header.Set("Authorization", "Bearer exemplo")
	r.Header.Set("X-Dev-Usuario", "operador")
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "SEM_PERMISSAO") {
		t.Fatalf("resposta alterada: %d %s", w.Code, w.Body.String())
	}
	for _, base := range []string{"", "file:///tmp/dados", "http://usuario:senha@host", "http://host?token=segredo", "http://host#fragmento"} {
		if _, err := NovoProxy(base, ""); err == nil {
			t.Errorf("aceitou alvo inválido %q", base)
		}
	}
}

func TestChaveDeDadosRestritaAoAlvoECaminho(t *testing.T) {
	const base = "http://concierge.local:8090"
	const chave = "chave-tecnica-de-teste-com-32-caracteres"
	for _, c := range []struct {
		url  string
		quer bool
	}{
		{base + "/api/atende/config?company_id=empresa", true},
		{base + "/api/pedidos", true},
		{base + "/api/pedidos/acao", true},
		{base + "/api/memoria", true},
		{base + "/api/memorias", true},
		{base + "/emulador/atende/webhook", true},
		{base + "/api/skills", false},
		{base + "/api/memorial", false},
		{base + "/api/pedidos-extra", false},
		{base + "/api/atende-extra/config", false},
		{base + "/api/atende/../mcp", false},
		{base + "/mcp/gruvi", false},
		{"http://outro.local:8090/api/memoria", false},
		{"https://concierge.local:8090/api/memoria", false},
	} {
		t.Run(c.url, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, c.url, nil)
			req.Header.Set(CabecalhoConsoleDados, "forjada")
			PrepararChaveDados(req, base, chave)
			got := req.Header.Get(CabecalhoConsoleDados)
			if c.quer && got != chave || !c.quer && got != "" {
				t.Fatalf("chave presente=%t; esperado=%t", got != "", c.quer)
			}
		})
	}
	req := httptest.NewRequest(http.MethodGet, base+"/api/memoria", nil)
	req.Header.Set(CabecalhoConsoleDados, "forjada")
	PrepararChaveDados(req, base, "")
	if req.Header.Get(CabecalhoConsoleDados) != "" {
		t.Fatal("cabeçalho do cliente foi encaminhado sem chave configurada")
	}
}
