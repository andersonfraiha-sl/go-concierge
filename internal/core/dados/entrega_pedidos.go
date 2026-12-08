package dados

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go-concierge/internal/escopo"
	atende "go-concierge/internal/harness/atendimento"
)

var errReservaEmAndamento = errors.New("entrega já está em andamento")

const rotaReservarEntrega = "/interno/dados/v1/pedidos/reservar-entrega"

type pedidoReservaEntrega struct {
	pedidoCarteira
	Protocolo string `json:"protocolo"`
	Chave     string `json:"chave"`
}
type respostaReservaEntrega struct {
	Operacao  string `json:"operacao"`
	Reservada bool   `json:"reservada"`
}
type operacoesReservaEntrega interface {
	ReservarEntrega(context.Context, string, uuid.UUID, escopo.Contato, string, string) (bool, error)
}

func (p *PedidosPostgres) ReservarEntrega(ctx context.Context, empresa string, canal uuid.UUID, c escopo.Contato, protocolo, chave string) (bool, error) {
	tx, err := p.banco.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err = validarContatoNoCanal(ctx, tx, empresa, canal, c); err != nil {
		return false, err
	}
	var existe bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM requests WHERE protocol=$1 AND company_id=$2 AND phone_number=$3 AND ($4::integer IS NULL OR condo_id IS NOT DISTINCT FROM $4))`, protocolo, empresa, c.Telefone, c.CondoID).Scan(&existe)
	if err != nil {
		return false, err
	}
	if !existe {
		return false, atende.ErrEscopoSessao
	}
	var reservado string
	err = tx.QueryRow(ctx, `INSERT INTO request_delivery_reservations(protocol,delivery_key) VALUES($1,$2) ON CONFLICT DO NOTHING RETURNING protocol`, protocolo, chave).Scan(&reservado)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		var emAndamento bool
		if err = tx.QueryRow(ctx, `SELECT created_at > now() - interval '5 minutes' FROM request_delivery_reservations WHERE protocol=$1 AND delivery_key=$2`, protocolo, chave).Scan(&emAndamento); err != nil {
			return false, err
		}
		if emAndamento {
			return false, errReservaEmAndamento
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return reservado != "", nil
}

func registrarReservaEntrega(mux *http.ServeMux, store OperacoesPedidos, token string) {
	mux.HandleFunc("POST "+rotaReservarEntrega, func(w http.ResponseWriter, r *http.Request) {
		var p pedidoReservaEntrega
		if !lerPedido(w, r, token, 16<<10, &p) || !validarPedidoCarteira(w, p.pedidoCarteira, false) {
			return
		}
		repo, ok := store.(operacoesReservaEntrega)
		if !ok || p.Protocolo == "" || len(p.Chave) > 512 || !strings.HasPrefix(p.Chave, p.Protocolo+":") {
			http.Error(w, "reserva indisponível", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), prazoPedidos)
		defer cancel()
		reservada, err := repo.ReservarEntrega(ctx, p.Empresa, p.Canal, p.Contato, p.Protocolo, p.Chave)
		if errors.Is(err, errReservaEmAndamento) {
			http.Error(w, "entrega em andamento", http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, "reserva indisponível", http.StatusServiceUnavailable)
			return
		}
		responderPedidosReserva(w, respostaReservaEntrega{Operacao: p.Operacao, Reservada: reservada})
	})
}
func responderPedidosReserva(w http.ResponseWriter, res respostaReservaEntrega) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}
func (s *PedidosRoteados) ReservarEntrega(ctx context.Context, c escopo.Contato, protocolo, chave string) (bool, error) {
	p, _, err := pedidoDeCarteira(ctx, c)
	if err != nil {
		return false, err
	}
	var res respostaReservaEntrega
	status, _, err := requisitarJSON(ctx, s.cliente.http, s.cliente.base+rotaReservarEntrega, s.cliente.token, pedidoReservaEntrega{pedidoCarteira: p, Protocolo: protocolo, Chave: chave}, &res, 16<<10, 4096, prazoPedidos)
	if err != nil || status != http.StatusOK || res.Operacao != p.Operacao {
		return false, errors.Join(ErrDadosIndisponiveis, err)
	}
	return res.Reservada, nil
}

const rotaResultadoEntrega = "/interno/dados/v1/pedidos/resultado-entrega"

type pedidoResultadoEntrega struct {
	pedidoReservaEntrega
	Resultado string `json:"resultado"`
}
type respostaResultadoEntrega struct {
	Operacao  string `json:"operacao"`
	Resultado string `json:"resultado"`
	Revisao   int64  `json:"revisao"`
}
type operacoesResultadoEntrega interface {
	RegistrarResultadoEntrega(context.Context, string, uuid.UUID, escopo.Contato, string, string, string) (int64, error)
}

func (p *PedidosPostgres) RegistrarResultadoEntrega(ctx context.Context, empresa string, canal uuid.UUID, c escopo.Contato, protocolo, chave, resultado string) (int64, error) {
	if resultado != "enviada" && resultado != "falha" && resultado != "incerta" {
		return 0, errors.New("resultado inválido")
	}
	tx, err := p.banco.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err = validarContatoNoCanal(ctx, tx, empresa, canal, c); err != nil {
		return 0, err
	}
	var revisao int64
	if err = tx.QueryRow(ctx, `UPDATE request_wallet_revisions SET revision=revision+1 WHERE company_id=$1 AND phone_number=$2 RETURNING revision`, empresa, c.Telefone).Scan(&revisao); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `UPDATE request_delivery_reservations d SET resultado=CASE WHEN d.resultado='enviada' THEN d.resultado WHEN $5='enviada' THEN $5 ELSE COALESCE(d.resultado,$5) END FROM requests r WHERE d.protocol=r.protocol AND r.company_id=$1 AND r.phone_number=$2 AND ($3::integer IS NULL OR r.condo_id IS NOT DISTINCT FROM $3) AND d.protocol=$4 AND d.delivery_key=$6`, empresa, c.Telefone, c.CondoID, protocolo, resultado, chave)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() != 1 {
		return 0, atende.ErrEscopoSessao
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return revisao, nil
}

func registrarResultadoEntrega(mux *http.ServeMux, store OperacoesPedidos, token string) {
	mux.HandleFunc("POST "+rotaResultadoEntrega, func(w http.ResponseWriter, r *http.Request) {
		var p pedidoResultadoEntrega
		if !lerPedido(w, r, token, 16<<10, &p) || !validarPedidoCarteira(w, p.pedidoCarteira, false) {
			return
		}
		repo, ok := store.(operacoesResultadoEntrega)
		if !ok || p.Protocolo == "" || len(p.Chave) > 512 || !strings.HasPrefix(p.Chave, p.Protocolo+":") || (p.Resultado != "enviada" && p.Resultado != "falha" && p.Resultado != "incerta") {
			http.Error(w, "resultado inválido", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), prazoPedidos)
		defer cancel()
		revisao, err := repo.RegistrarResultadoEntrega(ctx, p.Empresa, p.Canal, p.Contato, p.Protocolo, p.Chave, p.Resultado)
		if err != nil {
			http.Error(w, "resultado indisponível", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(respostaResultadoEntrega{Operacao: p.Operacao, Resultado: "gravada", Revisao: revisao})
	})
}
func (s *PedidosRoteados) RegistrarResultadoEntrega(ctx context.Context, c escopo.Contato, protocolo, chave, resultado string) (int64, error) {
	p, _, err := pedidoDeCarteira(ctx, c)
	if err != nil {
		return 0, err
	}
	var res respostaResultadoEntrega
	status, _, err := requisitarJSON(ctx, s.cliente.http, s.cliente.base+rotaResultadoEntrega, s.cliente.token, pedidoResultadoEntrega{pedidoReservaEntrega: pedidoReservaEntrega{pedidoCarteira: p, Protocolo: protocolo, Chave: chave}, Resultado: resultado}, &res, 16<<10, 4096, prazoPedidos)
	if err != nil || status != http.StatusOK || res.Operacao != p.Operacao || res.Resultado != "gravada" || res.Revisao < 1 {
		return 0, errors.Join(ErrDadosIndisponiveis, err)
	}
	return res.Revisao, nil
}
