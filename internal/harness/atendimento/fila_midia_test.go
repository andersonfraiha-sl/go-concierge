package atendimento

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	okf "go-concierge/internal/core/catalogo/arquivos"
	"go-concierge/internal/harness/pedidos"
	"go-concierge/internal/harness/provedores/mcp"
	"go-concierge/internal/recurso"
)

type mcpFilaMidia struct{ *mcpFluxoFalso }

func (m *mcpFilaMidia) CallTool(ctx context.Context, nome string, args map[string]any) (*mcp.CallResult, error) {
	if strings.Contains(nome, "get-unit-fee-by-unit-id") {
		return resultadoMCPFluxo(`{"data":{"fee":{"is_available":true,"pdf_url":"https://exemplo.test/novo.pdf"}}}`), nil
	}
	return m.mcpFluxoFalso.CallTool(ctx, nome, args)
}

func (m *mcpFilaMidia) ExecutarRecurso(ctx context.Context, nome string, args map[string]any) (*recurso.Resultado, error) {
	r, err := m.CallTool(ctx, nome, args)
	return mcp.ConverterResultado(r), err
}

func prepararEsperaFila(t *testing.T, svc *Servico, sess *Sessao, sessao, mes, unidade string) string {
	t.Helper()
	c, err := okf.LoadCaso(filepath.Join(svc.Cat.(*okf.Catalogo).Root, "agentes", "concierge", "agentes", "boleto", "caso.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	ct, err := pedidos.ContratoDe(c)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	contato := sess.contato()
	cart, err := svc.Pedidos.Ler(ctx, contato)
	if err != nil {
		t.Fatal(err)
	}
	p := cart.Novo(ct, "boleto", contato.CondoID, pedidos.Origem{})
	p.SourceSessionID = sessao
	p.Estado = pedidos.Executando
	p.Valores["mes_vencimento"] = mes
	p.Valores["unidade"] = unidade
	p.Dados["boleto"] = map[string]any{"fee": map[string]any{"is_available": true, "pdf_url": "https://exemplo.test/original.pdf"}}
	p.Fluxo = &pedidos.EstadoFluxo{Versao: ct.VersaoFluxo, Passo: "esperar_resposta", Esperando: true, Entregas: map[string]string{p.Protocolo + ":primeira_entrega": "incerta", p.Protocolo + ":oferecer_reenvio": "enviada"}}
	if err := svc.Pedidos.Gravar(ctx, contato, cart); err != nil {
		t.Fatal(err)
	}
	return p.Protocolo
}

func carteiraFila(t *testing.T, svc *Servico, sess *Sessao) *pedidos.Carteira {
	t.Helper()
	c, err := svc.Pedidos.Ler(context.Background(), sess.contato())
	if err != nil {
		t.Fatal(err)
	}
	return &c
}

func TestFilaMidiaNovoBoletoEReenvioPosterior(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	cat := svc.Cat.(*okf.Catalogo)
	original := cat.Recursos
	cat.Recursos = func() []okf.Recurso {
		return append(original(), okf.Recurso{Name: "gruvi.bff.building-operation.get-unit-fee-by-unit-id-controller-handle", Kind: okf.KindAPI, Visibility: "private", Origem: okf.OrigemMCP, Params: []okf.ParamMeta{{Name: "companyId", Type: "string", Required: true}, {Name: "unitId", Type: "string", Required: true}, {Name: "filter_due_month", Type: "string", Required: true}}})
	}
	svc.Config.MCP = &mcpFilaMidia{&mcpFluxoFalso{resultadoEmpresa: resultadoMCPFluxo(`{"data":{"units":[{"id":"unit-109","id_fastpass":"109","label":"A - 101","unit":"A - 101","resident":{"name":"Vanderlei Martins","mobile_number":"5519981621916"}},{"id":"unit-110","id_fastpass":"110","label":"A - 102","unit":"A - 102","resident":{"name":"Vanderlei Martins","mobile_number":"5519981621916"}}]}}`)}}
	sender := &senderConteudoTeste{}
	svc.Sender = sender
	sess := falar(t, svc, "midia-1", "olá")
	antigo := prepararEsperaFila(t, svc, sess, sess.ID, "2026-10", "109")
	svc.ExtratorPedidos = extratorPedidosFunc(func(ctx context.Context, in pedidos.Entrada) (pedidos.Extracao, error) {
		if strings.Contains(in.Mensagem, "novo boleto") {
			for _, p := range in.Abertos {
				if p.Protocolo == antigo {
					t.Fatal("espera não deve ser associada pelo extrator")
				}
			}
			return pedidos.Extracao{Pedidos: []pedidos.PedidoExtraido{{Protocolo: antigo, Caso: "boleto", Valores: map[string]any{"mes_vencimento": "2026-11", "unidade": "110"}}}}, nil
		}
		return pedidos.Regras{}.Extrair(ctx, in)
	})
	falar(t, svc, "midia-2", "qual o horário da piscina?")
	if sender.chamadas != 0 || !carteiraFila(t, svc, sess).Por(antigo).Fluxo.Esperando {
		t.Fatal("outro assunto não pode reenviar o PDF")
	}
	sess = falar(t, svc, "midia-3", "quero novo boleto de novembro 2026")
	cart := carteiraFila(t, svc, sess)
	if len(cart.Pedidos) != 2 || cart.Por(antigo).Valores["mes_vencimento"] != "2026-10" || !cart.Por(antigo).Fluxo.Esperando {
		t.Fatalf("pedidos devem permanecer separados: %+v", cart.Pedidos)
	}
	if cart.Pedidos[1].Valores["mes_vencimento"] != "2026-11" || cart.Pedidos[1].Valores["unidade"] != "110" || cart.Pedidos[1].SourceSessionID != sess.ID {
		t.Fatalf("novo boleto: %+v", cart.Pedidos[1])
	}
	if sender.chamadas != 1 || sender.conteudos[0].URL != "https://exemplo.test/novo.pdf" {
		t.Fatalf("novo boleto deve avançar: envios=%+v pedido=%+v turno=%+v", sender.conteudos, cart.Pedidos[1], ultimoConcierge(sess))
	}
	falar(t, svc, "midia-4", "não recebi o boleto")
	cart = carteiraFila(t, svc, sess)
	if sender.chamadas != 2 || sender.conteudos[1].URL != "https://exemplo.test/original.pdf" || cart.Por(antigo).Estado != pedidos.Concluido || len(cart.Pedidos) != 2 {
		t.Fatalf("reenvio deve concluir o pedido original: envios=%+v pedidos=%+v", sender.conteudos, cart.Pedidos)
	}
}

func TestFilaMidiaReenvioAmbiguoSemEfeitos(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	sender := &senderConteudoTeste{}
	svc.Sender = sender
	sess := falar(t, svc, "ambiguo-1", "olá")
	p1 := prepararEsperaFila(t, svc, sess, sess.ID, "2026-10", "109")
	p2 := prepararEsperaFila(t, svc, sess, sess.ID, "2026-11", "109")
	falar(t, svc, "ambiguo-2", "não recebi o boleto")
	cart := carteiraFila(t, svc, sess)
	if sender.chamadas != 0 || len(cart.Pedidos) != 2 || !cart.Por(p1).Fluxo.Esperando || !cart.Por(p2).Fluxo.Esperando {
		t.Fatalf("resposta ambígua não pode executar pedidos: %+v", cart.Pedidos)
	}
}

func TestFilaMidiaEsperaNaoBloqueiaOutroCaso(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	sess := falar(t, svc, "caso-1", "olá")
	p := prepararEsperaFila(t, svc, sess, sess.ID, "2026-10", "109")
	sess = falar(t, svc, "caso-2", "quero solicitar uma opção")
	if r := ultimoConcierge(sess); !strings.Contains(r.Texto, "Qual opção você quer solicitar?") {
		t.Fatalf("outro caso deve avançar: %q", r.Texto)
	}
	if !carteiraFila(t, svc, sess).Por(p).Fluxo.Esperando {
		t.Fatal("espera deve permanecer disponível")
	}
}

func TestFilaMidiaPedidosDeOutraSessaoELegados(t *testing.T) {
	for _, tc := range []struct{ nome, sessao string }{{"outra sessão", "outra"}, {"legado sem sessão", ""}} {
		t.Run(tc.nome, func(t *testing.T) {
			svc, _, _ := servicoComPedidos(t)
			sess := falar(t, svc, "sessao-1", "olá")
			p := prepararEsperaFila(t, svc, sess, tc.sessao, "2026-10", "109")
			cart := carteiraFila(t, svc, sess)
			cart.Por(p).Fluxo.Esperando = false
			if err := svc.Pedidos.Gravar(context.Background(), sess.contato(), *cart); err != nil {
				t.Fatal(err)
			}
			sess = falar(t, svc, "sessao-2", "quero solicitar uma opção")
			if r := ultimoConcierge(sess); !strings.Contains(r.Texto, "Qual opção você quer solicitar?") {
				t.Fatalf("pedido sem sessão válida não deve bloquear: %q", r.Texto)
			}
			cart = carteiraFila(t, svc, sess)
			if cart.Por(p).Fluxo.Passo != "esperar_resposta" || cart.Por(p).Fluxo.Resposta != "" {
				t.Fatalf("pedido de outra sessão foi alterado: %+v", cart.Por(p))
			}
		})
	}
}

func TestFilaMidiaRespondeApenasEsperaDaSessao(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	sender := &senderConteudoTeste{}
	svc.Sender = sender
	sess := falar(t, svc, "escopo-1", "olá")
	outra := prepararEsperaFila(t, svc, sess, "outra", "2026-09", "109")
	atual := prepararEsperaFila(t, svc, sess, sess.ID, "2026-10", "109")
	falar(t, svc, "escopo-2", "não recebi o boleto")
	cart := carteiraFila(t, svc, sess)
	if sender.chamadas != 1 || cart.Por(atual).Estado != pedidos.Concluido || !cart.Por(outra).Fluxo.Esperando || len(cart.Pedidos) != 2 {
		t.Fatalf("somente a espera da sessão deve ser respondida: envios=%d pedidos=%+v", sender.chamadas, cart.Pedidos)
	}
}

func TestFilaMidiaLegadoNaoDeclarativoContinua(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	sess := falar(t, svc, "legado-1", "quero solicitar uma opção")
	cart := carteiraFila(t, svc, sess)
	p := cart.Abertos()[0]
	p.SourceSessionID = ""
	if err := svc.Pedidos.Gravar(context.Background(), sess.contato(), *cart); err != nil {
		t.Fatal(err)
	}
	sess = falar(t, svc, "legado-2", "verde")
	if r := ultimoConcierge(sess); !strings.Contains(r.Texto, "Para qual data?") {
		t.Fatalf("pedido legado deve continuar: %q", r.Texto)
	}
	if len(carteiraFila(t, svc, sess).Pedidos) != 1 {
		t.Fatal("resposta ao legado não deve criar outro pedido")
	}
}

func TestFilaMidiaEsperaIniciadaAvancaProximoNoMesmoTurno(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	sess := falar(t, svc, "inicio-espera-1", "olá")
	p := prepararEsperaFila(t, svc, sess, sess.ID, "2026-10", "109")
	cart := carteiraFila(t, svc, sess)
	cart.Por(p).Fluxo.Esperando = false
	c, err := okf.LoadCaso(filepath.Join(svc.Cat.(*okf.Catalogo).Root, "agentes", "concierge", "agentes", "segundo-teste", "caso.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	ct, err := pedidos.ContratoDe(c)
	if err != nil {
		t.Fatal(err)
	}
	outro := cart.Novo(ct, "segundo-teste", sess.contato().CondoID, pedidos.Origem{})
	outro.SourceSessionID = sess.ID
	if err := svc.Pedidos.Gravar(context.Background(), sess.contato(), *cart); err != nil {
		t.Fatal(err)
	}
	sess = falar(t, svc, "inicio-espera-2", "olá")
	if r := ultimoConcierge(sess); !strings.Contains(r.Texto, "Qual data para o segundo pedido?") {
		t.Fatalf("próximo pedido deve avançar no turno: %q", r.Texto)
	}
	if !carteiraFila(t, svc, sess).Por(p).Fluxo.Esperando {
		t.Fatal("pedido original deve continuar aguardando resposta")
	}
}

func TestFilaMidiaRespostaAmbiguaNaoCriaNovoPedido(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	sender := &senderConteudoTeste{}
	svc.Sender = sender
	sess := falar(t, svc, "resposta-ambigua-1", "olá")
	p := prepararEsperaFila(t, svc, sess, sess.ID, "2026-10", "109")
	cart := carteiraFila(t, svc, sess)
	outro := cart.Novo(mustContrato(t, svc), "solicitacao-teste", sess.contato().CondoID, pedidos.Origem{})
	outro.SourceSessionID = sess.ID
	outro.Estado = pedidos.Confirmando
	outro.Confirmacao = &pedidos.Confirmacao{Texto: "Confirma?"}
	if err := svc.Pedidos.Gravar(context.Background(), sess.contato(), *cart); err != nil {
		t.Fatal(err)
	}
	svc.ExtratorPedidos = extratorPedidosFunc(func(context.Context, pedidos.Entrada) (pedidos.Extracao, error) {
		return pedidos.Extracao{Pedidos: []pedidos.PedidoExtraido{{Caso: "boleto", Valores: map[string]any{"mes_vencimento": "2026-10"}}}, Confirmacoes: []pedidos.Confirmada{{Protocolo: outro.Protocolo, Resposta: "nao"}}}, nil
	})
	for i, texto := range []string{"reenvie o boleto de outubro", "mande o boleto de novo para unidade 102", "não recebi o boleto da unidade 102"} {
		falar(t, svc, fmt.Sprintf("resposta-ambigua-%d", i+2), texto)
		cart := carteiraFila(t, svc, sess)
		if sender.chamadas != 0 || len(cart.Pedidos) != 2 || !cart.Por(p).Fluxo.Esperando || cart.Por(outro.Protocolo).Confirmacao.Resposta != "" {
			t.Fatalf("resposta %q não pode criar ou reenviar boleto nem confirmar outro pedido: envios=%d pedidos=%+v", texto, sender.chamadas, cart.Pedidos)
		}
	}
}
