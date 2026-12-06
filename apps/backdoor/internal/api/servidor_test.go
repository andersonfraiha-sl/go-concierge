package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go-concierge/internal/httpapp"
)

func TestBackdoorSeparaTelasDoNucleo(t *testing.T) {
	chamadas := 0
	nucleo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chamadas++
		if r.URL.Path != "/api/skills" {
			t.Errorf("requisição inesperada: %v", r)
		}
		httpapp.JSON(w, http.StatusOK, map[string]string{"resultado": "ok"})
	}))
	defer nucleo.Close()
	h, err := Novo(httpapp.Config{ConciergeURL: nucleo.URL, ConsoleURL: "http://console.local"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path     string
		status   int
		location string
	}{
		{"/", 302, "/studio/"}, {"/admin", 200, ""}, {"/backdoor", 200, ""}, {"/admin.js", 200, ""}, {"/console", 302, "http://console.local/console"}, {"/webhook/atende", 404, ""},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, c.path, nil))
		if w.Code != c.status || w.Header().Get("Location") != c.location {
			t.Errorf("%s: %d %s", c.path, w.Code, w.Header().Get("Location"))
		}
	}
	if chamadas != 0 {
		t.Fatal("telas locais dependeram do núcleo")
	}
	r := httptest.NewRequest(http.MethodGet, "/api/skills", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "resultado") || chamadas != 1 {
		t.Fatalf("API: %d %s", w.Code, w.Body.String())
	}
}

func TestBackdoorEnviaChaveSomenteParaDados(t *testing.T) {
	const chave = "chave-tecnica-de-teste-com-32-caracteres"
	recebidas := make(chan string, 1)
	nucleo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recebidas <- r.Header.Get(httpapp.CabecalhoConsoleDados)
		w.Header().Set(httpapp.CabecalhoConsoleDados, "nao-expor")
		_, _ = w.Write([]byte("ok"))
	}))
	defer nucleo.Close()
	h, err := Novo(httpapp.Config{ConciergeURL: nucleo.URL, ConsoleDadosChave: chave})
	if err != nil {
		t.Fatal(err)
	}
	backdoor := httptest.NewServer(h)
	defer backdoor.Close()
	for _, c := range []struct {
		caminho string
		quer    string
	}{
		{"/api/atende/config?company_id=empresa", chave},
		{"/api/pedidos/acao", chave},
		{"/api/memoria", chave},
		{"/api/memorias", chave},
		{"/api/skills", ""},
		{"/api/pedidos-extra", ""},
		{"/mcp/gruvi", ""},
	} {
		t.Run(c.caminho, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, backdoor.URL+c.caminho, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(httpapp.CabecalhoConsoleDados, "forjada")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if recebido := <-recebidas; recebido != c.quer {
				t.Fatal("cabeçalho incorreto no Concierge")
			}
			if resp.StatusCode != http.StatusOK || resp.Header.Get(httpapp.CabecalhoConsoleDados) != "" {
				t.Fatalf("resposta inesperada: %d", resp.StatusCode)
			}
		})
	}
}
