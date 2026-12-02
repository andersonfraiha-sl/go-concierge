package dados

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"go-concierge/internal/core/banco"
	auditoriapg "go-concierge/internal/core/dados/postgres/auditoria"
	"go-concierge/internal/escopo"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/canais"
	"go-concierge/internal/harness/ganchos/auditoria"
)

const rotaConsultasAdministrativas = "/interno/dados/v1/administracao/consultas"

type MetadadosCanais interface {
	ListarMetadados(context.Context, string) ([]canais.Resumo, error)
}
type ConsultasPostgres struct {
	banco  banco.Banco
	canais MetadadosCanais
}

func NovasConsultasPostgres(b banco.Banco, canais MetadadosCanais) *ConsultasPostgres {
	return &ConsultasPostgres{banco: b, canais: canais}
}

type ConsultasHTTP struct{ cliente *Cliente }

func NovasConsultas(c *Cliente) *ConsultasHTTP { return &ConsultasHTTP{cliente: c} }

type pedidoConsultas struct {
	Operacao, Acao, Empresa string
	Filtro                  auditoriapg.Filtro
	Depois                  *auditoriapg.Cursor
	Limite                  int
	Desde                   time.Time
	IDs                     []string
}
type respostaConsultas struct {
	Operacao, Resultado string
	Linhas              []auditoria.Linha
	Proximo             *auditoriapg.Cursor
	Disparos            map[string]int
	Canais              []canais.Resumo
}

func (s *ConsultasPostgres) empresaAuditoria(ctx context.Context, imp escopo.Implantacao, solicitada string) (string, error) {
	fixa := imp.AdministradoraFixa
	if fixa != "" {
		if !escopo.EmpresaValida(fixa) || solicitada != "" && solicitada != fixa {
			return "", atende.ErrEscopoSessao
		}
		return fixa, nil
	}
	if !escopo.EmpresaValida(solicitada) {
		return "", atende.ErrEscopoSessao
	}
	var existe bool
	if err := s.banco.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM channels WHERE company_id=$1)`, solicitada).Scan(&existe); err != nil {
		return "", err
	}
	if !existe {
		return "", atende.ErrEscopoSessao
	}
	return solicitada, nil
}
func registrarConsultasAdministrativas(mux *http.ServeMux, store *ConsultasPostgres, acessos *OperacoesAdministrativas, token string) {
	mux.HandleFunc("POST "+rotaConsultasAdministrativas, func(w http.ResponseWriter, r *http.Request) {
		var p pedidoConsultas
		if !lerPedido(w, r, token, 64<<10, &p) {
			return
		}
		res := respostaConsultas{Operacao: p.Operacao, Resultado: "recusada"}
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
		switch p.Acao {
		case "historico":
			if p.Limite < 1 || p.Limite > 200 || p.Filtro.Desde.IsZero() || p.Filtro.Ate.Before(p.Filtro.Desde) || p.Filtro.Ate.After(p.Filtro.Desde.AddDate(0, 12, 0)) {
				return
			}
			if p.Depois != nil && uuid.Validate(p.Depois.ID) != nil {
				return
			}
			empresa, e := store.empresaAuditoria(ctx, acessos.implantacao, p.Filtro.AdministradoraID)
			if e != nil {
				if !errors.Is(e, atende.ErrEscopoSessao) {
					res.Resultado, status = "indisponivel", http.StatusServiceUnavailable
				}
				return
			}
			res.Linhas, res.Proximo, err = auditoriapg.Listar(ctx, store.banco.Ent, auditoriapg.Escopo{Administradoras: []string{empresa}}, p.Filtro, p.Depois, p.Limite)
			for i := range res.Linhas {
				res.Linhas[i].Protocolo = ""
			}
		case "disparos":
			if len(p.IDs) > 200 || p.Desde.IsZero() {
				return
			}
			empresa, e := store.empresaAuditoria(ctx, acessos.implantacao, p.Empresa)
			if e != nil {
				if !errors.Is(e, atende.ErrEscopoSessao) {
					res.Resultado, status = "indisponivel", http.StatusServiceUnavailable
				}
				return
			}
			res.Disparos, err = auditoriapg.DisparosPorRegra(ctx, store.banco.Ent, empresa, p.Desde, p.IDs)
		case "canais":
			if e := validarAlvoAdministracao(p.Empresa, nil); e != nil || store.canais == nil {
				return
			}
			res.Canais, err = store.canais.ListarMetadados(ctx, p.Empresa)
		default:
			return
		}
		if err != nil {
			res.Resultado, status = "indisponivel", http.StatusServiceUnavailable
			return
		}
		res.Resultado, status = "lida", http.StatusOK
	})
}
func (c *ConsultasHTTP) consultar(ctx context.Context, p pedidoConsultas) (respostaConsultas, error) {
	if c == nil {
		return respostaConsultas{}, ErrDadosIndisponiveis
	}
	op, err := uuid.NewRandom()
	if err != nil {
		return respostaConsultas{}, err
	}
	p.Operacao = op.String()
	var res respostaConsultas
	cli := c.cliente
	status, _, err := requisitarJSON(ctx, cli.http, cli.base+rotaConsultasAdministrativas, cli.token, p, &res, 64<<10, limiteTurno, prazoAdministracao)
	if err == nil && res.Operacao == p.Operacao {
		if status == http.StatusForbidden && res.Resultado == "recusada" {
			return res, atende.ErrEscopoSessao
		}
		if status == http.StatusOK && res.Resultado == "lida" {
			return res, nil
		}
	}
	return res, errors.Join(ErrDadosIndisponiveis, err)
}
func (c *ConsultasHTTP) Historico(ctx context.Context, f auditoriapg.Filtro, depois *auditoriapg.Cursor, limite int) ([]auditoria.Linha, *auditoriapg.Cursor, error) {
	r, e := c.consultar(ctx, pedidoConsultas{Acao: "historico", Filtro: f, Depois: depois, Limite: limite})
	return r.Linhas, r.Proximo, e
}
func (c *ConsultasHTTP) Disparos(ctx context.Context, desde time.Time, ids []string) (map[string]int, error) {
	r, e := c.consultar(ctx, pedidoConsultas{Acao: "disparos", Desde: desde, IDs: ids})
	return r.Disparos, e
}
func (c *ConsultasHTTP) DisparosDaEmpresa(ctx context.Context, empresa string, desde time.Time, ids []string) (map[string]int, error) {
	r, e := c.consultar(ctx, pedidoConsultas{Acao: "disparos", Empresa: empresa, Desde: desde, IDs: ids})
	return r.Disparos, e
}
func (c *ConsultasHTTP) ListarMetadados(ctx context.Context, empresa string) ([]canais.Resumo, error) {
	r, e := c.consultar(ctx, pedidoConsultas{Acao: "canais", Empresa: empresa})
	return r.Canais, e
}
