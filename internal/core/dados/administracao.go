package dados

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"go-concierge/internal/escopo"
	atende "go-concierge/internal/harness/atendimento"
	admin "go-concierge/internal/harness/configuracao"
)

const rotaAdministracao = "/interno/dados/v1/administracao/consulta"
const prazoAdministracao = 5 * time.Second

type ConsultaAdministracao interface {
	Ler(context.Context) (admin.Mapeamento, error)
	ConteudoConfigurado(context.Context, string, *int) (admin.Mapeamento, error)
}

type AdministracaoHTTP struct {
	cliente *Cliente
}

func NovaAdministracao(c *Cliente) *AdministracaoHTTP {
	return &AdministracaoHTTP{cliente: c}
}

type pedidoAdministracao struct {
	Operacao   string
	Acao       string
	Empresa    string
	Condominio *int
}

type respostaAdministracao struct {
	Operacao   string
	Resultado  string
	Mapeamento *admin.Mapeamento
}

func validarAlvoAdministracao(empresa string, condo *int) error {
	if !escopo.CondominioValido(condo) || empresa != "" && !escopo.EmpresaValida(empresa) || empresa == "" && condo != nil {
		return atende.ErrEscopoSessao
	}
	return nil
}

func registrarConsultaAdministracao(mux *http.ServeMux, store ConsultaAdministracao, token string) {
	mux.HandleFunc("POST "+rotaAdministracao, func(w http.ResponseWriter, r *http.Request) {
		var p pedidoAdministracao
		if !lerPedido(w, r, token, 16<<10, &p) {
			return
		}
		res := respostaAdministracao{Operacao: p.Operacao, Resultado: "recusada"}
		status := http.StatusForbidden
		defer func() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(res)
		}()
		if _, err := uuid.Parse(p.Operacao); err != nil {
			return
		}
		ctx, cancelar := context.WithTimeout(r.Context(), prazoAdministracao)
		defer cancelar()
		var err error
		var m admin.Mapeamento
		switch p.Acao {
		case "metadados", "escopos_historico":
			m, err = store.Ler(ctx)
		case "conteudo":
			if e := validarAlvoAdministracao(p.Empresa, p.Condominio); e != nil {
				return
			}
			m, err = store.ConteudoConfigurado(ctx, p.Empresa, p.Condominio)
		default:
			return
		}
		if err != nil {
			res.Resultado, status = "indisponivel", http.StatusServiceUnavailable
			return
		}
		res.Resultado, res.Mapeamento, status = "lida", &m, http.StatusOK
	})
}

func (a *AdministracaoHTTP) consultar(ctx context.Context, p pedidoAdministracao) (admin.Mapeamento, error) {
	op, err := uuid.NewRandom()
	if err != nil {
		return admin.Mapeamento{}, err
	}
	p.Operacao = op.String()
	var res respostaAdministracao
	c := a.cliente
	status, _, err := requisitarJSON(ctx, c.http, c.base+rotaAdministracao, c.token, p, &res, 16<<10, limiteTurno, prazoAdministracao)
	if err == nil && res.Operacao == p.Operacao {
		if status == http.StatusForbidden && res.Resultado == "recusada" {
			return admin.Mapeamento{}, atende.ErrEscopoSessao
		}
		if status == http.StatusOK && res.Resultado == "lida" && res.Mapeamento != nil {
			return *res.Mapeamento, nil
		}
	}
	return admin.Mapeamento{}, errors.Join(ErrDadosIndisponiveis, err)
}

func (a *AdministracaoHTTP) Ler(ctx context.Context) (admin.Mapeamento, error) {
	return a.consultar(ctx, pedidoAdministracao{Acao: "metadados"})
}

func (a *AdministracaoHTTP) ConteudoConfigurado(ctx context.Context, empresa string, condo *int) (admin.Mapeamento, error) {
	return a.consultar(ctx, pedidoAdministracao{Acao: "conteudo", Empresa: empresa, Condominio: condo})
}
