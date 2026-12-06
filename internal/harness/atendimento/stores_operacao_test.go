package atendimento

import (
	"context"
	"errors"
	"testing"
	"time"

	"go-concierge/internal/escopo"
	"go-concierge/internal/harness/memoria"
	"go-concierge/internal/harness/pedidos"
)

type carteiraIntegracaoTeste struct {
	pedidos.Store
	errLeitura error
	gravacoes  int
}

func (s *carteiraIntegracaoTeste) Ler(ctx context.Context, c escopo.Contato) (pedidos.Carteira, error) {
	if s.errLeitura != nil {
		return pedidos.Carteira{}, s.errLeitura
	}
	return s.Store.Ler(ctx, c)
}

func (s *carteiraIntegracaoTeste) Gravar(context.Context, escopo.Contato, pedidos.Carteira) error {
	s.gravacoes++
	return errors.New("integração não pode gravar pedidos")
}

func TestStoresDaOperacaoPreservamCapacidades(t *testing.T) {
	contato, err := escopo.NovoContato("empresa", nil, "5511999999999")
	if err != nil {
		t.Fatal(err)
	}
	runtime := memoria.NovoFake()
	admin := memoria.NovoFake()
	m := memoria.Vazia(contato)
	m, _ = m.Upsert(memoria.Fato{Chave: "preferencia", Texto: "teste", Quando: time.Now()})
	if err := admin.Gravar(t.Context(), contato, m); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Gravar(t.Context(), contato, m); err != nil {
		t.Fatal(err)
	}
	s := &Servico{Memorias: runtime, Pedidos: pedidos.NovoFake()}
	ctx := ComStoresOperacao(t.Context(), nil, admin, nil, false)
	if _, err := s.EsquecerMemoria(ctx, contato, "preferencia"); err != nil {
		t.Fatal(err)
	}
	if got, err := admin.Ler(t.Context(), contato); err != nil || len(got.Fatos) != 0 {
		t.Fatalf("memória administrativa: %+v, %v", got, err)
	}
	if got, err := runtime.Ler(t.Context(), contato); err != nil || len(got.Fatos) != 1 {
		t.Fatalf("memória do runtime: %+v, %v", got, err)
	}
}

func TestIntegracaoLeCarteiraPendenteSemGravar(t *testing.T) {
	contato, err := escopo.NovoContato("empresa", nil, "5511999999999")
	if err != nil {
		t.Fatal(err)
	}
	integ := &carteiraIntegracaoTeste{Store: pedidos.NovoFake()}
	s := &Servico{Pedidos: pedidos.NovoFake()}
	pendente := pedidos.Carteira{Pedidos: []*pedidos.Pedido{{Protocolo: "pendente"}}}
	s.adiarCarteira(contato, pendente)
	ctx := ComStoresOperacao(t.Context(), nil, nil, integ, true)
	got, err := s.carregarCarteira(ctx, contato)
	if err != nil || got.Por("pendente") == nil || integ.gravacoes != 0 {
		t.Fatalf("carteira=%+v erro=%v gravações=%d", got, err, integ.gravacoes)
	}
	integ.errLeitura = errors.New("escopo recusado")
	if _, err := s.carregarCarteira(ctx, contato); !errors.Is(err, integ.errLeitura) {
		t.Fatalf("leitura sem autorização: %v", err)
	}
}
