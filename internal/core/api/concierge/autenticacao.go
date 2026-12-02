package conciergeapi

import (
	"fmt"
	"net/http"
)

func responderNaoAutenticado(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, map[string]string{"codigo": "NAO_AUTENTICADO", "error": "credencial inválida"})
}

func responderSemPermissao(w http.ResponseWriter) {
	writeJSON(w, http.StatusForbidden, map[string]string{"codigo": "SEM_PERMISSAO", "error": "operação não permitida"})
}

func (s *servidor) responderErroInterno(w http.ResponseWriter, r *http.Request, operacao string, err error) {
	anotarFalha(r.Context(), w, fmt.Errorf("%s: %w", operacao, err), 1)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"codigo": "ERRO_INTERNO", "error": "erro interno; tente de novo"})
}
