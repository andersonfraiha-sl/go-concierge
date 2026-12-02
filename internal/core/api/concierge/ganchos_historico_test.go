package conciergeapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	auditoriapg "go-concierge/internal/core/dados/postgres/auditoria"
	"go-concierge/internal/harness/ganchos"
	"go-concierge/internal/harness/ganchos/auditoria"
)

func novoAmbienteHistorico(t *testing.T) ambienteGanchos {
	t.Helper()
	return novoAmbienteGanchos(t, "", segredoGanchos)
}

func linhaDoCondominio(adm, cond string, quando time.Time) auditoria.Linha {
	return auditoria.Linha{
		CriadoEm: quando, Origem: ganchos.OrigemConcierge, Evento: "antes_da_ferramenta", Gancho: "regra",
		Decisao: "bloquear", Motivo: "motivo", AdministradoraID: adm, CondominioID: cond, Protocolo: "prot-" + cond,
	}
}

func (a ambienteGanchos) gravarHistorico(t *testing.T, linhas ...auditoria.Linha) {
	t.Helper()
	if err := auditoriapg.Gravar(t.Context(), a.banco, linhas, nil); err != nil {
		t.Fatal(err)
	}
}

func (a ambienteGanchos) historico(t *testing.T, consulta string) (int, paginaDoHistoricoJSON) {
	t.Helper()
	if !strings.Contains(consulta, "administradora=") {
		consulta = "administradora=adm-a&" + consulta
	}
	w := a.pedir(t, http.MethodGet, "/api/ganchos/historico?"+consulta, "")
	if w.Code != http.StatusOK {
		return w.Code, paginaDoHistoricoJSON{}
	}
	return w.Code, corpoDe[paginaDoHistoricoJSON](t, w)
}

func TestGanchosHistoricoRespeitaEmpresaNaQuery(t *testing.T) {
	amb := novoAmbienteHistorico(t)
	agora := time.Now().Add(-time.Minute)
	amb.gravarHistorico(t, linhaDoCondominio("adm-a", "101", agora), linhaDoCondominio("adm-b", "202", agora))
	for _, tc := range []struct{ empresa, condominio string }{{"adm-a", "101"}, {"adm-b", "202"}} {
		status, pagina := amb.historico(t, "administradora="+tc.empresa)
		if status != http.StatusOK || !mesmosCondominios(pagina, []string{tc.condominio}) {
			t.Fatalf("empresa %s: status %d, página %+v", tc.empresa, status, pagina)
		}
	}
	w := amb.pedir(t, "GET", "/api/ganchos/historico", "")
	if w.Code == http.StatusOK {
		t.Fatalf("consulta sem empresa aceita: %s", w.Body)
	}
}

func mesmosCondominios(p paginaDoHistoricoJSON, quer []string) bool {
	if len(p.Linhas) != len(quer) {
		return false
	}
	achados := map[string]bool{}
	for _, l := range p.Linhas {
		achados[l.CondominioID] = true
	}
	for _, c := range quer {
		if !achados[c] {
			return false
		}
	}
	return true
}

func TestGanchosHistoricoPaginaCento20LinhasEmTresPaginas(t *testing.T) {
	amb := novoAmbienteHistorico(t)
	base := time.Now().Add(-time.Hour)
	var linhas []auditoria.Linha
	for i := range 120 {
		linhas = append(linhas, linhaDoCondominio("adm-a", "101", base.Add(time.Duration(i%4)*time.Second)))
	}
	amb.gravarHistorico(t, linhas...)

	var tamanhos []int
	vistos := map[string]bool{}
	cursor := ""
	for range 4 {
		status, pagina := amb.historico(t, "cursor="+url.QueryEscape(cursor))
		if status != http.StatusOK {
			t.Fatalf("status = %d", status)
		}
		tamanhos = append(tamanhos, len(pagina.Linhas))
		for _, l := range pagina.Linhas {
			if vistos[l.ID] {
				t.Fatalf("linha %s repetida", l.ID)
			}
			vistos[l.ID] = true
		}
		if cursor = pagina.Proximo; cursor == "" {
			break
		}
	}
	if fmt.Sprint(tamanhos) != "[50 50 20]" || len(vistos) != 120 {
		t.Fatalf("páginas = %v, distintas = %d, quer [50 50 20] e 120", tamanhos, len(vistos))
	}
}

