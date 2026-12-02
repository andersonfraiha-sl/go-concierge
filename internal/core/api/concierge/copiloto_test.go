package conciergeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"go-concierge/internal/core/administracao/copiloto"
	administracaollm "go-concierge/internal/core/administracao/llm"
	okf "go-concierge/internal/core/catalogo/arquivos"
	admin "go-concierge/internal/harness/configuracao"
)

// copilotoFalso devolve sempre as mesmas operações e guarda o último pedido recebido.
type copilotoFalso struct {
	ops     []copiloto.Operacao
	recebeu administracaollm.PedidoAoCopiloto
	err     error
}

func (f *copilotoFalso) responder(_ context.Context, p administracaollm.PedidoAoCopiloto) (administracaollm.RespostaDoModelo, error) {
	f.recebeu = p
	if f.err != nil {
		return administracaollm.RespostaDoModelo{}, f.err
	}
	return administracaollm.RespostaDoModelo{Mensagem: "Pronto.", Operacoes: f.ops}, nil
}

// servidorDoCopiloto: catálogo real copiado, Vila Verde da adm-exemplo (a do gestor) e
// Solar de outra administradora.
func servidorDoCopiloto(t *testing.T, falso *copilotoFalso) *servidor {
	t.Helper()
	s := servidorDeTeste(t, func(string) {})
	s.admin = admin.NovaEmMemoria()
	for _, a := range []admin.Administradora{{ID: "adm-exemplo", Nome: "Exemplo"}, {ID: "adm-outra", Nome: "Outra"}} {
		if _, err := s.admin.SalvarAdministradora(t.Context(), a); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []admin.Condominio{
		{ID: "vila-verde", Nome: "Vila Verde", Administradora: "adm-exemplo"},
		{ID: "solar", Nome: "Solar", Administradora: "adm-outra"},
	} {
		if _, err := s.admin.SalvarCondominio(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.admin.SalvarOrientacao(t.Context(), admin.Alvo{Condominio: "solar", Dona: "adm-outra"}, admin.Orientacao{Geral: "segredo do Solar"}); err != nil {
		t.Fatal(err)
	}
	if falso != nil {
		s.copiloto = falso.responder
	}
	s.limiteCopiloto = novoLimiteDoCopiloto(time.Now)
	s.implantacao.AdministradoraFixa = "adm-exemplo"
	return s
}

func handlerDoCopiloto(s *servidor) http.Handler {
	return s.rotear(nil)
}

func perguntar(t *testing.T, h http.Handler, ctx copiloto.Contexto) (int, respostaDoCopiloto) {
	t.Helper()
	corpo := corpoJSON(t, map[string]any{"mensagem": "Faça isso", "historico": []any{}, "contexto": ctx})
	w := chamar(t, h, pedido{metodo: "POST", caminho: "/api/copiloto", corpo: texto(corpo)})
	var resp respostaDoCopiloto
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, resp
}

func ligado() *bool { v := true; return &v }

func estadoPara(t *testing.T, h http.Handler) estadoDoCopiloto {
	t.Helper()
	w := chamar(t, h, pedido{metodo: "GET", caminho: "/api/copiloto/estado"})
	var estado estadoDoCopiloto
	if err := json.Unmarshal(w.Body.Bytes(), &estado); err != nil {
		t.Fatalf("%d %s: %v", w.Code, w.Body.String(), err)
	}
	return estado
}

func TestCopilotoIndisponivel(t *testing.T) {
	h := handlerDoCopiloto(servidorDoCopiloto(t, nil))

	estado := estadoPara(t, h)
	if estado.Disponivel {
		t.Fatal("sem provedor o Copiloto não está disponível")
	}
	corpo := corpoJSON(t, map[string]any{"mensagem": "Oi", "contexto": copiloto.Contexto{Tela: copiloto.TelaSkills}})
	w := chamar(t, h, pedido{metodo: "POST", caminho: "/api/copiloto", corpo: texto(corpo)})
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", w.Code)
	}
	var erro map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &erro); err != nil {
		t.Fatal(err)
	}
	exigirErroCom("COPILOTO_INDISPONIVEL", "O Copiloto está fora do ar. O resto do Studio continua funcionando.")(t, erro)
}

func TestCopilotoDisponivel(t *testing.T) {
	h := handlerDoCopiloto(servidorDoCopiloto(t, &copilotoFalso{}))
	estado := estadoPara(t, h)
	if !estado.Disponivel {
		t.Fatal("com provedor o Copiloto está disponível")
	}
}

func TestCopilotoDevolvePropostasDaTela(t *testing.T) {
	falso := &copilotoFalso{ops: []copiloto.Operacao{{
		Tipo: copiloto.Orientar, Skill: "liberacao-visitante", Condominio: "vila-verde", Texto: "Seja breve.",
	}}}
	h := handlerDoCopiloto(servidorDoCopiloto(t, falso))

	status, resp := perguntar(t, h, copiloto.Contexto{Tela: copiloto.TelaCondominio, Condominio: "vila-verde"})
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if resp.Mensagem != "Pronto." || len(resp.Recusas) != 0 || len(resp.Propostas) != 1 {
		t.Fatalf("resposta = %+v", resp)
	}
	p := resp.Propostas[0]
	if p.ID != "0" || p.Resumo != "Orientar Liberação de Visitante em Vila Verde" || p.Operacao.Tipo != copiloto.Orientar {
		t.Fatalf("proposta = %+v", p)
	}
	if !slices.Contains(falso.recebeu.Operacoes, copiloto.Orientar) || slices.Contains(falso.recebeu.Operacoes, copiloto.HabilitarSkill) || slices.Contains(falso.recebeu.Operacoes, copiloto.TrocarFluxo) {
		t.Fatalf("operações mandadas ao modelo = %v", falso.recebeu.Operacoes)
	}
}

func TestCopilotoRecusaOperacoesInvalidas(t *testing.T) {
	casos := []struct {
		nome        string
		tela        copiloto.Contexto
		ops         []copiloto.Operacao
		querMotivos []string
	}{
		{
			nome: "fora da tela e fora do escopo",
			tela: copiloto.Contexto{Tela: copiloto.TelaCondominio, Condominio: "solar"},
			ops: []copiloto.Operacao{
				{Tipo: copiloto.TrocarFluxo, Skill: "liberacao-visitante", Fluxo: &okf.Fluxo{}},
				{Tipo: copiloto.HabilitarSkill, Skill: "encomendas", Condominio: "solar", Habilitado: ligado()},
			},
			querMotivos: []string{"Esta tela não faz isso.", "Esta operação está indisponível."},
		},
		{
			nome:        "a tela aceita mas o fluxo e invalido",
			tela:        copiloto.Contexto{Tela: copiloto.TelaFluxo, Skill: "liberacao-visitante"},
			ops:         []copiloto.Operacao{{Tipo: copiloto.TrocarFluxo, Skill: "liberacao-visitante", Fluxo: &okf.Fluxo{}}},
			querMotivos: []string{"A proposta deixa o fluxo com erro: O fluxo precisa terminar com um Responder."},
		},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			falso := &copilotoFalso{ops: c.ops}
			status, resp := perguntar(t, handlerDoCopiloto(servidorDoCopiloto(t, falso)), c.tela)
			if status != http.StatusOK || len(resp.Propostas) != 0 {
				t.Fatalf("status = %d, resposta = %+v", status, resp)
			}
			motivos := make([]string, len(resp.Recusas))
			for i, r := range resp.Recusas {
				if r.Indice != i {
					t.Fatalf("recusa %d com índice %d", i, r.Indice)
				}
				motivos[i] = r.Motivo
			}
			if !slices.Equal(motivos, c.querMotivos) {
				t.Fatalf("motivos = %q, quer %q", motivos, c.querMotivos)
			}
			if strings.Contains(falso.recebeu.Contexto, "segredo do Solar") {
				t.Fatal("o contexto vazou a orientação de um condomínio de outra administradora")
			}
		})
	}
}

