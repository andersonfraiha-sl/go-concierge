package atendimento

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"

	"go-concierge/internal/core/administracao/regras"
	"go-concierge/internal/entrada"
	"go-concierge/internal/harness/ganchos"
	"go-concierge/internal/harness/ganchos/fixos"
	"go-concierge/internal/harness/ganchos/ganchostest"
	"go-concierge/internal/harness/pedidos"
)

const regraQueBloqueiaSolicitacao = `{"nome":"Solicitação bloqueada","evento":"antes_da_ferramenta",
"alvo":{"administradora":"adm-a","condominios":["101"]},
"condicoes":[{"tipo":"ferramenta","nomes":["solicitacoes.executar"]}],
"decisao":{"tipo":"bloquear","mensagem":"Solicitações bloqueadas por aqui."},"ativa":true}`

func indiceDaRegraDeSolicitacao(t *testing.T) *ganchos.Indice {
	t.Helper()
	indice, erros := regras.Compilar([]regras.RegraGravada{{ID: idRegraDeTeste("r1"), Versao: 1, Ativa: true, Definicao: []byte(regraQueBloqueiaSolicitacao)}})
	if len(erros) > 0 {
		t.Fatal(erros)
	}
	return indice
}

func servicoComRegraDeSolicitacao(t *testing.T) *Servico {
	t.Helper()
	svc, _, _ := servicoComPedidos(t)
	svc.Ganchos = ganchostest.Conjunto(fixos.Todos(), indiceDaRegraDeSolicitacao(t))
	return svc
}

func TestPreviaCancelaASolicitacaoAntesDaPrimeiraPergunta(t *testing.T) {
	svc := servicoComRegraDeSolicitacao(t)
	sess := falar(t, svc, "previa-1", "quero solicitar uma opção")
	r := ultimoConcierge(sess)
	if !strings.Contains(r.Texto, "Solicitações bloqueadas por aqui.") || strings.Contains(r.Texto, "Qual opção") {
		t.Fatalf("devia cancelar com a mensagem da regra, sem perguntar a opção: %q", r.Texto)
	}
	if len(r.Pedidos) == 0 || r.Pedidos[len(r.Pedidos)-1].Estado != pedidos.Cancelado {
		t.Fatalf("o pedido devia ficar cancelado: %+v", r.Pedidos)
	}
}

// A prévia que cancela o pedido vira uma linha de auditoria, gravada depois da resposta: o
// turno com o auditor vai ao banco antes da resposta tantas vezes quanto o turno sem auditor.
func TestPreviaQueCancelaAuditaUmaLinhaDepoisDaResposta(t *testing.T) {
	msg := mensagemDoMorador(eventoCom(t, "quero solicitar uma opção"), 1, 0)
	base, _, contadorBase := servicoNoPostgres(t) // o conjunto é fixado no primeiro uso: um serviço por medida
	base.Ganchos, base.Auditoria = ganchostest.Conjunto(fixos.Todos(), regraNoCanalAmplo(indiceDaRegraDeSolicitacao(t))), nil
	semAuditor := medir(t, base, contadorBase, msg)
	svc, db, contador := servicoNoPostgres(t)
	comAuditor(svc, db, regraNoCanalAmplo(indiceDaRegraDeSolicitacao(t)))

	m := medir(t, svc, contador, msg)

	sess, ok, err := svc.Sessao(ComEscopoSessao(t.Context(), "adm-a", uuid.Nil), msg.ConversaID)
	if err != nil || !ok {
		t.Fatalf("sessão do turno: %v", err)
	}
	if r := ultimoConcierge(sess); !strings.Contains(r.Texto, "Solicitações bloqueadas por aqui.") {
		t.Fatalf("a prévia devia ter bloqueado: %q", r.Texto)
	}
	if m.idas != semAuditor.idas {
		t.Errorf("idas antes da resposta = %d, want %d (as do turno sem auditor)", m.idas, semAuditor.idas)
	}
	linhas := linhasDaRegra(t, db, "r1")
	if len(linhas) != 1 || linhas[0].Decisao != "BLOCK" || linhas[0].CondominioID != "" {
		t.Fatalf("o bloqueio que cancelou devia ter uma linha: %+v", linhas)
	}
}