func TestGanchosHistoricoOmiteProtocolo(t *testing.T) {
	amb := novoAmbienteHistorico(t)
	linha := linhaDoCondominio("adm-a", "101", time.Now().Add(-time.Minute))
	linha.SessaoID, linha.UsuarioID = "sessao-sensivel", "usuario-sensivel"
	amb.gravarHistorico(t, linha)
	w := amb.pedir(t, "GET", "/api/ganchos/historico?administradora=adm-a", "")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "protocolo") || strings.Contains(w.Body.String(), "prot-101") || strings.Contains(w.Body.String(), "sessao-sensivel") || strings.Contains(w.Body.String(), "usuario-sensivel") {
		t.Fatalf("histórico: %d %s", w.Code, w.Body)
	}
}

func TestGanchosHistoricoFixaNaoAceitaOutraEmpresa(t *testing.T) {
	amb := novoAmbienteGanchos(t, "adm-a", segredoGanchos)
	amb.gravarHistorico(t, linhaDoCondominio("adm-a", "101", time.Now().Add(-time.Minute)), linhaDoCondominio("adm-b", "202", time.Now().Add(-time.Minute)))
	w := amb.pedir(t, "GET", "/api/ganchos/historico", "")
	if w.Code != http.StatusOK || !mesmosCondominios(corpoDe[paginaDoHistoricoJSON](t, w), []string{"101"}) {
		t.Fatalf("empresa fixa: %d %s", w.Code, w.Body)
	}
	w = amb.pedir(t, "GET", "/api/ganchos/historico?administradora=adm-b", "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("empresa fora da implantação: %d %s", w.Code, w.Body)
	}
}

func TestGanchosHistoricoAceitaDecisaoFalhouEPadraoDeSeteDias(t *testing.T) {
	amb := novoAmbienteHistorico(t)
	falha := linhaDoCondominio("adm-a", "101", time.Now().Add(-time.Hour))
	falha.Decisao = "falhou"
	velha := linhaDoCondominio("adm-a", "101", time.Now().Add(-8*24*time.Hour))
	amb.gravarHistorico(t, falha, velha)

	_, todas := amb.historico(t, "")
	_, soFalhas := amb.historico(t, "decisao=falhou")
	_, soBloqueios := amb.historico(t, "decisao=bloquear")

	if len(todas.Linhas) != 1 || len(soFalhas.Linhas) != 1 || len(soBloqueios.Linhas) != 0 {
		t.Fatalf("padrão = %d, falhou = %d, bloquear = %d; quer 1, 1, 0", len(todas.Linhas), len(soFalhas.Linhas), len(soBloqueios.Linhas))
	}
}

func TestGanchosHistoricoRecusaConsultaInvalidaCom422(t *testing.T) {
	amb := novoAmbienteHistorico(t)
	for _, consulta := range []string{
		"decisao=deixar", "decisao=qualquer", "evento=inventado",
		"cursor=adulterado", "cursor=" + auditoriapg.Cursor{CriadoEm: time.Now(), ID: "nao-e-uuid"}.String(),
		"desde=ontem", "ate=amanha",
		"desde=2026-03-02T00:00:00Z&ate=2026-03-01T00:00:00Z",
		"desde=2025-01-01T00:00:00Z&ate=2026-03-01T00:00:00Z",
	} {
		if w := amb.pedir(t, "GET", "/api/ganchos/historico?administradora=adm-a&"+consulta, ""); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("?%s = %d, quer 422: %s", consulta, w.Code, w.Body)
		}
	}
}

func TestIntervaloDoHistoricoAplicaPadraoETeto(t *testing.T) {
	agora := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		nome, desde, ate string
		querCodigo       string
		querDesde        time.Time
	}{
		{"padrão são 7 dias", "", "", "", agora.AddDate(0, 0, -7)},
		{"doze meses exatos passam", "2025-11-04T12:00:00Z", "", "", time.Date(2025, 11, 4, 12, 0, 0, 0, time.UTC)},
		{"mais de doze meses recusa", "2025-11-04T11:59:59Z", "", "INTERVALO_INVALIDO", time.Time{}},
		{"ate antes de desde recusa", "2026-11-03T00:00:00Z", "2026-11-02T00:00:00Z", "INTERVALO_INVALIDO", time.Time{}},
	}
	for _, tt := range tests {
		t.Run(tt.nome, func(t *testing.T) {
			desde, _, err := intervaloDoHistorico(tt.desde, tt.ate, agora)
			codigo := ""
			var e recusa
			if errors.As(err, &e) {
				codigo = e.codigo
			}
			if codigo != tt.querCodigo || !desde.Equal(tt.querDesde) {
				t.Fatalf("desde = %v, erro = %v; quer %v, código %q", desde, err, tt.querDesde, tt.querCodigo)
			}
		})
	}
}
