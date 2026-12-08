package atendimento

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go-concierge/internal/entrada"
	"go-concierge/internal/harness/pedidos"
)

type senderMidiaBloqueado struct {
	iniciou chan struct{}
	liberar chan struct{}
	vezes   atomic.Int32
}

type senderAvisoBloqueado struct {
	iniciou chan struct{}
	liberar chan struct{}
	vezes   atomic.Int32
}

func (s *senderAvisoBloqueado) Enviar(context.Context, entrada.Destino, string) error {
	if s.vezes.Add(1) == 1 {
		close(s.iniciou)
	}
	<-s.liberar
	return nil
}

func (*senderMidiaBloqueado) Enviar(context.Context, entrada.Destino, string) error { return nil }

func (s *senderMidiaBloqueado) EnviarConteudo(context.Context, entrada.Destino, string, entrada.ConteudoSaida) error {
	if s.vezes.Add(1) == 1 {
		close(s.iniciou)
	}
	<-s.liberar
	return &entrada.EntregaIncerta{Erro: errors.New("resultado externo incerto")}
}

func TestIntervencaoNaoAguardaEntregaEmAndamento(t *testing.T) {
	for _, conector := range []string{"atende", "atende-emulado"} {
		for _, encerrada := range []bool{false, true} {
			nome := conector + "/humano"
			if encerrada {
				nome = conector + "/encerrado"
			}
			t.Run(nome, func(t *testing.T) {
				svc, sess, msg, _, store := prepararPedidoMidiaQA(t, conector, "esperar_resposta")
				sender := &senderMidiaBloqueado{iniciou: make(chan struct{}), liberar: make(chan struct{})}
				var liberar sync.Once
				t.Cleanup(func() { liberar.Do(func() { close(sender.liberar) }) })
				svc.Sender = sender
				msg.ID, msg.Texto = "midia-bloqueada", "não recebi"
				turno := make(chan error, 1)
				go func() { _, err := svc.Processar(context.Background(), msg); turno <- err }()
				select {
				case <-sender.iniciou:
				case <-time.After(3 * time.Second):
					t.Fatal("entrega não iniciou")
				}
				evento := msg
				evento.ID, evento.Texto = "midia-intervencao", "atendimento assumido"
				recebido := make(chan error, 1)
				go func() {
					var err error
					if encerrada {
						_, err = svc.Encerrar(context.Background(), evento)
					} else {
						_, err = svc.RegistrarHumano(context.Background(), evento)
					}
					recebido <- err
				}()
				select {
				case err := <-recebido:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("intervenção aguardou a entrega externa")
				}
				recarregada, ok, err := NewSessoes(svc.Sessoes.store).Get(context.Background(), sess.ID)
				if err != nil || !ok || recarregada.Encerrada != encerrada || !encerrada && !recarregada.AtendimentoHumano {
					t.Fatalf("estado da sessão não persistido: %+v %v", recarregada, err)
				}
				nova := msg
				nova.ID, nova.Revisao = "midia-depois", 0
				suprimida := make(chan error, 1)
				go func() { _, err := svc.Processar(context.Background(), nova); suprimida <- err }()
				select {
				case err := <-suprimida:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("novo turno aguardou a entrega externa")
				}
				if sender.vezes.Load() != 1 {
					t.Fatal("houve reenvio após intervenção")
				}
				liberar.Do(func() { close(sender.liberar) })
				select {
				case <-turno:
				case <-time.After(3 * time.Second):
					t.Fatal("turno não encerrou após liberar a entrega")
				}
				cart, err := store.Ler(context.Background(), sess.contato())
				if err != nil {
					t.Fatal(err)
				}
				estado := pedidos.ComAtendente
				if encerrada {
					estado = pedidos.Cancelado
				}
				p := cart.Por("P-MIDIA01")
				if p.Estado != estado || p.Fluxo.Esperando || pedidos.ResponderEntrega(p, "não recebi") {
					t.Fatalf("espera persistiu após reconciliação: %+v", p)
				}
			})
		}
	}
}

func TestIntervencaoNaoReativaDuranteAvisoBloqueado(t *testing.T) {
	for _, conector := range []string{"atende", "atende-emulado"} {
		t.Run(conector, func(t *testing.T) {
			svc, sess, msg, _, store := prepararPedidoMidiaQA(t, conector, "transbordo_entrega")
			sender := &senderAvisoBloqueado{iniciou: make(chan struct{}), liberar: make(chan struct{})}
			var liberar sync.Once
			t.Cleanup(func() { liberar.Do(func() { close(sender.liberar) }) })
			svc.Sender = sender
			transferidor := &transferidorTeste{}
			svc.Transferidor = transferidor
			msg.ID, msg.Texto = "aviso-bloqueado", "continue"
			turno := make(chan error, 1)
			go func() { _, err := svc.Processar(context.Background(), msg); turno <- err }()
			select {
			case <-sender.iniciou:
			case <-time.After(3 * time.Second):
				t.Fatal("aviso não iniciou")
			}
			evento := msg
			evento.ID, evento.Texto = "aviso-intervencao", "atendimento assumido"
			if _, err := svc.RegistrarHumano(context.Background(), evento); err != nil {
				t.Fatal(err)
			}
			nova := msg
			nova.ID, nova.Texto, nova.Revisao = "aviso-depois", "não recebi", 0
			suprimida := make(chan error, 1)
			go func() { _, err := svc.Processar(context.Background(), nova); suprimida <- err }()
			select {
			case err := <-suprimida:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("novo turno aguardou o aviso externo")
			}
			if sender.vezes.Load() != 1 {
				t.Fatal("houve nova resposta durante atendimento humano")
			}
			liberar.Do(func() { close(sender.liberar) })
			select {
			case <-turno:
			case <-time.After(3 * time.Second):
				t.Fatal("turno não encerrou após liberar o aviso")
			}
			cart, err := store.Ler(context.Background(), sess.contato())
			if err != nil {
				t.Fatal(err)
			}
			if cart.Por("P-MIDIA01").Estado != pedidos.ComAtendente || transferidor.chamadas != 0 {
				t.Fatalf("pedido ou transferência após intervenção: %+v, %d", cart.Por("P-MIDIA01"), transferidor.chamadas)
			}
		})
	}
}