func TestPreviaSemRegraNaoMudaOFluxo(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	sess := falar(t, svc, "previa-3", "quero solicitar uma opção")
	if r := ultimoConcierge(sess); !strings.Contains(r.Texto, "Qual opção você quer solicitar?") {
		t.Fatalf("sem regra o fluxo pergunta a opção: %q", r.Texto)
	}
}

const regraDeSolicitacaoAte22h = `{"nome":"Solicitação só até 22h","evento":"antes_da_ferramenta",
"alvo":{"administradora":"adm-a","condominios":["101"]},
"condicoes":[{"tipo":"ferramenta","nomes":["solicitacoes.executar"]},
{"tipo":"fora_do_horario","inicio":"06:00","fim":"22:00","fonte":{"tipo":"agora"}}],
"decisao":{"tipo":"bloquear","mensagem":"Solicitações só das 6h às 22h."},"ativa":true}`

func servicoComRegraAte22h(t *testing.T, agora string) *Servico {
	t.Helper()
	indice, erros := regras.Compilar([]regras.RegraGravada{{ID: "r22", Versao: 1, Ativa: true, Definicao: []byte(regraDeSolicitacaoAte22h)}})
	if len(erros) > 0 {
		t.Fatal(erros)
	}
	instante, err := time.Parse(time.RFC3339, agora)
	if err != nil {
		t.Fatal(err)
	}
	svc, _, _ := servicoComPedidos(t)
	svc.Ganchos = ganchostest.Conjunto(fixos.Todos(), indice)
	svc.Agora = func() time.Time { return instante }
	return svc
}

func TestPreviaDaRegraDeHorarioBloqueiaAs22h30(t *testing.T) {
	svc := servicoComRegraAte22h(t, "2026-11-05T01:30:00Z") // 22h30 em São Paulo
	r := ultimoConcierge(falar(t, svc, "previa-22h30", "quero solicitar uma opção"))
	if !strings.Contains(r.Texto, "Solicitações só das 6h às 22h.") || strings.Contains(r.Texto, "Qual opção") {
		t.Fatalf("às 22h30 devia cancelar antes da primeira pergunta: %q", r.Texto)
	}
}

func TestPreviaDaRegraDeHorarioDeixaPassarAs21h(t *testing.T) {
	svc := servicoComRegraAte22h(t, "2026-11-05T00:00:00Z") // 21h00 em São Paulo
	r := ultimoConcierge(falar(t, svc, "previa-21h", "quero solicitar uma opção"))
	if !strings.Contains(r.Texto, "Qual opção você quer solicitar?") {
		t.Fatalf("às 21h a pergunta sai: %q", r.Texto)
	}
}

func TestPreviaComGanchoQueFalhaNaoCancela(t *testing.T) {
	quebrado := ganchos.Gancho[ganchos.AntesDaFerramenta]{
		Nome: "regra", Falha: ganchos.FechadaSeGrava, Origem: ganchos.Origem{RegraID: "r-quebrada"},
		Avaliar: func(ganchos.AntesDaFerramenta) (ganchos.AntesDaFerramenta, ganchos.Decisao) { panic("regra quebrada") },
	}
	idx := &ganchos.Indice{AntesDaFerramenta: ganchos.Nivel[ganchos.AntesDaFerramenta]{Globais: []ganchos.Gancho[ganchos.AntesDaFerramenta]{quebrado}}}
	svc, _, _ := servicoComPedidos(t)
	svc.Ganchos = ganchostest.Conjunto(fixos.Todos(), idx)
	r := ultimoConcierge(falar(t, svc, "previa-falha", "quero solicitar uma opção"))
	if !strings.Contains(r.Texto, "Qual opção você quer solicitar?") {
		t.Fatalf("falha na previsão não cancela o pedido: %q", r.Texto)
	}
}

