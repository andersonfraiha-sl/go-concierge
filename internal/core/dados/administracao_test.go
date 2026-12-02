package dados

import (
	"context"
	"errors"
	"testing"

	"go-concierge/internal/core/banco/bancotest"
	adminpg "go-concierge/internal/core/dados/postgres/admin"
	"go-concierge/internal/escopo"
	atende "go-concierge/internal/harness/atendimento"
	admin "go-concierge/internal/harness/configuracao"
	"go-concierge/internal/identidade"
)

func TestAdministracaoAnonimaPreservaValidacaoEConcorrencia(t *testing.T) {
	b := bancotest.Novo(t)
	if _, err := b.Pool.Exec(t.Context(), `INSERT INTO channels(id,company_id,condo_id,channel_type,provider,endpoint_identifier,feature_mode,enabled,root_agent,updated_at) VALUES('10000000-0000-0000-0000-000000000001','empresa',42,'WEB','test','a','INHERIT',true,'root',now())`); err != nil {
		t.Fatal(err)
	}
	autoridade, err := identidade.NovaAutoridade()
	if err != nil {
		t.Fatal(err)
	}
	ops := NovasOperacoesAdministrativas(autoridade.Verificador(), escopo.Implantacao{})
	servidor, runtime, _, err := IniciarConfigurado(Config{Turno: gravadorFunc(nil), AdministracaoPrivada: ops, Administracao: adminpg.NovoPostgres(b.Ent)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = servidor.Fechar(context.Background()) })
	api := NovaAdministracao(servidor.ClienteAdministrativo())
	m, err := api.Ler(t.Context())
	if err != nil || len(m.Condominios) != 1 {
		t.Fatalf("metadados: %+v %v", m, err)
	}
	alvo := admin.Alvo{Dona: "empresa", Condominio: "42"}
	if _, err := api.SalvarOrientacao(t.Context(), alvo, admin.Orientacao{Geral: "permitida"}); err != nil {
		t.Fatal(err)
	}
	condo := 42
	if m, err := api.ConteudoConfigurado(t.Context(), "empresa", &condo); err != nil || m.Orientacoes["42"].Geral != "permitida" {
		t.Fatalf("conteúdo: %+v %v", m, err)
	}
	if _, err := api.SalvarOrientacao(t.Context(), admin.Alvo{Dona: "empresa", Condominio: "inválido"}, admin.Orientacao{}); !errors.Is(err, atende.ErrEscopoSessao) {
		t.Fatalf("alvo inválido: %v", err)
	}
	if _, err := NovaAdministracao(runtime).Ler(t.Context()); err == nil {
		t.Fatal("runtime acessou administração")
	}
}