func TestCopilotoSoPropoeParaOItemAberto(t *testing.T) {
	textos := &copiloto.TextosParciais{Resumo: ptr("Novo resumo.")}
	conteudo := "novo"
	casos := []struct {
		nome   string
		tela   copiloto.Contexto
		certa  copiloto.Operacao
		outra  copiloto.Operacao
		motivo string
	}{
		{
			"skill", copiloto.Contexto{Tela: copiloto.TelaSkill, Skill: "liberacao-visitante"},
			copiloto.Operacao{Tipo: copiloto.PreencherTextos, Skill: "liberacao-visitante", Textos: textos},
			copiloto.Operacao{Tipo: copiloto.PreencherTextos, Skill: "encomendas", Textos: textos},
			motivoOutroItem,
		},
		{
			"condominio", copiloto.Contexto{Tela: copiloto.TelaCondominio, Condominio: "vila-verde"},
			copiloto.Operacao{Tipo: copiloto.Orientar, Condominio: "vila-verde", Texto: "oi"},
			copiloto.Operacao{Tipo: copiloto.Orientar, Condominio: "solar", Texto: "oi"},
			"Esse condomínio não está com você.", // Filtrar já prende a ficha ao condomínio aberto
		},
		{
			"arquivo", copiloto.Contexto{Tela: copiloto.TelaAvancado, Agente: "agentes/concierge", Caminho: "knowledge/a.md"},
			copiloto.Operacao{Tipo: copiloto.EditarArquivo, Agente: "agentes/concierge", Caminho: "knowledge/a.md", Conteudo: &conteudo},
			copiloto.Operacao{Tipo: copiloto.EditarArquivo, Agente: "agentes/concierge", Caminho: "knowledge/b.md", Conteudo: &conteudo},
			motivoOutroItem,
		},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			falso := &copilotoFalso{ops: []copiloto.Operacao{c.certa, c.outra}}
			status, resp := perguntar(t, handlerDoCopiloto(servidorDoCopiloto(t, falso)), c.tela)
			if status != http.StatusOK {
				t.Fatalf("status = %d", status)
			}
			if len(resp.Propostas) != 1 || resp.Propostas[0].ID != "0" {
				t.Fatalf("propostas = %+v", resp.Propostas)
			}
			if len(resp.Recusas) != 1 || resp.Recusas[0].Indice != 1 || resp.Recusas[0].Motivo != c.motivo {
				t.Fatalf("recusas = %+v", resp.Recusas)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

func TestCopilotoRecusaFluxoComErro(t *testing.T) {
	s := servidorDoCopiloto(t, nil)
	lido, err := s.cat.LerFluxo(s.caminhoDaSkill("liberacao-visitante"))
	if err != nil {
		t.Fatal(err)
	}
	semConfirmar := lido.Fluxo
	semConfirmar.Blocos = slices.DeleteFunc(slices.Clone(lido.Fluxo.Blocos), func(b okf.Bloco) bool { return b.Tipo == okf.BlocoConfirmar })
	falso := &copilotoFalso{ops: []copiloto.Operacao{
		{Tipo: copiloto.TrocarFluxo, Skill: "liberacao-visitante", Fluxo: &lido.Fluxo},
		{Tipo: copiloto.TrocarFluxo, Skill: "liberacao-visitante", Fluxo: &semConfirmar},
	}}
	s.copiloto = falso.responder

	status, resp := perguntar(t, handlerDoCopiloto(s), copiloto.Contexto{Tela: copiloto.TelaFluxo, Skill: "liberacao-visitante"})
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if len(resp.Propostas) != 1 || resp.Propostas[0].ID != "0" {
		t.Fatalf("propostas = %+v", resp.Propostas)
	}
	quer := "A proposta deixa o fluxo com erro: Coloque um Confirmar antes de gravar no sistema."
	if len(resp.Recusas) != 1 || resp.Recusas[0].Indice != 1 || resp.Recusas[0].Motivo != quer {
		t.Fatalf("recusas = %+v", resp.Recusas)
	}
}

func TestCopilotoMandaContextoDoServidor(t *testing.T) {
	falso := &copilotoFalso{}
	h := handlerDoCopiloto(servidorDoCopiloto(t, falso))

	status, _ := perguntar(t, h, copiloto.Contexto{Tela: copiloto.TelaSkill, Skill: "liberacao-visitante"})
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if !strings.Contains(falso.recebeu.Contexto, "Liberação de Visitante") {
		t.Fatalf("contexto = %q", falso.recebeu.Contexto)
	}
	if falso.recebeu.Mensagem != "Faça isso" {
		t.Fatalf("mensagem = %q", falso.recebeu.Mensagem)
	}
}

func TestCopilotoRecusaMensagemVazia(t *testing.T) {
	h := handlerDoCopiloto(servidorDoCopiloto(t, &copilotoFalso{}))
	historicoLongo := make([]administracaollm.MensagemDoCopiloto, 21)
	for i := range historicoLongo {
		historicoLongo[i] = administracaollm.MensagemDoCopiloto{Papel: "pessoa", Texto: "oi"}
	}
	casos := []struct {
		nome  string
		corpo map[string]any
	}{
		{"mensagem vazia", map[string]any{"mensagem": "  ", "contexto": copiloto.Contexto{Tela: copiloto.TelaSkills}}},
		{"mensagem longa", map[string]any{"mensagem": strings.Repeat("a", 4001), "contexto": copiloto.Contexto{Tela: copiloto.TelaSkills}}},
		{"historico longo", map[string]any{"mensagem": "oi", "historico": historicoLongo, "contexto": copiloto.Contexto{Tela: copiloto.TelaSkills}}},
		{"fala do historico longa", map[string]any{"mensagem": "oi", "historico": []administracaollm.MensagemDoCopiloto{{Papel: "pessoa", Texto: strings.Repeat("a", 4001)}}, "contexto": copiloto.Contexto{Tela: copiloto.TelaSkills}}},
		{"papel desconhecido no historico", map[string]any{"mensagem": "oi", "historico": []administracaollm.MensagemDoCopiloto{{Papel: "sistema", Texto: "x"}}, "contexto": copiloto.Contexto{Tela: copiloto.TelaSkills}}},
		{"tela desconhecida", map[string]any{"mensagem": "oi", "contexto": copiloto.Contexto{Tela: "xyz"}}},
		{"skill sem nome", map[string]any{"mensagem": "oi", "contexto": copiloto.Contexto{Tela: copiloto.TelaSkill}}},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			w := chamar(t, h, pedido{metodo: "POST", caminho: "/api/copiloto", corpo: texto(corpoJSON(t, c.corpo))})
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d %s", w.Code, w.Body.String())
			}
			var erro map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &erro); err != nil {
				t.Fatal(err)
			}
			exigirErro(t, erro, "PEDIDO_INVALIDO")
		})
	}
}

