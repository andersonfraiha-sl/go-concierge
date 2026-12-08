package atendimento

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go-concierge/internal/core/banco/bancotest"
	pedidospg "go-concierge/internal/core/dados/postgres/pedidos"
	"go-concierge/internal/entrada"
	"go-concierge/internal/escopo"
	"go-concierge/internal/harness/pedidos"
)

type storeEntregaCASTeste struct {
	*pedidospg.Postgres
	reservada bool
}

func (s *storeEntregaCASTeste) ReservarEntrega(context.Context, escopo.Contato, string, string) (bool, error) {
	if s.reservada {
		return false, nil
	}
	s.reservada = true
	return true, nil
}

type senderEntregaCASTeste struct {
	aoEnviar func() error
	chamadas int
	textos   int
}

func (s *senderEntregaCASTeste) Enviar(context.Context, entrada.Destino, string) error {
	s.textos++
	return nil
}
func (s *senderEntregaCASTeste) EnviarConteudo(context.Context, entrada.Destino, string, entrada.ConteudoSaida) error {
	s.chamadas++
	return s.aoEnviar()
}

func TestEntregaResultadoTardioPreservaCarteiraConcorrentePostgres(t *testing.T) {
	b := bancotest.Novo(t)
	ctx := t.Context()
	contato := contatoDeTeste(t, "adm-a")
	if _, err := b.Pool.Exec(ctx, `INSERT INTO catalog_files(path,content,sha256,updated_at) VALUES('agentes/test/caso.yaml','','test',now()); INSERT INTO use_cases(id,file_path,agent_path,name,summary,visibility,source_sha256,updated_at) VALUES('caso','agentes/test/caso.yaml','agentes/test','Caso','','PUBLIC','test',now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Pool.Exec(ctx, `INSERT INTO company_use_cases(id,company_id,use_case_id,enabled,default_available,updated_at) VALUES($1,$2,'caso',true,true,now())`, uuid.New(), contato.CompanyID); err != nil {
		t.Fatal(err)
	}
	pg := pedidospg.NovoPostgres(b)
	store := &storeEntregaCASTeste{Postgres: pg}
	agora := time.Now()
	chave := "P-LATE:envio"
	pedido := &pedidos.Pedido{Protocolo: "P-LATE", CompanyID: contato.CompanyID, Telefone: contato.Telefone, Caso: "caso", Estado: pedidos.Coletando, CriadoEm: agora, AtualizadoEm: agora, Fluxo: &pedidos.EstadoFluxo{Entregas: map[string]string{chave: "pendente"}}}
	if err := store.Gravar(ctx, contato, pedidos.Carteira{CompanyID: contato.CompanyID, Telefone: contato.Telefone, Pedidos: []*pedidos.Pedido{pedido}}); err != nil {
		t.Fatal(err)
	}
	cart, err := store.Ler(ctx, contato)
	if err != nil {
		t.Fatal(err)
	}
	sender := &senderEntregaCASTeste{aoEnviar: func() error {
		nova, err := pg.Ler(ctx, contato)
		if err != nil {
			return err
		}
		if err = pedidos.RegistrarEntrega(nova.Pedidos[0], chave, "incerta"); err != nil {
			return err
		}
		nova.Pedidos[0].Fluxo.Esperando = true
		return pg.Gravar(ctx, contato, nova)
	}}
	svc := &Servico{Pedidos: store, Sender: sender}
	sess := &Sessao{revisaoEstado: 1}
	entrega := &pedidos.EntregaPedido{Chave: chave, Conteudo: entrada.ConteudoSaida{Tipo: "documento", URL: "https://exemplo.invalid/documento"}}
	err = svc.despacharEntregaPedido(ctx, sess, contato, cart, cart.Pedidos[0], entrega, 1)
	if !errors.Is(err, pedidos.ErrRevisaoConflitante) || sender.chamadas != 1 {
		t.Fatalf("resultado=%v chamadas=%d", err, sender.chamadas)
	}
	final, err := store.Ler(ctx, contato)
	if err != nil {
		t.Fatal(err)
	}
	f := final.Pedidos[0].Fluxo
	if !f.Esperando || f.Entregas[chave] != "incerta" || f.EvidenciasTardias[chave] != "enviada" {
		t.Fatalf("estado regrediu: %+v", f)
	}
	if err := svc.despacharEntregaPedido(ctx, sess, contato, final, final.Pedidos[0], entrega, 1); err != nil || sender.chamadas != 1 {
		t.Fatalf("repetição após conflito: erro=%v chamadas=%d", err, sender.chamadas)
	}
}
