package conciergeapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"

	atende "go-concierge/internal/harness/atendimento"
)

func (s *servidor) comAcessoTecnico(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		chave := strings.TrimSpace(os.Getenv("CONSOLE_DADOS_CHAVE"))
		recebida := r.Header.Get("X-Console-Dados-Chave")
		esperadoHash, recebidoHash := sha256.Sum256([]byte(chave)), sha256.Sum256([]byte(recebida))
		comChave := len(chave) >= 32 && subtle.ConstantTimeCompare(esperadoHash[:], recebidoHash[:]) == 1
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		ip, parseErr := netip.ParseAddr(host)
		encaminhado := false
		for _, nome := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP"} {
			encaminhado = encaminhado || len(r.Header.Values(nome)) != 0
		}
		local := err == nil && parseErr == nil && ip.Unmap().IsLoopback() && !encaminhado
		if !local && !comChave {
			writeErr(w, http.StatusUnauthorized, errUnauthorized)
			return
		}
		if _, err := s.recorteDeDados(r); err != nil {
			responderErroDeAlvo(w, r, err)
			return
		}
		h(w, r)
	}
}

type capacidadeAdministrativa uint8

const (
	capacidadeSessoes capacidadeAdministrativa = 1 << iota
	capacidadeMemorias
	capacidadePedidos
)

func (s *servidor) comStoresAdministrativos(h http.HandlerFunc, capacidades capacidadeAdministrativa) http.HandlerFunc {
	return s.comAcessoTecnico(func(w http.ResponseWriter, r *http.Request) {
		if s.atende == nil || capacidades&capacidadeSessoes != 0 && s.sessoesAdmin == nil || capacidades&capacidadeMemorias != 0 && s.memorias == nil || capacidades&capacidadePedidos != 0 && s.atende.Pedidos != nil && s.pedidosAdmin == nil {
			writeErr(w, http.StatusServiceUnavailable, errNaoEncontrado)
			return
		}
		ctx := atende.ComStoresOperacao(r.Context(), s.sessoesAdmin, s.memorias, s.pedidosAdmin, false)
		h(w, r.WithContext(ctx))
	})
}
