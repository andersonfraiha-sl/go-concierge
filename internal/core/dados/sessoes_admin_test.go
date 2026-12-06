package dados

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"go-concierge/internal/core/banco/bancotest"
	canaispg "go-concierge/internal/core/dados/postgres/canais"
	sessoespg "go-concierge/internal/core/dados/postgres/sessoes"
	"go-concierge/internal/escopo"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/identidade"
)

func TestSessoesAdministrativasAnonimasPreservamEmpresa(t *testing.T) {
	b := bancotest.Novo(t)
	r, _, _ := registroValido(t)
	if _, err := b.Pool.Exec(t.Context(), `INSERT INTO channels(id,company_id,condo_id,channel_type,provider,endpoint_identifier,feature_mode,enabled,root_agent,updated_at) VALUES($1,$2,$3,'WEB','test',$4,'INHERIT',true,'root',now())`, r.ChannelID, r.CompanyID, r.CondoID, r.ChannelID.String()); err != nil {
		t.Fatal(err)
	}
	store := sessoespg.NovoSessaoPostgres(b)
	if err := store.Salvar(atende.ComEscopoSessao(t.Context(), r.CompanyID, r.ChannelID), r); err != nil {
		t.Fatal(err)
	}
	autoridade, err := identidade.NovaAutoridade()
	if err != nil {
		t.Fatal(err)
	}
	ops := NovasOperacoesAdministrativas(autoridade.Verificador(), escopo.Implantacao{})
	servidor, runtime, _, err := IniciarConfigurado(Config{Turno: NovoGravadorPostgres(b), Canais: canaispg.NovoPostgres(b.Pool), Sessoes: store, AdministracaoPrivada: ops})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = servidor.Fechar(context.Background()) })
	ctx := atende.ComEscopoSessao(t.Context(), r.CompanyID, uuid.Nil)
	sessoes := NovasSessoes(servidor.ClienteAdministrativo())
	if lista, err := sessoes.Listar(ctx, r.CompanyID, 200); err != nil || len(lista) != 1 || lista[0].ID != r.ID {
		t.Fatalf("listagem administrativa: %v %v", lista, err)
	}
	if lista, err := sessoes.Listar(atende.ComEscopoSessao(t.Context(), "outra", uuid.Nil), "outra", 200); err != nil || len(lista) != 0 {
		t.Fatalf("listagem de outra empresa: %v %v", lista, err)
	}
	if got, achou, err := sessoes.Carregar(ctx, r.ID); err != nil || !achou || got.ID != r.ID {
		t.Fatalf("leitura administrativa: %v %v", achou, err)
	}
	if err := sessoes.Salvar(ctx, r); err != nil {
		t.Fatal(err)
	}
	fora := atende.ComEscopoSessao(t.Context(), "outra", uuid.Nil)
	if _, achou, err := sessoes.Carregar(fora, r.ID); err != nil || achou {
		t.Fatalf("outra empresa: %v %v", achou, err)
	}
	if err := sessoes.Remover(fora, r.ID); err != nil {
		t.Fatalf("remoção de sessão ausente no escopo: %v", err)
	}
	if _, achou, err := sessoes.Carregar(ctx, r.ID); err != nil || !achou {
		t.Fatalf("remoção afetou outra empresa: %v %v", achou, err)
	}
	if _, err := NovasSessoes(runtime).Listar(ctx, r.CompanyID, 10); !errors.Is(err, atende.ErrEscopoSessao) {
		t.Fatalf("runtime lista sessões administrativas: %v", err)
	}
}
