package dados

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"go-concierge/internal/core/banco/bancotest"
	"go-concierge/internal/escopo"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/ganchos/auditoria"
	"go-concierge/internal/identidade"
)

type perderRespostaAuditoria struct {
	destino  http.RoundTripper
	chamadas int
}

func (p *perderRespostaAuditoria) RoundTrip(r *http.Request) (*http.Response, error) {
	p.chamadas++
	res, err := p.destino.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	return nil, io.ErrUnexpectedEOF
}

func TestAuditoriaAdministrativaAnonimaValidaCanal(t *testing.T) {
	b := bancotest.Novo(t)
	r, _, _ := registroValido(t)
	if _, err := b.Pool.Exec(t.Context(), `INSERT INTO channels(id,company_id,condo_id,channel_type,provider,endpoint_identifier,feature_mode,enabled,root_agent,updated_at) VALUES($1,$2,$3,'WEB','test',$4,'INHERIT',true,'root',now())`, r.ChannelID, r.CompanyID, r.CondoID, r.ChannelID.String()); err != nil {
		t.Fatal(err)
	}
	autoridade, err := identidade.NovaAutoridade()
	if err != nil {
		t.Fatal(err)
	}
	servidor, _, _, err := IniciarConfigurado(Config{Turno: gravadorFunc(nil), Auditoria: NovaAuditoriaPostgres(b), AdministracaoPrivada: NovasOperacoesAdministrativas(autoridade.Verificador(), escopo.Implantacao{})})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = servidor.Fechar(context.Background()) })
	cliente := servidor.ClienteAdministrativo()
	linha := auditoria.Linha{CriadoEm: time.Now(), Origem: "concierge", Evento: "mensagem_recebida", Gancho: "fixo", Decisao: "bloquear", AdministradoraID: r.CompanyID, CondominioID: "42", ChannelID: r.ChannelID.String()}
	if err := cliente.GravarAuditoria(t.Context(), []auditoria.Linha{linha}); err != nil {
		t.Fatal(err)
	}
	fora := linha
	fora.CondominioID = "43"
	if err := cliente.GravarAuditoria(t.Context(), []auditoria.Linha{fora}); !errors.Is(err, atende.ErrGravacaoRecusada) {
		t.Fatalf("condomínio incompatível: %v", err)
	}
	var total int
	if err := b.Pool.QueryRow(t.Context(), `SELECT count(*) FROM hook_audit_logs`).Scan(&total); err != nil || total != 1 {
		t.Fatalf("linhas=%d erro=%v", total, err)
	}
}