const regraQueConfirmaSolicitacao = `{"nome":"Confirmar solicitação à noite","evento":"antes_da_ferramenta",
"alvo":{"administradora":"adm-a","condominios":["101"]},
"condicoes":[{"tipo":"ferramenta","nomes":["solicitacoes.executar"]},
{"tipo":"fora_do_horario","inicio":"06:00","fim":"22:00","fonte":{"tipo":"agora"}}],
"decisao":{"tipo":"confirmar","pergunta":"Já é tarde, confirma a solicitação?"},"ativa":true}`

const perguntaDaRegraDeSolicitacao = "Já é tarde, confirma a solicitação?"

func indiceDaRegraQueConfirma(t *testing.T) *ganchos.Indice {
	t.Helper()
	indice, erros := regras.Compilar([]regras.RegraGravada{{ID: idRegraDeTeste("rc"), Versao: 2, Ativa: true, Definicao: []byte(regraQueConfirmaSolicitacao)}})
	if len(erros) > 0 {
		t.Fatal(erros)
	}
	return indice
}

// conversaDaSolicitacao fala com o serviço numa conversa só e devolve a resposta de cada fala.
func conversaDaSolicitacao(t *testing.T, svc *Servico) func(texto string) string {
	t.Helper()
	pedidos.Agora = func() time.Time { return time.Date(2026, 11, 4, 12, 0, 0, 0, time.Local) }
	t.Cleanup(func() { pedidos.Agora = time.Now })
	instante := time.Date(2026, 11, 5, 1, 30, 0, 0, time.UTC) // 22h30 em São Paulo
	svc.Agora = func() time.Time { return instante }
	svc.Config.Agora = svc.Agora // o relógio dos eventos do harness
	i := 0
	return func(texto string) string {
		t.Helper()
		i++
		msg := mensagemDaConversaDeTeste(t, svc, texto, i)
		sess, err := svc.Processar(t.Context(), msg)
		if err != nil {
			t.Fatalf("%q: %v", texto, err)
		}
		svc.Aguardar()
		return ultimoConcierge(sess).Texto
	}
}

func mensagemDaConversaDeTeste(t *testing.T, svc *Servico, texto string, i int) entrada.Mensagem {
	t.Helper()
	msg := mensagemDoMorador(eventoCom(t, texto), 7, i)
	if svc.Canais == nil {
		msg.CompanyID = ""
		msg.ChannelID = uuid.Nil
	}
	return msg
}

// ateAPerguntaDaRegra leva a solicitação até o sim do caso: a escrita roda e a regra, que ainda
// não teve a pergunta dela feita, segura a escrita e pergunta.
func ateAPerguntaDaRegra(t *testing.T, fala func(string) string) {
	t.Helper()
	ateAConfirmacaoDoCaso(t, fala)
	r := fala("sim")
	if !strings.Contains(r, perguntaDaRegraDeSolicitacao) || strings.Contains(r, "Não consegui concluir") || strings.Contains(r, "Solicitação confirmada") {
		t.Fatalf("o sim do caso leva à pergunta da regra, sem falha: %q", r)
	}
}

// ateAConfirmacaoDoCaso leva a solicitação até a confirmação do caso, sem a pergunta da regra.
func ateAConfirmacaoDoCaso(t *testing.T, fala func(string) string) {
	t.Helper()
	if r := fala("quero solicitar uma opção"); !strings.Contains(r, "Qual opção") {
		t.Fatalf("a regra não pergunta antes da escrita: %q", r)
	}
	if r := fala("verde"); !strings.Contains(r, "Para qual data?") {
		t.Fatalf("depois da opção, a data: %q", r)
	}
	if r := fala("15/11"); !strings.Contains(r, "Confirma a solicitação de Opção verde") || strings.Contains(r, perguntaDaRegraDeSolicitacao) {
		t.Fatalf("primeiro só a confirmação do caso: %q", r)
	}
}

