package conciergeapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	admin "go-concierge/internal/harness/configuracao"
)

func TestAdminAnonimoRespeitaEmpresaFixa(t *testing.T) {
	amb := novoAmbienteRotas(t)
	amb.s.implantacao.AdministradoraFixa = "adm-a"
	w := amb.pedir(t, http.MethodGet, "/api/admin/estado", "")
	if w.Code != http.StatusOK {
		t.Fatalf("estado: %d %s", w.Code, w.Body.String())
	}
	var estado struct {
		Mapeamento admin.Mapeamento `json:"mapeamento"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &estado); err != nil {
		t.Fatal(err)
	}
	for _, c := range estado.Mapeamento.Condominios {
		if c.Administradora != "adm-a" {
			t.Fatalf("condomínio de outra empresa: %+v", c)
		}
	}
	w = amb.pedir(t, http.MethodPut, "/api/admin/orientacao", `{"condominio":"101","geral":"Orientação anônima"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("escrita: %d %s", w.Code, w.Body.String())
	}
	m, err := amb.repo.Ler(t.Context())
	if err != nil || m.Orientacoes["101"].Geral != "Orientação anônima" {
		t.Fatalf("orientação não persistida: %+v, %v", m.Orientacoes["101"], err)
	}
	for _, c := range []struct {
		url, corpo string
		status     int
	}{
		{"/api/admin/orientacao?company_id=adm-b", `{"condominio":"202","geral":"fora"}`, http.StatusForbidden},
		{"/api/admin/orientacao", `{"company_id":"adm-b","condominio":"202","geral":"fora"}`, http.StatusBadRequest},
		{"/api/admin/orientacao", `{"condominio":"202","geral":"fora"}`, http.StatusServiceUnavailable},
	} {
		w = amb.pedir(t, http.MethodPut, c.url, c.corpo)
		if w.Code != c.status {
			t.Fatalf("escrita fora da empresa: %d %s", w.Code, w.Body.String())
		}
	}
	m, err = amb.repo.Ler(t.Context())
	if err != nil || m.Orientacoes["202"].Geral == "fora" {
		t.Fatalf("registro de outra empresa alterado: %+v, %v", m.Orientacoes["202"], err)
	}
	w = amb.pedir(t, http.MethodGet, "/api/admin/estado?company_id=adm-b", "")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "FORA_DA_IMPLANTACAO") {
		t.Fatalf("leitura fora da implantação: %d %s", w.Code, w.Body.String())
	}
	w = amb.pedir(t, http.MethodGet, "/api/admin/estado?condo_id=202", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("condomínio de outra empresa: %d %s", w.Code, w.Body.String())
	}
}
