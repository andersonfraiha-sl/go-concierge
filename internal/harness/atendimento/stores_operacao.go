package atendimento

import (
	"context"

	"go-concierge/internal/harness/memoria"
	"go-concierge/internal/harness/pedidos"
)

type chaveStoresOperacao struct{}

type storesOperacao struct {
	sessoes               SessaoStore
	memorias              memoria.Store
	pedidos               pedidos.Store
	somenteLeituraPedidos bool
}

func ComStoresOperacao(ctx context.Context, sessoes SessaoStore, memorias memoria.Store, carteiras pedidos.Store, somenteLeituraPedidos bool) context.Context {
	return context.WithValue(ctx, chaveStoresOperacao{}, storesOperacao{sessoes, memorias, carteiras, somenteLeituraPedidos})
}

func (s *Sessoes) storeDoContexto(ctx context.Context) SessaoStore {
	if stores, ok := ctx.Value(chaveStoresOperacao{}).(storesOperacao); ok && stores.sessoes != nil {
		return stores.sessoes
	}
	return s.store
}

func (s *Servico) memoriasDoContexto(ctx context.Context) memoria.Store {
	if stores, ok := ctx.Value(chaveStoresOperacao{}).(storesOperacao); ok && stores.memorias != nil {
		return stores.memorias
	}
	return s.Memorias
}

func (s *Servico) pedidosDoContexto(ctx context.Context) pedidos.Store {
	if stores, ok := ctx.Value(chaveStoresOperacao{}).(storesOperacao); ok && stores.pedidos != nil {
		return stores.pedidos
	}
	return s.Pedidos
}