func TestPerguntaDaRegraSaiDepoisDoSimDoCasoEOProximoSimGrava(t *testing.T) {
	svc, db, _ := servicoNoPostgres(t)
	comAuditor(svc, db, regraNoCanalAmplo(indiceDaRegraQueConfirma(t)))
	fala := conversaDaSolicitacao(t, svc)

	ateAPerguntaDaRegra(t, fala)
	linhas := linhasDaRegra(t, db, "rc")
	if len(linhas) != 1 || linhas[0].Decisao != "CONFIRM" || linhas[0].RegraVersao != 2 {
		t.Fatalf("a pergunta da escrita real tem uma linha; as prévias, nenhuma: %+v", linhas)
	}
	if r := fala("sim"); !strings.Contains(r, "Solicitação confirmada") {
		t.Fatalf("o sim à pergunta da regra deixa a escrita passar: %q", r)
	}
	if n := len(linhasDaRegra(t, db, "rc")); n != 1 {
		t.Fatalf("a escrita que passou não ganha linha: %d linhas", n)
	}
}

func TestNaoAPerguntaDaRegraCancelaOPedido(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	svc.Ganchos = ganchostest.Conjunto(fixos.Todos(), indiceDaRegraQueConfirma(t))
	fala := conversaDaSolicitacao(t, svc)

	ateAPerguntaDaRegra(t, fala)
	if r := fala("não"); !strings.Contains(r, "cancelado") || strings.Contains(r, "Solicitação confirmada") {
		t.Fatalf("o não cancela como o não da confirmação do caso: %q", r)
	}
}

func TestSimQueNaoVemDepoisDaPerguntaNaoRespondeARegra(t *testing.T) {
	sess := &Sessao{PerguntasDeRegra: []string{perguntaDaRegraDeSolicitacao}}
	if got := sess.tomarPerguntasConfirmadas("quero outra data"); len(got) != 0 || len(sess.PerguntasDeRegra) != 0 {
		t.Fatalf("mensagem que não confirma não responde e esquece a pergunta: %v %v", got, sess.PerguntasDeRegra)
	}
	sess.PerguntasDeRegra = []string{perguntaDaRegraDeSolicitacao}
	if got := sess.tomarPerguntasConfirmadas("sim"); len(got) != 1 || len(sess.PerguntasDeRegra) != 0 {
		t.Fatalf("o sim responde a pergunta da resposta anterior, uma vez só: %v %v", got, sess.PerguntasDeRegra)
	}
	if got := sess.tomarPerguntasConfirmadas("sim"); len(got) != 0 {
		t.Fatalf("um segundo sim já não tem pergunta a responder: %v", got)
	}
}

// sessaoDaSolicitacao é a sessão da conversa de conversaDaSolicitacao.
func sessaoDaSolicitacao(t *testing.T, svc *Servico) *Sessao {
	t.Helper()
	sess, ok, err := svc.Sessao(t.Context(), mensagemDoMorador(eventoCom(t, "x"), 7, 0).ConversaID)
	if err != nil || !ok {
		t.Fatalf("sessão da conversa: %v", err)
	}
	return sess
}

func perguntasGuardadas(sess *Sessao) []string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return slices.Clone(sess.PerguntasDeRegra)
}

func TestPerguntaDaRegraFicaGuardadaDepoisDaRespostaEnviada(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	svc.Ganchos = ganchostest.Conjunto(fixos.Todos(), indiceDaRegraQueConfirma(t))
	ateAPerguntaDaRegra(t, conversaDaSolicitacao(t, svc))
	if got := perguntasGuardadas(sessaoDaSolicitacao(t, svc)); !slices.Equal(got, []string{perguntaDaRegraDeSolicitacao}) {
		t.Fatalf("a pergunta que saiu fica para o próximo sim: %v", got)
	}
}

// envioQueFalha devolve o erro dado em todo envio.
type envioQueFalha struct{ err error }

func (e envioQueFalha) Enviar(context.Context, entrada.Destino, string) error { return e.err }

