package conciergeapi

import (
	"context"
	"errors"
	"net/http"

	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/memoria"
)

// Dado de morador pela integração: memória e pedidos de um contato, sempre recortados por
// administradora (?administradora=, obrigatória, ou a fixa da implantação). Os handlers são os
// das rotas /api, que já não dependem do usuário do contexto: o escopo vem de
// administradoraPedida e o telefone sai mascarado do log da requisição (caminhoMascarado).
// Aqui só muda quem autoriza: a chave de serviço no lugar do RBAC.
func (s *servidor) rotasIntegracaoMorador(mux *http.ServeMux) {
	mux.HandleFunc("GET /integracao/v1/memorias", s.comChaveDeIntegracao(s.comStoresIntegracao(s.memoriasListar)))
	mux.HandleFunc("GET /integracao/v1/memoria", s.comChaveDeIntegracao(s.comStoresIntegracao(s.memoriaLer)))
	mux.HandleFunc("DELETE /integracao/v1/memoria", s.comChaveDeIntegracao(s.comStoresIntegracao(s.memoriaEsquecer)))
	mux.HandleFunc("GET /integracao/v1/pedidos", s.comChaveDeIntegracao(s.comStoresIntegracao(s.pedidosLer)))
}

type chaveMemoriasIntegracao struct{}

func (s *servidor) comStoresIntegracao(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.memoriasIntegracao == nil || s.atende != nil && s.atende.Pedidos != nil && s.pedidosIntegracao == nil {
			writeErr(w, http.StatusServiceUnavailable, errors.New("dados da integração indisponíveis"))
			return
		}
		ctx := context.WithValue(r.Context(), chaveMemoriasIntegracao{}, s.memoriasIntegracao)
		ctx = atende.ComStoresOperacao(ctx, nil, s.memoriasIntegracao, s.pedidosIntegracao, true)
		h(w, r.WithContext(ctx))
	}
}

func (s *servidor) memoriasDaOperacao(ctx context.Context) memoria.Store {
	if store, ok := ctx.Value(chaveMemoriasIntegracao{}).(memoria.Store); ok && store != nil {
		return store
	}
	return s.memorias
}
