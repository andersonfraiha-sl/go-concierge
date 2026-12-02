package conciergeapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
)

const cabecalhoChaveMCP = "X-Concierge-MCP-Key"

func (s *servidor) comChaveMCP(proximo http.Handler) http.Handler {
	esperado := sha256.Sum256(s.chaveMCPProxy)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chaves := r.Header.Values(cabecalhoChaveMCP)
		autorizacoes := r.Header.Values("Authorization")
		if len(s.chaveMCPProxy) < minimoDaChave || len(chaves) != 1 || len(autorizacoes) != 1 {
			http.Error(w, "não autorizado", http.StatusUnauthorized)
			return
		}
		recebido := sha256.Sum256([]byte(chaves[0]))
		esquema, token, ok := strings.Cut(autorizacoes[0], " ")
		if subtle.ConstantTimeCompare(esperado[:], recebido[:]) != 1 || !ok || !strings.EqualFold(esquema, "Bearer") || strings.TrimSpace(token) == "" {
			http.Error(w, "não autorizado", http.StatusUnauthorized)
			return
		}
		copia := r.Clone(r.Context())
		copia.Header.Del(cabecalhoChaveMCP)
		proximo.ServeHTTP(w, copia)
	})
}
