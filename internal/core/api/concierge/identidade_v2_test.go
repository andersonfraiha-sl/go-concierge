package conciergeapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go-concierge/internal/escopo"
	admin "go-concierge/internal/harness/configuracao"
)

func TestEmpresaDaConsultaPreservaIdentidadeNexus(t *testing.T) {
	for _, tc := range []struct {
		nome, consulta, empresa string
		erro                    bool
	}{
		{"canonica", "company_id=Company-ABC", "Company-ABC", false},
		{"alias", "administradora=Company-ABC", "Company-ABC", false},
		{"iguais", "company_id=Company-ABC&administradora=Company-ABC", "Company-ABC", false},
		{"conflito", "company_id=Company-ABC&administradora=company-abc", "", true},
	} {
		t.Run(tc.nome, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/?"+tc.consulta, nil)
			got, err := administradoraPedida(r, escopo.Implantacao{})
			if (err != nil) != tc.erro || got != tc.empresa {
				t.Fatalf("empresa=%q erro=%v; esperado %q erro=%v", got, err, tc.empresa, tc.erro)
			}
		})
	}
}

func TestAlvoCondominialExigeEmpresaERecusaConflitos(t *testing.T) {
	for _, tc := range []struct {
		nome, consulta, corpo string
		status                int
	}{
		{"sem_empresa", "", `{"condo_id":101}`, 400},
		{"conflito_empresa", "company_id=A", `{"company_id":"B","condo_id":101}`, 400},
		{"conflito_condominio", "company_id=A", `{"condominio":"102","condo_id":101}`, 400},
		{"id_local", "company_id=A", `{"condominio":"cond-001"}`, 400},
		{"canonico", "company_id=Company-ABC", `{"condo_id":101}`, 0},
	} {
		t.Run(tc.nome, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/?"+tc.consulta, strings.NewReader(tc.corpo))
			err := validarCondominioDoCorpo(r)
			if tc.status == 0 {
				if err != nil {
					t.Fatalf("erro=%v", err)
				}
				return
			}
			var e erroDeAlvo
			if !errors.As(err, &e) || e.status != tc.status {
				t.Fatalf("erro=%v; esperado status %d", err, tc.status)
			}
		})
	}
}

func TestAlvoSessaoSemEmpresaRecusaAntesDeConsultarStore(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/atende/sessao?id=qualquer", nil)
	_, err := administradoraPedida(r, escopo.Implantacao{})
	var e erroDeAlvo
	if !errors.As(err, &e) || e.status != http.StatusBadRequest {
		t.Fatalf("erro=%v; esperado company_id obrigatório antes de carregar sessão", err)
	}
}

func TestVisaoCondominialNaoIncluiMesmoIDDeOutraEmpresa(t *testing.T) {
	m := admin.Mapeamento{Condominios: []admin.Condominio{
		{ID: "101", Administradora: "Company-A", Nome: "Alpha"},
		{ID: "101", Administradora: "Company-B", Nome: "Beta"},
	}}
	for _, empresa := range []string{"Company-A", "Company-B"} {
		visao := m.Visao(empresa)
		if len(visao.Condominios) != 1 || visao.Condominios[0].Administradora != empresa {
			t.Fatalf("visão de %s: %+v", empresa, visao)
		}
	}
}

func TestRotasDeCadastroLocalForamRetiradas(t *testing.T) {
	amb := novoAmbienteRotas(t)
	for _, path := range []string{"/api/admin/administradora", "/api/admin/condominio", "/api/admin/habilitacao"} {
		for _, metodo := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			w := amb.pedir(t, metodo, path+"?company_id=adm-a", `{}`)
			if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
				t.Fatalf("rota retirada %s %s respondeu %d: %s", metodo, path, w.Code, w.Body.String())
			}
		}
	}
}