func TestTurnoSemRespostaEnviadaNaoGuardaAPergunta(t *testing.T) {
	casos := []struct {
		nome string
		err  error
	}{
		{"envio que falha", errors.New("canal fora do ar")},
		{"turno cancelado na entrega", context.Canceled},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			svc, _, _ := servicoComPedidos(t)
			svc.Ganchos = ganchostest.Conjunto(fixos.Todos(), indiceDaRegraQueConfirma(t))
			fala := conversaDaSolicitacao(t, svc)
			ateAConfirmacaoDoCaso(t, fala)
			svc.Sender = envioQueFalha{err: c.err}

			_, _ = svc.Processar(t.Context(), mensagemDaConversaDeTeste(t, svc, "sim", 99))
			svc.Aguardar()

			if got := perguntasGuardadas(sessaoDaSolicitacao(t, svc)); len(got) != 0 {
				t.Fatalf("pergunta que não chegou ao morador não pode ser respondida: %v", got)
			}
		})
	}
}

func TestPerguntasDeRegraSomemQuandoAConversaMuda(t *testing.T) {
	casos := []struct {
		nome  string
		mudar func(svc *Servico, sess *Sessao)
	}{
		{"atendente fala", func(_ *Servico, sess *Sessao) {
			sess.registrarHumano(entrada.Mensagem{ID: "evt-atendente", Autor: "atendente", Texto: "sigo com a solicitação?"})
		}},
		{"protocolo encerra", func(_ *Servico, sess *Sessao) { sess.encerrar(entrada.Mensagem{ID: "evt-fim"}) }},
		{"transbordo", func(svc *Servico, sess *Sessao) { svc.marcarTransbordo(sess, "pediu atendente", "morador", "") }},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			svc, _, _ := servicoComPedidos(t)
			sess := &Sessao{PerguntasDeRegra: []string{perguntaDaRegraDeSolicitacao}}
			c.mudar(svc, sess)
			if got := perguntasGuardadas(sess); len(got) != 0 {
				t.Fatalf("a pergunta não pode valer para o sim que vem depois: %v", got)
			}
		})
	}
}

