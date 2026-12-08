package atendimento

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go-concierge/internal/entrada"
	"go-concierge/internal/harness/ganchos"
	"go-concierge/internal/harness/ganchos/fixos"
	"go-concierge/internal/harness/ganchos/ganchostest"
	"go-concierge/internal/harness/pedidos"
)

type senderConteudoTeste struct {
	chamadas  int
	textos    int
	conteudos []entrada.ConteudoSaida
	err       error
}

func (s *senderConteudoTeste) Enviar(context.Context, entrada.Destino, string) error {
	s.textos++
	return nil
}
func (s *senderConteudoTeste) EnviarConteudo(_ context.Context, _ entrada.Destino, _ string, conteudo entrada.ConteudoSaida) error {
	s.conteudos = append(s.conteudos, conteudo)
	s.chamadas++
	return s.err
}

func TestEntregaPedidoReservaERecuperacao(t *testing.T) {
	for _, tc := range []struct {
		nome      string
		anterior  bool
		err       error
		resultado string
		chamadas  int
	}{
		{"aceita", false, nil, "enviada", 1},
		{"falha", false, &entregaRecusada{erro: errors.New("recusada")}, "falha", 1},
		{"incerta", false, &entrada.EntregaIncerta{Erro: errors.New("timeout")}, "incerta", 1},
		{"recuperação após reserva", true, nil, "incerta", 0},
	} {
		t.Run(tc.nome, func(t *testing.T) {
			ctx := context.Background()
			c := contatoDeTeste(t, "adm-a")
			agora := time.Now()
			p := &pedidos.Pedido{Protocolo: "P-TESTE001", CompanyID: c.CompanyID, Telefone: c.Telefone, CondoID: c.CondoID, Caso: "teste", Estado: pedidos.Coletando, CriadoEm: agora, AtualizadoEm: agora, Fluxo: &pedidos.EstadoFluxo{Entregas: map[string]string{"P-TESTE001:envio": "pendente"}}}
			cart := pedidos.Carteira{CompanyID: c.CompanyID, Telefone: c.Telefone, Pedidos: []*pedidos.Pedido{p}}
			store := pedidos.NovoFake()
			sender := &senderConteudoTeste{err: tc.err}
			svc := &Servico{Pedidos: store, Sender: sender}
			sess := &Sessao{revisaoEstado: 1}
			if err := store.Gravar(ctx, c, cart); err != nil {
				t.Fatal(err)
			}
			if tc.anterior {
				if ok, err := store.ReservarEntrega(ctx, c, p.Protocolo, "P-TESTE001:envio"); err != nil || !ok {
					t.Fatalf("reserva: %v %v", ok, err)
				}
			}
			e := &pedidos.EntregaPedido{Chave: "P-TESTE001:envio", Conteudo: entrada.ConteudoSaida{Tipo: "documento", URL: "https://exemplo.invalid/boleto"}}
			if err := svc.despacharEntregaPedido(ctx, sess, c, cart, p, e, 1); err != nil {
				t.Fatal(err)
			}
			gravada, err := store.Ler(ctx, c)
			if err != nil {
				t.Fatal(err)
			}
			if got := gravada.Por(p.Protocolo).Fluxo.Entregas[e.Chave]; got != tc.resultado || sender.chamadas != tc.chamadas {
				t.Fatalf("resultado=%q chamadas=%d", got, sender.chamadas)
			}
		})
	}
}

func TestClienteSaidaEnviaConteudoEChave(t *testing.T) {
	var cmd entrada.ComandoSaida
	servidor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"resultado":"enviada"}`))
	}))
	defer servidor.Close()
	cli := &ClienteSaida{URL: servidor.URL, HTTP: servidor.Client()}
	if err := cli.EnviarConteudo(context.Background(), entrada.Destino{Conector: "atende"}, "P-1:imagem", entrada.ConteudoSaida{Tipo: "imagem", QR: "codigo", Legenda: "legenda"}); err != nil {
		t.Fatal(err)
	}
	if cmd.Chave != "P-1:imagem" || cmd.Conteudo == nil || cmd.Conteudo.QR != "codigo" || cmd.Texto != "" {
		t.Fatalf("comando incorreto: %+v", cmd)
	}
}

type transferidorTeste struct{ chamadas int }

func (t *transferidorTeste) Transferir(context.Context, entrada.Destino, string) error {
	t.chamadas++
	return nil
}

func TestTransbordoRechecaEstadoDepoisDoAviso(t *testing.T) {
	for _, conector := range []string{"atende", "atende-emulado"} {
		t.Run(conector, func(t *testing.T) {
			svc, _, _ := servicoComPedidos(t)
			ev, err := Parse([]byte(eventoExemplo))
			if err != nil {
				t.Fatal(err)
			}
			msg := ev.Normalizar()
			msg.Origem = entrada.Origem{Conector: conector, Meio: "whatsapp", ConexaoID: "console"}
			msg.Destino = entrada.Destino{Conector: conector, Meio: "whatsapp", ConexaoID: "console", Protocolo: msg.ConversaID, Telefone: msg.Contato.Phone}
			msg.Texto = "quero falar com um atendente"
			msg, sess := preparar(t, svc, msg)
			transferidor := &transferidorTeste{}
			svc.Transferidor = transferidor
			svc.Sender = senderFunc(func(context.Context, entrada.Destino, string) error {
				sess.mu.Lock()
				sess.AtendimentoHumano = true
				sess.revisaoEstado++
				sess.mu.Unlock()
				return nil
			})
			if _, err := svc.Processar(context.Background(), msg); err != nil {
				t.Fatal(err)
			}
			sess.mu.Lock()
			transbordo := sess.Transbordo
			sess.mu.Unlock()
			if transferidor.chamadas != 0 || transbordo != nil && transbordo.Estado == "transferido" {
				t.Fatalf("transferiu após mudança de estado: %+v", transbordo)
			}
		})
	}
}

func TestRegraBloqueiaEntregaDeMidia(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, _ := servicoComMCPFluxo(t)
	sender := &senderConteudoTeste{}
	svc.Sender = sender
	regra := &ganchostest.Roteiro[ganchos.AntesDeResponder]{Decisao: ganchos.Decisao{Tipo: ganchos.Bloquear, Motivo: "Bloqueado pela regra."}}
	svc.Ganchos = ganchostest.Conjunto(fixos.Todos(), &ganchos.Indice{AntesDeResponder: ganchos.Nivel[ganchos.AntesDeResponder]{Globais: []ganchos.Gancho[ganchos.AntesDeResponder]{ganchostest.Gancho("regra", regra)}}})
	ev, err := Parse([]byte(eventoExemplo))
	if err != nil {
		t.Fatal(err)
	}
	msg := ev.Normalizar()
	msg.Origem = entrada.Origem{Conector: "atende-emulado", Meio: "whatsapp", ConexaoID: "console"}
	msg.Destino = entrada.Destino{Conector: "atende-emulado", Meio: "whatsapp", ConexaoID: "console", Protocolo: msg.ConversaID, Telefone: msg.Contato.Phone}
	msg.Texto = "qual o código de retirada da minha encomenda?"
	_, err = svc.Processar(context.Background(), msg)
	if err == nil || sender.chamadas != 0 {
		t.Fatalf("efeito bloqueado: erro=%v chamadas=%d", err, sender.chamadas)
	}
}