func TestCopilotoDemorou(t *testing.T) {
	falso := &copilotoFalso{err: context.DeadlineExceeded}
	h := handlerDoCopiloto(servidorDoCopiloto(t, falso))
	status, _ := perguntar(t, h, copiloto.Contexto{Tela: copiloto.TelaSkills})
	if status != http.StatusGatewayTimeout {
		t.Fatalf("status = %d", status)
	}
}

func TestCopilotoEnviaContextoDaEmpresa(t *testing.T) {
	falso := &copilotoFalso{}
	s := servidorDoCopiloto(t, falso)
	var registro bytes.Buffer
	s.log = log.New(&registro, "", 0)
	h := handlerDoCopiloto(s)
	corpo := corpoJSON(t, map[string]any{"mensagem": "Resuma", "historico": []any{}, "contexto": copiloto.Contexto{Tela: copiloto.TelaCondominios}})
	w := chamar(t, h, pedido{metodo: "POST", caminho: "/api/copiloto", corpo: texto(corpo)})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(falso.recebeu.Contexto, "Vila Verde") || strings.Contains(falso.recebeu.Contexto, "Solar") {
		t.Fatalf("contexto fora do recorte do gestor: %q", falso.recebeu.Contexto)
	}
	if !slices.Equal(falso.recebeu.Operacoes, copiloto.OperacoesDaTela(copiloto.TelaCondominios)) {
		t.Fatalf("operações = %v", falso.recebeu.Operacoes)
	}
	if strings.Contains(registro.String(), "gestor") || strings.Contains(registro.String(), "construtor") {
		t.Fatalf("log = %s", registro.String())
	}
}