func TestPerguntasDeRegraSobrevivemAGravacaoDaSessao(t *testing.T) {
	sess, err := NewSessoes(NovaSessaoEmMemoria()).Abrir(t.Context(), entrada.Mensagem{ConversaID: "P-10", Tenant: "t", Contato: entrada.Contato{Phone: "5511999"}})
	if err != nil {
		t.Fatal(err)
	}
	sess.PerguntasDeRegra = []string{perguntaDaRegraDeSolicitacao}
	r, err := sess.Registro()
	if err != nil {
		t.Fatal(err)
	}
	restaurada, err := RestaurarSessao(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := restaurada.tomarPerguntasConfirmadas("sim"); !slices.Equal(got, []string{perguntaDaRegraDeSolicitacao}) {
		t.Fatalf("o sim depois de um restart responde a pergunta gravada: %v", got)
	}
}

func regraNoCanalAmplo(idx *ganchos.Indice) *ganchos.Indice {
	for _, regras := range idx.AntesDaFerramenta.PorCondominio {
		idx.AntesDaFerramenta.Globais = append(idx.AntesDaFerramenta.Globais, regras...)
	}
	idx.AntesDaFerramenta.PorCondominio = nil
	return idx
}

func TestPerguntaDeRegraNaoRetornaAposHumanoDuranteEnvio(t *testing.T) {
	svc, _, _ := servicoComPedidos(t)
	svc.Ganchos = ganchostest.Conjunto(fixos.Todos(), indiceDaRegraQueConfirma(t))
	pedidos.Agora = func() time.Time { return time.Date(2026, 11, 4, 12, 0, 0, 0, time.Local) }
	t.Cleanup(func() { pedidos.Agora = time.Now })
	instante := time.Date(2026, 11, 5, 1, 30, 0, 0, time.UTC)
	svc.Agora = func() time.Time { return instante }
	svc.Config.Agora = svc.Agora
	i := 0
	mensagem := func(texto string) entrada.Mensagem {
		i++
		msg := mensagemDoMorador(eventoCom(t, texto), 91, i)
		msg.CompanyID = ""
		msg.ChannelID = uuid.Nil
		return msg
	}
	var sess *Sessao
	fala := func(texto string) string {
		var err error
		sess, err = svc.Processar(t.Context(), mensagem(texto))
		if err != nil {
			t.Fatal(err)
		}
		svc.Aguardar()
		return ultimoConcierge(sess).Texto
	}
	ateAConfirmacaoDoCaso(t, fala)
	iniciou, liberar := make(chan struct{}), make(chan struct{})
	original := svc.Sender
	svc.Sender = senderFunc(func(ctx context.Context, destino entrada.Destino, texto string) error {
		if strings.Contains(texto, perguntaDaRegraDeSolicitacao) {
			close(iniciou)
			<-liberar
			return nil
		}
		return original.Enviar(ctx, destino, texto)
	})
	pergunta := mensagem("sim")
	terminou := make(chan error, 1)
	go func() { _, err := svc.Processar(context.Background(), pergunta); terminou <- err }()
	select {
	case <-iniciou:
	case <-time.After(5 * time.Second):
		t.Fatal("envio da pergunta não iniciou")
	}
	humana := pergunta
	humana.ID, humana.Autor, humana.Texto = "evento-humano", "atendente", "Eu assumo."
	aplicada, err := svc.RegistrarHumano(t.Context(), humana)
	if err != nil || !aplicada {
		close(liberar)
		t.Fatalf("evento humano: aplicado=%v erro=%v", aplicada, err)
	}
	close(liberar)
	if err := <-terminou; err != nil {
		t.Fatal(err)
	}
	if got := perguntasGuardadas(sess); len(got) != 0 {
		t.Fatalf("pergunta antiga foi restaurada: %v", got)
	}
	var entregue, falaHumana bool
	for _, item := range sess.historicoSnapshot() {
		if item.Role == schema.Assistant && strings.Contains(item.Content, perguntaDaRegraDeSolicitacao) {
			entregue = true
		}
		if item.Role == schema.Assistant && strings.Contains(item.Content, "Eu assumo.") {
			falaHumana = true
		}
	}
	if !entregue || !falaHumana {
		t.Fatalf("histórico: pergunta entregue=%v fala humana=%v", entregue, falaHumana)
	}
	svc.Sender = original
	if resposta := fala("sim"); !strings.Contains(resposta, perguntaDaRegraDeSolicitacao) || strings.Contains(resposta, "Solicitação confirmada") {
		t.Fatalf("sim não deveria confirmar a pergunta invalidada: %q", resposta)
	}
}

func TestGuardarPerguntasRespeitaRevisaoEEncerramento(t *testing.T) {
	indice := indiceDaRegraQueConfirma(t)
	turno := ganchos.NovoConjunto(ganchos.Fixos{}, func() *ganchos.Indice { return indice }).Turno()
	turno.AntesDaFerramenta(t.Context(), ganchos.AntesDaFerramenta{
		Agora: time.Date(2026, 11, 5, 1, 30, 0, 0, time.UTC), Ferramenta: "solicitacoes.executar",
		AdministradoraID: "adm-a", CondominioID: "101",
	})
	if got := turno.PerguntasFeitas(); !slices.Equal(got, []string{perguntaDaRegraDeSolicitacao}) {
		t.Fatalf("pergunta não produzida: %v", got)
	}
	for _, caso := range []struct {
		nome   string
		sessao *Sessao
		quer   bool
	}{
		{"revisão igual", &Sessao{revisaoEstado: 1}, true},
		{"revisão alterada", &Sessao{revisaoEstado: 2}, false},
		{"atendimento humano", &Sessao{revisaoEstado: 1, AtendimentoHumano: true}, false},
		{"encerrada", &Sessao{revisaoEstado: 1, Encerrada: true}, false},
	} {
		t.Run(caso.nome, func(t *testing.T) {
			caso.sessao.guardarPerguntasDeRegra(turno, 1)
			if got := len(perguntasGuardadas(caso.sessao)) > 0; got != caso.quer {
				t.Fatalf("pergunta guardada=%v, esperado=%v", got, caso.quer)
			}
		})
	}
}
