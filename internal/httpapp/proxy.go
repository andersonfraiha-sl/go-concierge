package httpapp

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"
)

const CabecalhoConsoleDados = "X-Console-Dados-Chave"

func PrepararChaveDados(req *http.Request, base, chave string) {
	req.Header.Del(CabecalhoConsoleDados)
	alvo, err := url.Parse(base)
	if err != nil || alvo.User != nil || alvo.Host == "" || (alvo.Scheme != "http" && alvo.Scheme != "https") || req.URL.Scheme != alvo.Scheme || req.URL.Host != alvo.Host {
		return
	}
	caminho := req.URL.Path
	limpo := path.Clean(caminho)
	if caminho != limpo && caminho != limpo+"/" {
		return
	}
	protegido := strings.HasPrefix(caminho, "/api/atende/") || caminho == "/api/pedidos" || strings.HasPrefix(caminho, "/api/pedidos/") || caminho == "/api/memoria" || caminho == "/api/memorias" || caminho == "/emulador/atende/webhook"
	if protegido && strings.TrimSpace(chave) != "" {
		req.Header.Set(CabecalhoConsoleDados, strings.TrimSpace(chave))
	}
}

func NovoProxy(base, chave string) (*httputil.ReverseProxy, error) {
	alvo, err := url.Parse(base)
	if err != nil || alvo.Host == "" || (alvo.Scheme != "http" && alvo.Scheme != "https") || alvo.User != nil || alvo.RawQuery != "" || alvo.Fragment != "" {
		return nil, fmt.Errorf("CONCIERGE_URL deve ser uma URL HTTP sem credenciais, query ou fragmento")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 125 * time.Second
	return &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(alvo)
			p.Out.Host = alvo.Host
			PrepararChaveDados(p.Out, base, chave)
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del(CabecalhoConsoleDados)
			return nil
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.WarnContext(r.Context(), "Concierge indisponível", "erro", err)
			JSON(w, http.StatusBadGateway, map[string]string{"codigo": "CONCIERGE_INDISPONIVEL", "error": "Não foi possível consultar o Concierge."})
		},
	}, nil
}

func JSON(w http.ResponseWriter, status int, valor any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(valor); err != nil {
		slog.Warn("escrever resposta JSON", "erro", err)
	}
}