func TestCopilotoRecusaFluxoInvalido(t *testing.T) {
	falso := &copilotoFalso{ops: []copiloto.Operacao{{Tipo: copiloto.TrocarFluxo, Skill: "liberacao-visitante", Fluxo: &okf.Fluxo{}}}}
	h := handlerDoCopiloto(servidorDoCopiloto(t, falso))
	corpo := corpoJSON(t, map[string]any{"mensagem": "Mude o fluxo", "contexto": copiloto.Contexto{Tela: copiloto.TelaFluxo, Skill: "liberacao-visitante"}})
	w := chamar(t, h, pedido{metodo: "POST", caminho: "/api/copiloto", corpo: texto(corpo)})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
	if !slices.Contains(falso.recebeu.Operacoes, copiloto.TrocarFluxo) {
		t.Fatalf("o modelo não recebeu TrocarFluxo: %v", falso.recebeu.Operacoes)
	}
	var resp respostaDoCopiloto
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Propostas) != 0 || len(resp.Recusas) != 1 || resp.Recusas[0].Motivo != "A proposta deixa o fluxo com erro: O fluxo precisa terminar com um Responder." {
		t.Fatalf("resposta = %+v", resp)
	}
}

func TestCopilotoRecusaAdministradoraDeOutro(t *testing.T) {
	falso := &copilotoFalso{}
	h := handlerDoCopiloto(servidorDoCopiloto(t, falso))
	corpo := corpoJSON(t, map[string]any{"mensagem": "Resuma", "contexto": copiloto.Contexto{Tela: copiloto.TelaCondominios}})
	w := chamar(t, h, pedido{metodo: "POST", caminho: "/api/copiloto?administradora=adm-outra", corpo: texto(corpo)})

	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "FORA_DA_IMPLANTACAO") {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
	if falso.recebeu.Contexto != "" {
		t.Fatal("o modelo foi chamado com a administradora de outro")
	}
}

