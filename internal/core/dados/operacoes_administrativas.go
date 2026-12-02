package dados

import (
	"go-concierge/internal/escopo"
	"go-concierge/internal/harness/memoria"
	"go-concierge/internal/harness/pedidos"
	"go-concierge/internal/identidade"
)

type OperacoesAdministrativas struct {
	verificador *identidade.Verificador
	implantacao escopo.Implantacao
	memorias    memoria.Store
	pedidos     pedidos.Store
}

func NovasOperacoesAdministrativas(verificador *identidade.Verificador, implantacao escopo.Implantacao) *OperacoesAdministrativas {
	return &OperacoesAdministrativas{verificador: verificador, implantacao: implantacao}
}

func (a *OperacoesAdministrativas) ComContatos(memorias memoria.Store, pedidos pedidos.Store) *OperacoesAdministrativas {
	a.memorias, a.pedidos = memorias, pedidos
	return a
}
