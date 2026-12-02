package dados

import (
	"context"
	"errors"
	"testing"
	"time"

	"go-concierge/internal/core/banco/bancotest"
	memoriapg "go-concierge/internal/core/dados/postgres/memoria"
	pedidospg "go-concierge/internal/core/dados/postgres/pedidos"
	"go-concierge/internal/escopo"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/canais"
	"go-concierge/internal/harness/memoria"
	"go-concierge/internal/identidade"
)

func TestContatosAdministrativosEIntegracao(t *testing.T) {
	b := bancotest.Novo(t)
	r, contato, _ := registroValido(t)
	autoridade, err := identidade.NovaAutoridade()
	if err != nil {
		t.Fatal(err)
	}
	ops := NovasOperacoesAdministrativas(autoridade.Verificador(), escopo.Implantacao{AdministradoraFixa: contato.CompanyID}).ComContatos(memoriapg.NovoPostgres(b), pedidospg.NovoPostgres(b))
	repo := &repositorioCanalTeste{canal: canais.Canal{ID: r.ChannelID, CompanyID: r.CompanyID}}
	servidor, _, _, err := IniciarConfigurado(Config{Turno: gravadorFunc(nil), Canais: repo, AdministracaoPrivada: ops})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = servidor.Fechar(context.Background()) })
	admin := NovasMemorias(servidor.ClienteAdministrativo())
	m, err := admin.Ler(t.Context(), contato)
	if err != nil || m.CompanyID != contato.CompanyID {
		t.Fatalf("leitura administrativa: %+v %v", m, err)
	}
	m.Fatos = []memoria.Fato{{Chave: "preferencia", Texto: "teste", CondoID: contato.CondoID, Quando: time.Now(), Confianca: 1}}
	if err := admin.Gravar(t.Context(), contato, m); err != nil {
		t.Fatal(err)
	}
	fora := 43
	invalida := m
	invalida.Fatos = []memoria.Fato{{Chave: "fora", Texto: "teste", CondoID: &fora}}
	if err := admin.Gravar(t.Context(), contato, invalida); !errors.Is(err, atende.ErrGravacaoRecusada) {
		t.Fatalf("fato fora do contato: %v", err)
	}
	prova, err := autoridade.EmitirIntegracao()
	if err != nil {
		t.Fatal(err)
	}
	ctx := identidade.ComProva(t.Context(), prova)
	integracao := servidor.ClienteIntegracao()
	memorias := NovasMemorias(integracao)
	if lida, err := memorias.Ler(ctx, contato); err != nil || len(lida.Fatos) != 1 {
		t.Fatalf("integração lê memória: %+v %v", lida, err)
	}
	if _, err := memorias.Listar(ctx, "outra"); !errors.Is(err, atende.ErrGravacaoRecusada) {
		t.Fatalf("empresa fora da implantação: %v", err)
	}
	if _, err := memorias.Ler(t.Context(), contato); !errors.Is(err, atende.ErrEscopoSessao) {
		t.Fatalf("prova ausente: %v", err)
	}
	carteiras := NovosPedidos(integracao)
	cart, err := carteiras.Ler(ctx, contato)
	if err != nil {
		t.Fatal(err)
	}
	if err := carteiras.Gravar(ctx, contato, cart); !errors.Is(err, atende.ErrGravacaoRecusada) {
		t.Fatalf("integração não pode gravar pedidos: %v", err)
	}
	if _, err := admin.Ler(ctx, contato); !errors.Is(err, atende.ErrEscopoSessao) {
		t.Fatalf("integração não usa cliente administrativo: %v", err)
	}
}