func TestHistoricoNoOrcamento(t *testing.T) {
	fala := func(n int) administracaollm.MensagemDoCopiloto {
		return administracaollm.MensagemDoCopiloto{Papel: "pessoa", Texto: strings.Repeat("a", n)}
	}
	cheias := func(n int) []administracaollm.MensagemDoCopiloto {
		out := make([]administracaollm.MensagemDoCopiloto, n)
		for i := range out {
			out[i] = fala(4000)
		}
		return out
	}
	casos := []struct {
		nome      string
		historico []administracaollm.MensagemDoCopiloto
		querFalas int
	}{
		{"mantem o que cabe", cheias(2), 2},
		{"mantem o teto exato", cheias(5), 5},
		{"tira as mais antigas", append([]administracaollm.MensagemDoCopiloto{fala(1)}, cheias(5)...), 5},
		{"vazio", nil, 0},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			got := historicoNoOrcamento(c.historico)
			if len(got) != c.querFalas {
				t.Fatalf("falas = %d, quer %d", len(got), c.querFalas)
			}
			if len(got) > 0 && &got[len(got)-1] != &c.historico[len(c.historico)-1] {
				t.Fatal("ficou sem a fala mais nova")
			}
		})
	}
}

func TestCopilotoCortaHistoricoAntesDoModelo(t *testing.T) {
	falso := &copilotoFalso{}
	h := handlerDoCopiloto(servidorDoCopiloto(t, falso))
	historico := make([]administracaollm.MensagemDoCopiloto, 6)
	for i := range historico {
		historico[i] = administracaollm.MensagemDoCopiloto{Papel: "pessoa", Texto: strings.Repeat("a", 4000)}
	}
	corpo := corpoJSON(t, map[string]any{"mensagem": "oi", "historico": historico, "contexto": copiloto.Contexto{Tela: copiloto.TelaSkills}})
	if w := chamar(t, h, pedido{metodo: "POST", caminho: "/api/copiloto", corpo: texto(corpo)}); w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if len(falso.recebeu.Historico) != 5 {
		t.Fatalf("o modelo recebeu %d falas, quer 5", len(falso.recebeu.Historico))
	}
}

func TestCopilotoTruncaArquivoDoAvancado(t *testing.T) {
	falso := &copilotoFalso{}
	s := servidorDoCopiloto(t, falso)
	grande := strings.Repeat("x", maxArquivoCopiloto) + "FIM"
	if err := s.cat.SalvarArquivo("agentes/concierge", "knowledge/grande.md", []byte(grande)); err != nil {
		t.Fatal(err)
	}
	if err := s.cat.SalvarArquivo("agentes/concierge", "knowledge/pequeno.md", []byte("curto")); err != nil {
		t.Fatal(err)
	}
	h := handlerDoCopiloto(s)
	casos := []struct {
		nome, caminho    string
		querTem, querSem []string
	}{
		{"corta o arquivo grande", "knowledge/grande.md", []string{"arquivo truncado"}, []string{"FIM"}},
		{"manda o arquivo pequeno inteiro", "knowledge/pequeno.md", []string{"curto"}, []string{"arquivo truncado"}},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			status, _ := perguntar(t, h, copiloto.Contexto{Tela: copiloto.TelaAvancado, Agente: "agentes/concierge", Caminho: c.caminho})
			if status != http.StatusOK {
				t.Fatalf("status = %d", status)
			}
			for _, quer := range c.querTem {
				if !strings.Contains(falso.recebeu.Contexto, quer) {
					t.Fatalf("contexto sem %q", quer)
				}
			}
			for _, nao := range c.querSem {
				if strings.Contains(falso.recebeu.Contexto, nao) {
					t.Fatalf("contexto com %q", nao)
				}
			}
			if n := utf8.RuneCountInString(falso.recebeu.Contexto); n > maxArquivoCopiloto+200 {
				t.Fatalf("contexto com %d caracteres", n)
			}
		})
	}
}

