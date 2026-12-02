package conciergeapi

import (
	"net/http"
	"testing"
)

func TestRotaEuRemovida(t *testing.T) {
	w := novoAmbienteRotas(t).pedir(t, http.MethodGet, "/api/eu", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, esperado 404", w.Code)
	}
}
