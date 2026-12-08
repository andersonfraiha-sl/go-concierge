package atendimento

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	okf "go-concierge/internal/core/catalogo/arquivos"
	"go-concierge/internal/entrada"
	"go-concierge/internal/escopo"
	"go-concierge/internal/harness/pedidos"
)

type senderMidiaQA struct {
	senderConteudoTeste
	avisos []string
}

func (s *senderMidiaQA) Enviar(_ context.Context, _ entrada.Destino, texto string) error {
	s.avisos = append(s.avisos, texto)
	return nil
}

func prepararPedidoMidiaQA(t *testing.T, conector, passo string) (*Servico, *Sessao, entrada.Mensagem, *senderMidiaQA, *pedidos.Fake) {
	t.Helper()
	svc, _, store := servicoComPedidos(t)
	sender := &senderMidiaQA{}
	svc.Sender = sender
	ev, err := Parse([]byte(eventoExemplo))
	if err != nil {
		t.Fatal(err)
	}
	msg := ev.Normalizar()
	msg.Origem = entrada.Origem{Conector: conector, Meio: "whatsapp", ConexaoID: "console"}
	msg.Destino = entrada.Destino{Conector: conector, Meio: "whatsapp", ConexaoID: "console", Protocolo: msg.ConversaID, Telefone: msg.Contato.Phone}
	msg.ID, msg.Texto = "qa-preparo", "oi"
	sess, err := svc.Processar(context.Background(), msg)
	if err != nil {
		t.Fatal(err)
	}
	sender.avisos = nil
	c := sess.contato()
	caso, err := okf.LoadCaso(filepath.Join(svc.Cat.(*okf.Catalogo).Root, "agentes", "concierge", "agentes", "boleto", "caso.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	contrato, err := pedidos.ContratoDe(caso)
	if err != nil {
		t.Fatal(err)
	}
	agora := time.Now()
	p := &pedidos.Pedido{Protocolo: "P-MIDIA01", CompanyID: c.CompanyID, Telefone: c.Telefone, CondoID: c.CondoID, SourceSessionID: sess.ID, Caso: "boleto", CasoNome: "Boleto", Agente: "boleto", Estado: pedidos.Executando, CriadoEm: agora, AtualizadoEm: agora,
		Valores: map[string]any{"unidade": "109", "mes_vencimento": "2026-10"}, Dados: map[string]any{"boleto": map[string]any{"fee": map[string]any{"pdf_url": "https://exemplo.invalid/boleto.pdf"}}},
		Fluxo: &pedidos.EstadoFluxo{Versao: contrato.VersaoFluxo, Passo: passo, Esperando: passo == "esperar_resposta", Entregas: map[string]string{"P-MIDIA01:primeira_entrega": "incerta", "P-MIDIA01:oferecer_reenvio": "enviada"}}}
	if err := store.Gravar(context.Background(), c, pedidos.Carteira{CompanyID: c.CompanyID, Telefone: c.Telefone, Pedidos: []*pedidos.Pedido{p}}); err != nil {
		t.Fatal(err)
	}
	return svc, sess, msg, sender, store
}

type carteiraComConflitoQA struct {
	*pedidos.Fake
	conflitos int
}

type carteiraComFalhaQA struct {
	*pedidos.Fake
	falhar bool
}

func (s *carteiraComFalhaQA) Gravar(ctx context.Context, c escopo.Contato, cart pedidos.Carteira) error {
	if s.falhar {
		s.falhar = false
		return errors.New("falha simulada de persistência")
	}
	return s.Fake.Gravar(ctx, c, cart)
}

func TestQAMidiaRecuperaIntervencaoAntesDeRetomar(t *testing.T) {
	svc, sess, msg, _, store := prepararPedidoMidiaQA(t, "atende-emulado", "esperar_resposta")
	svc.Pedidos = &carteiraComFalhaQA{Fake: store, falhar: true}
	msg.ID = "qa-falha-persistencia"
	if _, err := svc.RegistrarHumano(context.Background(), msg); err == nil {
		t.Fatal("falha de persistência deveria ser informada")
	}
	msg.ID, msg.Texto = "qa-retomar", "não recebi"
	if _, _, err := svc.PrepararMensagem(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	cart, err := store.Ler(context.Background(), sess.contato())
	if err != nil {
		t.Fatal(err)
	}
	if p := cart.Por("P-MIDIA01"); p.Estado != pedidos.ComAtendente || p.Fluxo.Esperando {
		t.Fatalf("retomada antes da recuperação: %+v", p)
	}
}

func (s *carteiraComConflitoQA) Gravar(ctx context.Context, c escopo.Contato, cart pedidos.Carteira) error {
	if s.conflitos > 0 {
		s.conflitos--
		return pedidos.ErrRevisaoConflitante
	}
	return s.Fake.Gravar(ctx, c, cart)
}

func TestQAMidiaConflitoDaCarteira(t *testing.T) {
	for _, evento := range []string{"humano", "encerrado", "transbordo"} {
		t.Run(evento, func(t *testing.T) {
			svc, sess, msg, _, store := prepararPedidoMidiaQA(t, "atende-emulado", "esperar_resposta")
			conflitante := &carteiraComConflitoQA{Fake: store, conflitos: 1}
			svc.Pedidos = conflitante
			msg.ID = "qa-conflito"
			var err error
			switch evento {
			case "humano":
				_, err = svc.RegistrarHumano(context.Background(), msg)
			case "encerrado":
				_, err = svc.Encerrar(context.Background(), msg)
			case "transbordo":
				err = svc.marcarPedidosAoAtendente(context.Background(), sess.contato(), sess.ID, []PedidoTurno{{Protocolo: "P-MIDIA01", Evento: "transbordo_pendente"}})
			}
			if err != nil || conflitante.conflitos != 0 {
				t.Fatalf("conflito não reconciliado: %v", err)
			}
			cart, err := store.Ler(context.Background(), sess.contato())
			if err != nil {
				t.Fatal(err)
			}
			estado := pedidos.ComAtendente
			if evento == "encerrado" {
				estado = pedidos.Cancelado
			}
			if p := cart.Por("P-MIDIA01"); p.Estado != estado || p.Fluxo.Esperando {
				t.Fatalf("estado após conflito: %+v", p)
			}
		})
	}
}

func TestQAMidiaIntervencaoDuranteAviso(t *testing.T) {
	for _, conector := range []string{"atende-emulado", "atende"} {
		for _, encerrado := range []bool{false, true} {
			nome := conector + "/humano"
			if encerrado {
				nome = conector + "/encerrado"
			}
			t.Run(nome, func(t *testing.T) {
				svc, sess, msg, _, store := prepararPedidoMidiaQA(t, conector, "transbordo_entrega")
				transferidor := &transferidorTeste{}
				svc.Transferidor = transferidor
				svc.Sender = senderFunc(func(ctx context.Context, _ entrada.Destino, _ string) error {
					evento := msg
					evento.ID = "qa-aviso-intervencao"
					var err error
					if encerrado {
						_, err = svc.Encerrar(ctx, evento)
					} else {
						_, err = svc.RegistrarHumano(ctx, evento)
					}
					return err
				})
				msg.ID, msg.Texto = "qa-aviso-corrida", "continue"
				if _, err := svc.Processar(context.Background(), msg); err != nil {
					t.Fatal(err)
				}
				cart, err := store.Ler(context.Background(), sess.contato())
				if err != nil {
					t.Fatal(err)
				}
				estado := pedidos.ComAtendente
				if encerrado {
					estado = pedidos.Cancelado
				}
				if p := cart.Por("P-MIDIA01"); transferidor.chamadas != 0 || p.Estado != estado {
					t.Fatalf("transferiu após intervenção: chamadas=%d pedido=%+v", transferidor.chamadas, p)
				}
			})
		}
	}
}

func TestQAMidiaTransbordoConfirmado(t *testing.T) {
	for _, conector := range []string{"atende-emulado", "atende"} {
		t.Run(conector, func(t *testing.T) {
			svc, sess, msg, sender, store := prepararPedidoMidiaQA(t, conector, "esperar_resposta")
			sender.err = &entrada.EntregaIncerta{Erro: errors.New("timeout simulado")}
			transferidor := &transferidorTeste{}
			svc.Transferidor = transferidor
			msg.ID, msg.Texto = "qa-transbordo", "não recebi"
			if _, err := svc.Processar(context.Background(), msg); err != nil {
				t.Fatal(err)
			}
			cart, err := store.Ler(context.Background(), sess.contato())
			if err != nil {
				t.Fatal(err)
			}
			if p := cart.Por("P-MIDIA01"); p.Estado != pedidos.ComAtendente || p.Fluxo.Entregas["P-MIDIA01:segunda_entrega"] != "incerta" || sender.chamadas != 1 || transferidor.chamadas != 1 || sess.Transbordo == nil || sess.Transbordo.Estado != "transferido" {
				t.Fatalf("pedido=%+v transferência=%+v chamadas=%d", p, sess.Transbordo, transferidor.chamadas)
			}
			if len(sender.avisos) != 1 || !strings.Contains(sender.avisos[0], "Não consegui entregar ou confirmar o boleto.") || !strings.Contains(sender.avisos[0], "Ainda não tenho confirmação de que ela assumiu a conversa.") {
				t.Fatalf("aviso incompleto: %q", sender.avisos)
			}
		})
	}
}

func TestQAMidiaEscopoETransbordoLegado(t *testing.T) {
	svc, sess, msg, _, store := prepararPedidoMidiaQA(t, "atende-emulado", "esperar_resposta")
	ctx := context.Background()
	c := sess.contato()
	cart, err := store.Ler(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	base := *cart.Por("P-MIDIA01")
	outro := base
	outro.Protocolo, outro.SourceSessionID = "P-OUTRA", "outra-sessao"
	finalizado := base
	finalizado.Protocolo, finalizado.Estado = "P-FINAL", pedidos.Concluido
	legado := base
	legado.Protocolo, legado.SourceSessionID, legado.Fluxo, legado.Estado = "P-LEGADO", "", nil, pedidos.Coletando
	cart.Pedidos = append(cart.Pedidos, &outro, &finalizado, &legado)
	if err := store.Gravar(ctx, c, cart); err != nil {
		t.Fatal(err)
	}
	turnos := []PedidoTurno{{Protocolo: "P-MIDIA01", Evento: "transbordo_pendente"}, {Protocolo: "P-OUTRA", Evento: "transbordo_pendente"}, {Protocolo: "P-FINAL", Evento: "transbordo_pendente"}, {Protocolo: "P-LEGADO", Evento: "transbordo_pendente"}}
	if err := svc.marcarPedidosAoAtendente(ctx, c, sess.ID, turnos); err != nil {
		t.Fatal(err)
	}
	cart, err = store.Ler(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	for prot, estado := range map[string]string{"P-MIDIA01": pedidos.ComAtendente, "P-OUTRA": pedidos.Executando, "P-FINAL": pedidos.Concluido, "P-LEGADO": pedidos.ComAtendente} {
		if cart.Por(prot).Estado != estado {
			t.Fatalf("%s: estado %s, esperado %s", prot, cart.Por(prot).Estado, estado)
		}
	}
	msg.ID = "qa-escopo-humano"
	if _, err := svc.RegistrarHumano(ctx, msg); err != nil {
		t.Fatal(err)
	}
	cart, err = store.Ler(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if cart.Por("P-OUTRA").Estado != pedidos.Executando || !cart.Por("P-OUTRA").Fluxo.Esperando || cart.Por("P-FINAL").Estado != pedidos.Concluido {
		t.Fatal("intervenção alterou outro pedido ou um pedido concluído")
	}
}

func TestQAMidiaIntervencaoInvalidaEspera(t *testing.T) {
	for _, encerramento := range []bool{false, true} {
		for _, conector := range []string{"atende-emulado", "atende"} {
			nome := conector + "/humano"
			if encerramento {
				nome = conector + "/encerrado"
			}
			t.Run(nome, func(t *testing.T) {
				svc, sess, msg, sender, store := prepararPedidoMidiaQA(t, conector, "esperar_resposta")
				msg.ID, msg.Texto = "qa-intervencao", "assumi"
				var ok bool
				var err error
				if encerramento {
					ok, err = svc.Encerrar(context.Background(), msg)
				} else {
					ok, err = svc.RegistrarHumano(context.Background(), msg)
				}
				if !ok || err != nil {
					t.Fatalf("evento: %v %v", ok, err)
				}
				cart, err := store.Ler(context.Background(), sess.contato())
				if err != nil {
					t.Fatal(err)
				}
				p := cart.Por("P-MIDIA01")
				esperado := pedidos.ComAtendente
				if encerramento {
					esperado = pedidos.Cancelado
				}
				if p.Estado != esperado || p.Fluxo.Esperando || pedidos.ResponderEntrega(p, "não recebi") {
					t.Fatalf("espera não invalidada: %+v", p)
				}
				msg.ID, msg.Texto = "qa-depois", "não recebi"
				if _, err := svc.Processar(context.Background(), msg); err != nil {
					t.Fatal(err)
				}
				if sender.chamadas != 0 {
					t.Fatalf("envio após intervenção: %d", sender.chamadas)
				}
			})
		}
	}
}

func TestQAMidiaAvisoFalhoNaoTransfere(t *testing.T) {
	for _, conector := range []string{"atende-emulado", "atende"} {
		for _, parcial := range []bool{false, true} {
			nome := conector + "/recusado"
			if parcial {
				nome = conector + "/parcial"
			}
			t.Run(nome, func(t *testing.T) {
				svc, sess, msg, _, store := prepararPedidoMidiaQA(t, conector, "transbordo_entrega")
				transferidor := &transferidorTeste{}
				svc.Transferidor = transferidor
				svc.Sender = senderFunc(func(context.Context, entrada.Destino, string) error {
					if parcial {
						return &entrada.EntregaParcial{Partes: []string{"Não consegui entregar o boleto."}, Erro: errors.New("aviso incompleto")}
					}
					return errors.New("aviso recusado")
				})
				msg.ID, msg.Texto = "qa-aviso", "continue"
				_, _ = svc.Processar(context.Background(), msg)
				cart, err := store.Ler(context.Background(), sess.contato())
				if err != nil {
					t.Fatal(err)
				}
				if transferidor.chamadas != 0 || cart.Por("P-MIDIA01").Estado != pedidos.Executando {
					t.Fatal("transbordo sem aviso integral")
				}
			})
		}
	}
}