// copilotoPreso segura cada chamada até soltar fechar, para ocupar as vagas.
type copilotoPreso struct {
	entrou chan struct{}
	soltar chan struct{}
}

func (p *copilotoPreso) responder(ctx context.Context, _ administracaollm.PedidoAoCopiloto) (administracaollm.RespostaDoModelo, error) {
	p.entrou <- struct{}{}
	select {
	case <-p.soltar:
	case <-ctx.Done():
		return administracaollm.RespostaDoModelo{}, ctx.Err()
	}
	return administracaollm.RespostaDoModelo{Mensagem: "Pronto."}, nil
}

func pedirAoCopiloto(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	corpo := corpoJSON(t, map[string]any{"mensagem": "oi", "contexto": copiloto.Contexto{Tela: copiloto.TelaSkills}})
	return chamar(t, h, pedido{metodo: "POST", caminho: "/api/copiloto", corpo: texto(corpo)})
}

func TestCopilotoLimitaChamadasSimultaneas(t *testing.T) {
	s := servidorDoCopiloto(t, nil)
	// entrou com folga: a chamada depois de soltar também passa pelo falso
	preso := &copilotoPreso{entrou: make(chan struct{}, chamadasSimultaneasCopiloto+1), soltar: make(chan struct{})}
	s.copiloto = preso.responder
	h := handlerDoCopiloto(s)

	var espera sync.WaitGroup
	for range chamadasSimultaneasCopiloto {
		espera.Go(func() { pedirAoCopiloto(t, h) })
		<-preso.entrou
	}
	w := pedirAoCopiloto(t, h)
	close(preso.soltar)
	espera.Wait()

	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "5" {
		t.Fatalf("status = %d, Retry-After = %q", w.Code, w.Header().Get("Retry-After"))
	}
	var erro map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &erro); err != nil {
		t.Fatal(err)
	}
	exigirErro(t, erro, "COPILOTO_OCUPADO")
	if w := pedirAoCopiloto(t, h); w.Code != http.StatusOK {
		t.Fatalf("vagas liberadas: status = %d", w.Code)
	}
}

func TestCopilotoLimitaChamadasGlobalmente(t *testing.T) {
	s := servidorDoCopiloto(t, &copilotoFalso{})
	agora := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	s.limiteCopiloto = novoLimiteDoCopiloto(func() time.Time { return agora })
	h := handlerDoCopiloto(s)

	for i := range chamadasPorMinutoCopiloto {
		if w := pedirAoCopiloto(t, h); w.Code != http.StatusOK {
			t.Fatalf("chamada %d: status = %d", i+1, w.Code)
		}
	}
	w := pedirAoCopiloto(t, h)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "6" {
		t.Fatalf("11ª chamada: status = %d, Retry-After = %q", w.Code, w.Header().Get("Retry-After"))
	}
	if w := pedirAoCopiloto(t, h); w.Code != http.StatusTooManyRequests {
		t.Fatalf("limite global: status = %d", w.Code)
	}
	agora = agora.Add(6 * time.Second)
	if w := pedirAoCopiloto(t, h); w.Code != http.StatusOK {
		t.Fatalf("depois de 6 s volta uma ficha: status = %d", w.Code)
	}
	if w := pedirAoCopiloto(t, h); w.Code != http.StatusTooManyRequests {
		t.Fatalf("só uma ficha voltou: status = %d", w.Code)
	}
}

func TestLimiteDoCopilotoRecuperaFichasAposEspera(t *testing.T) {
	agora := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	l := novoLimiteDoCopiloto(func() time.Time { return agora })
	for range chamadasPorMinutoCopiloto {
		if _, ok := l.tirarFicha(); !ok {
			t.Fatal("ficha indisponível")
		}
	}
	if _, ok := l.tirarFicha(); ok {
		t.Fatal("limite excedido")
	}
	agora = agora.Add(time.Minute)
	for range chamadasPorMinutoCopiloto {
		if _, ok := l.tirarFicha(); !ok {
			t.Fatal("ficha não recuperada")
		}
	}
}
