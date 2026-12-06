package api

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go-concierge/internal/httpapp"
)

func TestConsoleValidaEntregaAntesDeArmazenar(t *testing.T) {
	const body = `{"protocol":"123","session_id":"sessao-a","message":"resposta do concierge"}`
	const chave = "chave-tecnica-de-teste-com-32-caracteres"
	for _, status := range []int{204, 401, 403, 404, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			emulador := NewEmulador()
			nucleo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/atende/sessao" {
					httpapp.JSON(w, 200, map[string]any{"sessao": map[string]string{"id": "sessao-a"}, "reply_emulada": true})
					return
				}
				if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/atende/entrega-emulada/validar?company_id=empresa-a" || r.Header.Get("Authorization") != "Bearer exemplo" || r.Header.Get("X-Dev-Usuario") != "" || r.Header.Get(httpapp.CabecalhoConsoleDados) != chave {
					t.Errorf("validação sem contexto: %s %v", r.URL, r.Header)
				}
				w.WriteHeader(status)
			}))
			defer nucleo.Close()
			h, err := novo(httpapp.Config{ConciergeURL: nucleo.URL, ConsoleDadosChave: chave}, emulador)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "/emulador/atende/messages?company_id=empresa-a", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer exemplo")
			r.Header.Set("X-Dev-Usuario", "operador")
			r.Header.Set(httpapp.CabecalhoConsoleDados, "forjada")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			quer := status
			quantidade := 0
			if status == 204 {
				quer = 200
				quantidade = 1
			}
			if w.Code != quer || len(emulador.Recebidas("sessao-a")) != quantidade {
				t.Fatalf("entrega: %d %s", w.Code, w.Body.String())
			}
			w = httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/atende/sessao?id=sessao-a", nil))
			var resp struct {
				Recebidas []Entregue `json:"recebidas"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if w.Code != 200 || len(resp.Recebidas) != quantidade {
				t.Fatalf("consulta: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestConsoleProxyUsaChaveDoBackend(t *testing.T) {
	const chave = "chave-tecnica-de-teste-com-32-caracteres"
	recebidas := make(chan string, 1)
	nucleo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recebidas <- r.Header.Get(httpapp.CabecalhoConsoleDados)
		w.Header().Set(httpapp.CabecalhoConsoleDados, "nao-expor")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer nucleo.Close()
	h, err := Novo(httpapp.Config{ConciergeURL: nucleo.URL, ConsoleDadosChave: chave})
	if err != nil {
		t.Fatal(err)
	}
	console := httptest.NewServer(h)
	defer console.Close()
	for _, rota := range []string{"/api/atende/config?company_id=empresa", "/api/pedidos", "/api/pedidos/acao", "/api/memoria", "/api/memorias", "/emulador/atende/webhook"} {
		t.Run(rota, func(t *testing.T) {
			metodo := http.MethodGet
			if rota == "/emulador/atende/webhook" {
				metodo = http.MethodPost
			}
			req, err := http.NewRequest(metodo, console.URL+rota, nil)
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
			if <-recebidas != chave || resp.StatusCode != http.StatusNoContent || resp.Header.Get(httpapp.CabecalhoConsoleDados) != "" {
				t.Fatal("repasse ou resposta da rota protegida incorretos")
			}
		})
	}
}

func TestConsoleSemChavePreservaAcessoLocal(t *testing.T) {
	nucleo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(host).IsLoopback() || r.Header.Get(httpapp.CabecalhoConsoleDados) != "" {
			t.Error("requisição local não deveria conter chave do cliente")
		}
		for _, nome := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP"} {
			if r.Header.Get(nome) != "" {
				t.Errorf("encaminhamento inesperado: %s", nome)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer nucleo.Close()
	h, err := Novo(httpapp.Config{ConciergeURL: nucleo.URL})
	if err != nil {
		t.Fatal(err)
	}
	console := httptest.NewServer(h)
	defer console.Close()
	req, err := http.NewRequest(http.MethodGet, console.URL+"/api/memoria", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(httpapp.CabecalhoConsoleDados, "forjada")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status: %d", resp.StatusCode)
	}
}

func TestValidacaoSemChaveUsaLoopback(t *testing.T) {
	nucleo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(host).IsLoopback() || r.Header.Get(httpapp.CabecalhoConsoleDados) != "" {
			t.Error("validação local encaminhou credencial inesperada")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer nucleo.Close()
	h, err := Novo(httpapp.Config{ConciergeURL: nucleo.URL})
	if err != nil {
		t.Fatal(err)
	}
	console := httptest.NewServer(h)
	defer console.Close()
	req, err := http.NewRequest(http.MethodPost, console.URL+"/emulador/atende/messages", strings.NewReader(`{"protocol":"123","message":"texto"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(httpapp.CabecalhoConsoleDados, "forjada")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: %d", resp.StatusCode)
	}
}

func TestValidacaoNaoSegueRedirecionamento(t *testing.T) {
	visitas := 0
	destino := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { visitas++ }))
	defer destino.Close()
	nucleo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destino.URL, http.StatusTemporaryRedirect)
	}))
	defer nucleo.Close()
	h, err := Novo(httpapp.Config{ConciergeURL: nucleo.URL, ConsoleDadosChave: "chave-tecnica-de-teste-com-32-caracteres"})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/emulador/atende/messages", strings.NewReader(`{"protocol":"123","message":"texto"}`)))
	if w.Code != http.StatusTemporaryRedirect || visitas != 0 {
		t.Fatalf("redirecionamento seguido: status=%d visitas=%d", w.Code, visitas)
	}
}

func TestConsoleNaoRecebeEntregaComNucleoIndisponivel(t *testing.T) {
	emulador := NewEmulador()
	nucleo := httptest.NewServer(http.NotFoundHandler())
	nucleo.Close()
	h, err := novo(httpapp.Config{ConciergeURL: nucleo.URL}, emulador)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/emulador/atende/messages", strings.NewReader(`{"protocol":"123","message":"texto"}`)))
	if w.Code != 502 || len(emulador.Recebidas("123")) != 0 {
		t.Fatalf("entrega sem validação: %d", w.Code)
	}
}

func TestConsolePreservaAcoesSemSessao(t *testing.T) {
	for _, corpo := range []string{`{"pedido":{"id":"pedido-a"}}`, `{"removido":"pedido-a"}`} {
		nucleo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(corpo))
		}))
		h, err := Novo(httpapp.Config{ConciergeURL: nucleo.URL})
		if err != nil {
			nucleo.Close()
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/pedidos/acao", strings.NewReader(`{}`)))
		nucleo.Close()
		if w.Code != 200 || w.Body.String() != corpo {
			t.Errorf("ação alterada: %d %s", w.Code, w.Body.String())
		}
	}
}
