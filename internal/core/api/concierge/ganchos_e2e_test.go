package conciergeapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	atendeapi "go-concierge/internal/core/api/atende"
	okf "go-concierge/internal/core/catalogo/arquivos"
	"go-concierge/internal/core/dados"
	pedidospg "go-concierge/internal/core/dados/postgres/pedidos"
	sessoespg "go-concierge/internal/core/dados/postgres/sessoes"
	"go-concierge/internal/entrada"
	"go-concierge/internal/escopo"
	harness "go-concierge/internal/harness/agentes"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/canais"
	admin "go-concierge/internal/harness/configuracao"
	"go-concierge/internal/harness/pedidos"
	"go-concierge/internal/harness/provedores/mcp"
	"go-concierge/internal/recurso"
)

// Regras de exemplo ponta a ponta: as regras de internal/ganchos/testdata/regras/validas
// entram pela API, no servidor inteiro (mux, montarGanchos, Postgres), e o turno do
// concierge as obedece sem reiniciar. Só o LLM, o MCP do Gruvi e o Sender são falsos.

const (
	telefoneCadastrado   = "5519981621916"
	telefoneConfirmar    = "5511999999999"
	telefoneDesconhecido = "5511900000000"
	ferramentaCodigo     = "gruvi.bff.building-operation.get-package-delivery-code-controller-handle"
	ferramentaEmpresa    = "gruvi.bff.building-operation.get-company-by-document-controller-handle"
	ferramentaMotivos    = "gruvi.bff.building-operation.fetch-visit-reasons-controller-handle"
	ferramentaVisita     = "gruvi.bff.building-operation.create-visit-controller-handle"
	ferramentaPacotes    = "gruvi.bff.building-operation.fetch-unit-packages-controller-handle"
	administradoraE2E    = "adm-aurora"
	condominioE2E        = "303"
)

// relogioE2E é o relógio injetado no Servico e no harness; lido por goroutines do turno.
type relogioE2E struct{ nanos atomic.Int64 }

func (r *relogioE2E) Agora() time.Time { return time.Unix(0, r.nanos.Load()).UTC() }

func (r *relogioE2E) Marcar(t *testing.T, rfc3339 string) {
	t.Helper()
	instante, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		t.Fatal(err)
	}
	r.nanos.Store(instante.UnixNano())
}

// gruviFalso é o MCP do Gruvi: o vínculo do telefone cadastrado e uma encomenda na portaria.
type gruviFalso struct {
	mu       sync.Mutex
	chamadas []string
}

func (g *gruviFalso) ValidarToken(context.Context) error { return nil }

func (g *gruviFalso) ExecutarRecurso(ctx context.Context, nome string, args map[string]any) (*recurso.Resultado, error) {
	r, err := g.CallTool(ctx, nome, args)
	return mcp.ConverterResultado(r), err
}

func (g *gruviFalso) CallTool(_ context.Context, nome string, _ map[string]any) (*mcp.CallResult, error) {
	g.mu.Lock()
	g.chamadas = append(g.chamadas, nome)
	g.mu.Unlock()
	return textoMCP(respostasDoGruvi[nome]), nil
}

func (g *gruviFalso) chamou(nome string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Contains(g.chamadas, nome)
}

var respostasDoGruvi = map[string]string{
	ferramentaEmpresa: `{"data":{"condominium":{"id":"gruvi-303"},"units":[{"id":"unit-109","id_fastpass":"109","label":"A - 101","unit":"A - 101",` +
		`"resident":{"name":"Vanderlei Martins","mobile_number":"` + telefoneCadastrado + `"}},{"id":"unit-110","id_fastpass":"110","label":"B - 202","unit":"B - 202",` +
		`"resident":{"name":"Ana Martins","mobile_number":"` + telefoneConfirmar + `"}}]}}`,
	ferramentaPacotes: `{"data":[{"id":42,"description":"Encomenda teste"}]}`,
	ferramentaMotivos: `{"data":[{"id":5,"reason":"Visita familiar","type_provider":"GUEST"}]}`,
	ferramentaVisita:  `{"data":{"visit":{"clearance_status":"AUTHORIZED"}}}`,
	ferramentaCodigo:  `{"data":{"delivery_code":"4831"}}`,
}

func textoMCP(texto string) *mcp.CallResult {
	if texto == "" {
		texto = "{}"
	}
	return &mcp.CallResult{Content: []mcp.Content{{Type: "text", Text: texto}}}
}

// comToolsDoGruvi soma ao catálogo as tools MCP do Gruvi que o caso do código de retirada usa.
func comToolsDoGruvi(cat *okf.Catalogo) {
	original := cat.Recursos
	cat.Recursos = func() []okf.Recurso {
		out := original()
		for _, nome := range []string{ferramentaEmpresa, ferramentaPacotes, ferramentaCodigo, ferramentaMotivos, ferramentaVisita} {
			out = append(out, okf.Recurso{Name: nome, Kind: okf.KindAPI, Visibility: "public", Write: nome == ferramentaVisita, Origem: okf.OrigemMCP, Params: []okf.ParamMeta{
				{Name: "companyId", Type: "string", Required: true},
				{Name: "filter_mobile_number", Type: "string", Required: nome == ferramentaEmpresa},
			}})
		}
		return out
	}
}

type ambienteE2E struct {
	ambienteGanchos
	svc *atende.Servico
	// svcSemVinculo atende qualquer telefone, sem identidade comprovada
	svcSemVinculo *atende.Servico
	gruvi         *gruviFalso
	relogio       *relogioE2E
	canal         uuid.UUID
	regras        map[string]regraVisao // pelo nome do arquivo
}

type canaisE2E struct{ canal canais.Canal }

type pedidosE2E struct {
	pedidos.Store
	reservas *dados.PedidosPostgres
	canal    uuid.UUID
}

func (p pedidosE2E) ReservarEntrega(ctx context.Context, c escopo.Contato, protocolo, chave string) (bool, error) {
	return p.reservas.ReservarEntrega(ctx, administradoraE2E, p.canal, c, protocolo, chave)
}

type senderE2E struct {
	mu        sync.Mutex
	conteudos map[string][]entrada.ConteudoSaida
}

func (s *senderE2E) Enviar(context.Context, entrada.Destino, string) error { return nil }

func (s *senderE2E) EnviarConteudo(_ context.Context, destino entrada.Destino, _ string, conteudo entrada.ConteudoSaida) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conteudos[destino.Protocolo] = append(s.conteudos[destino.Protocolo], conteudo)
	return nil
}

func (s *senderE2E) enviados(protocolo string) []entrada.ConteudoSaida {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.conteudos[protocolo])
}

func (c canaisE2E) PorID(_ context.Context, empresa string, id uuid.UUID) (canais.Canal, error) {
	if empresa != c.canal.CompanyID || id != c.canal.ID {
		return canais.Canal{}, canais.ErrDesconhecido
	}
	return c.canal, nil
}

func (c canaisE2E) Casos(context.Context, canais.Canal) ([]canais.Caso, error) {
	return []canais.Caso{
		{ID: "liberacao_visitante", Habilitado: true, Padrao: true},
		{ID: "codigo_retirada", Habilitado: true, Padrao: true},
		{ID: "encomendas", Habilitado: true, Padrao: true},
		{ID: "listar_unidade", Habilitado: true, Padrao: true},
	}, nil
}

// novoAmbienteE2E sobe o servidor inteiro com o Postgres de verdade e o turno do concierge
// ligado ao mesmo Conjunto, às mesmas regras e ao mesmo banco da API.
func novoAmbienteE2E(t *testing.T) *ambienteE2E {
	t.Helper()
	amb := novoAmbienteGanchos(t, "", segredoGanchos)
	semearAdministradoraE2E(t, amb.repo)
	if _, err := abrirCatalogo(amb.s.cat.Root, amb.banco); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"liberacao_visitante", "codigo_retirada", "encomendas", "listar_unidade"} {
		if _, err := amb.banco.Pool.Exec(t.Context(), `INSERT INTO company_use_cases(id,company_id,use_case_id,enabled,default_available,updated_at) VALUES($1,$2,$3,true,true,now())`, uuid.New(), administradoraE2E, id); err != nil {
			t.Fatal(err)
		}
	}
	conjunto, auditor, err := montarGanchosParaTeste(t, amb.s)
	if err != nil {
		t.Fatal(err)
	}
	relogio, gruviMCP := &relogioE2E{}, &gruviFalso{}
	canalID := uuid.New()
	if _, err := amb.banco.Pool.Exec(t.Context(), `INSERT INTO channels(id,company_id,channel_type,provider,endpoint_identifier,feature_mode,enabled,root_agent,updated_at) VALUES($1,$2,'WEB','test',$3,'INHERIT',true,'agentes/concierge',now())`, canalID, administradoraE2E, canalID.String()); err != nil {
		t.Fatal(err)
	}
	canal := canais.Canal{ID: canalID, CompanyID: administradoraE2E, Agente: "agentes/concierge", Habilitado: true, Modo: "INHERIT"}
	canal.Integracoes.GruviCompanyID = "123"
	canal.Integracoes.GruviCondominiumID = "gruvi-303"
	canal.Integracoes.NexusAccountID = "cond-001"
	cat := amb.s.cat
	comToolsDoGruvi(cat)
	servico := func(telefoneB2C string) *atende.Servico {
		sender := &senderE2E{conteudos: map[string][]entrada.ConteudoSaida{}}
		return &atende.Servico{
			Cat: cat, Agente: "agentes/concierge", Mapeamento: mapeamentoParaPedido{amb.repo}, Canais: canaisE2E{canal}, Sender: &atende.Outbox{Emulado: sender},
			Sessoes:     atende.NewSessoes(sessoespg.NovoSessaoPostgres(amb.banco)),
			Pedidos:     pedidosE2E{Store: pedidospg.NovoPostgres(amb.banco), reservas: dados.NovosPedidosPostgres(amb.banco), canal: canalID},
			TelefoneB2C: telefoneB2C,
			Config:      harness.Config{Mock: true, Env: func(string) string { return "" }, MCP: gruviMCP, Ganchos: conjunto, Agora: relogio.Agora},
			Ganchos:     conjunto, Auditoria: auditor, Agora: relogio.Agora,
			ExtratorPedidos: extratorVisitanteE2E{},
		}
	}
	// o token B2C só atende o telefone dele: o contato sem vínculo entra pelo serviço sem token
	amb.s.atende = servico(telefoneCadastrado)
	usuarios := usuariosTeste()
	usuarios["gestor-aurora"] = naAdministradora("gestor_administradora", administradoraE2E)
	amb.s.acessos = acessosFake{atribuicoes: usuarios, mapeamento: amb.repo}
	amb.handler = amb.s.rotear(nil)
	return &ambienteE2E{ambienteGanchos: amb, svc: amb.s.atende, svcSemVinculo: servico(""), gruvi: gruviMCP, relogio: relogio, canal: canalID, regras: map[string]regraVisao{}}
}

func semearAdministradoraE2E(t *testing.T, repo *admin.EmMemoria) {
	t.Helper()
	if _, err := repo.SalvarAdministradora(t.Context(), admin.Administradora{ID: administradoraE2E, Nome: "Aurora"}); err != nil {
		t.Fatal(err)
	}
	flores := admin.Condominio{ID: condominioE2E, Nome: "Flores", Administradora: administradoraE2E, Account: "cond-001", CompanyID: "123", Tenant: "tenant-x"}
	if _, err := repo.SalvarCondominio(t.Context(), flores); err != nil {
		t.Fatal(err)
	}
}

type extratorVisitanteE2E struct{}

func (extratorVisitanteE2E) Extrair(ctx context.Context, entrada pedidos.Entrada) (pedidos.Extracao, error) {
	if strings.Contains(entrada.Mensagem, "liberar Ana Souza") {
		return pedidos.Extracao{Pedidos: []pedidos.PedidoExtraido{{Caso: "liberacao_visitante", Valores: map[string]any{
			"visitante_nome": "Ana Souza", "visitante_telefone": "5511999999999", "data_visita": "2026-11-03", "categoria_motivo": "GUEST",
		}}}}, nil
	}
	return (pedidos.Regras{}).Extrair(ctx, entrada)
}

func arquivoDeRegra(t *testing.T, nome string) string {
	t.Helper()
	corpo, err := os.ReadFile(filepath.Join("testdata", "ganchos", nome))
	if err != nil {
		t.Fatal(err)
	}
	return string(corpo)
}

// gravar cria a regra pela API e guarda a visão devolvida.
func (a *ambienteE2E) gravar(t *testing.T, arquivo string) regraVisao {
	t.Helper()
	regra := a.criar(t, arquivoDeRegra(t, arquivo))
	a.regras[arquivo] = regra
	return regra
}

// falar manda uma mensagem do morador no protocolo e devolve a resposta enviada.
func (a *ambienteE2E) falar(t *testing.T, protocolo, telefone, texto string) string {
	t.Helper()
	msg := mensagemDoMoradorE2E(t, protocolo, telefone, texto, fmt.Sprintf("evt-%s-%d", protocolo, time.Now().UnixNano()))
	msg.CompanyID, msg.ChannelID = administradoraE2E, a.canal
	svc := a.svc
	if telefone == telefoneDesconhecido {
		svc = a.svcSemVinculo
	}
	sess, err := svc.Processar(t.Context(), msg)
	if err != nil {
		t.Fatalf("%q: %v", texto, err)
	}
	svc.Aguardar()
	itens := svc.Sender.(*atende.Outbox).Itens(sess.ID)
	if len(itens) == 0 {
		t.Fatalf("%q: nada enviado ao morador", texto)
	}
	if itens[len(itens)-1].Tipo == "texto" {
		conteudos := svc.Sender.(*atende.Outbox).Emulado.(*senderE2E).enviados(protocolo)
		if len(conteudos) == 0 {
			t.Fatalf("%q: conteúdo não registrado", texto)
		}
		return conteudos[len(conteudos)-1].Texto
	}
	return itens[len(itens)-1].Texto
}

func mensagemDoMoradorE2E(t *testing.T, protocolo, telefone, texto, id string) entrada.Mensagem {
	t.Helper()
	corpo, err := json.Marshal(map[string]any{
		"event": "com.echo.atende.user.protocol.created", "id": id, "tenant": "tenant-x",
		"data": map[string]any{
			"protocol": map[string]any{"number": protocolo},
			"contact":  map[string]any{"phone": telefone, "name": "Morador"},
			"channel":  map[string]any{"type": "whatsapp", "wabaId": "waba-1", "displayNumber": "551940402710"},
			"message":  map[string]any{"id": "msg-" + id, "type": "text", "content": texto},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ev, err := atendeapi.Parse(corpo)
	if err != nil {
		t.Fatal(err)
	}
	msg := ev.Normalizar()
	msg.Tenant, msg.CompanyID = "tenant-x", "123"
	msg.Origem = entrada.Origem{Conector: "atende-emulado", Meio: "whatsapp", ConexaoID: "console"}
	msg.Destino = entrada.Destino{Conector: "atende-emulado", Meio: "whatsapp", ConexaoID: "console", Protocolo: msg.ConversaID, Telefone: msg.Contato.Phone, Canal: msg.Canal}
	return msg
}

// linhasDoHistorico lê o histórico pela API, como o usuário, num intervalo fixo.
func (a *ambienteE2E) linhasDoHistorico(t *testing.T, usuario string) []linhaDoHistorico {
	t.Helper()
	status, pagina := a.historico(t, usuario, "desde=2026-11-01T00:00:00Z&ate=2027-01-01T00:00:00Z")
	if status != http.StatusOK {
		t.Fatalf("histórico de %s = %d", usuario, status)
	}
	return pagina.Linhas
}

func linhasDaRegra(linhas []linhaDoHistorico, regra regraVisao) []linhaDoHistorico {
	return slices.DeleteFunc(slices.Clone(linhas), func(l linhaDoHistorico) bool { return l.RegraID != regra.ID })
}

// quer confere que o texto traz o trecho.
func quer(t *testing.T, contexto, texto, trecho string) {
	t.Helper()
	if !strings.Contains(texto, trecho) {
		t.Fatalf("%s: %q não traz %q", contexto, texto, trecho)
	}
}

func fixarDatasDosPedidos(t *testing.T) {
	t.Helper()
	original := pedidos.Agora
	pedidos.Agora = func() time.Time { return time.Date(2026, 11, 3, 12, 0, 0, 0, time.Local) }
	t.Cleanup(func() { pedidos.Agora = original })
}

func TestE2EGanchosRegrasDeExemplo(t *testing.T) {
	fixarDatasDosPedidos(t)
	amb := novoAmbienteE2E(t)
	bloqueio := amb.gravar(t, "visitante-so-ate-22h.json")
	codigo := amb.gravar(t, "codigo-de-retirada-so-cadastrado.json")
	confirmar := amb.gravar(t, "confirmar-visitante-fora-do-horario.json")

	t.Run("visita às 22h30 é bloqueada antes da escrita", func(t *testing.T) {
		amb.relogio.Marcar(t, "2026-11-04T01:30:00Z")
		quer(t, "confirmação da visita", amb.falar(t, "prot-visita-bloqueada", telefoneCadastrado, "quero liberar Ana Souza hoje"), "Confirma a liberação")
		texto := amb.falar(t, "prot-visita-bloqueada", telefoneCadastrado, "sim")
		quer(t, "visita 22h30", texto, "Liberações por aqui só das 6h às 22h")
		if amb.gruvi.chamou(ferramentaVisita) {
			t.Fatal("a ferramenta de escrita não devia ser chamada")
		}
	})

	t.Run("código de retirada para contato não cadastrado é bloqueado sem chamar o MCP", func(t *testing.T) {
		texto := amb.falar(t, "prot-codigo", telefoneDesconhecido, "qual o código de retirada da minha encomenda?")
		if strings.Contains(texto, "De qual unidade?") {
			texto = amb.falar(t, "prot-codigo", telefoneDesconhecido, "1")
		}
		quer(t, "código de retirada", texto, "Só passo o código de retirada para telefone cadastrado")
		if amb.gruvi.chamou(ferramentaCodigo) {
			t.Fatal("o MCP do Gruvi foi chamado para o código de retirada")
		}
		for _, conteudo := range amb.svcSemVinculo.Sender.(*atende.Outbox).Emulado.(*senderE2E).enviados("prot-codigo") {
			if conteudo.Tipo == "imagem" || conteudo.QR != "" {
				t.Fatalf("QR enviado para contato não cadastrado: %+v", conteudo)
			}
		}
	})

	t.Run("regra de transbordo é recusada com 422", func(t *testing.T) {
		w := amb.pedir(t, "admin", http.MethodPost, "/api/ganchos/regras", arquivoInvalida(t, "AJUSTE_NAO_PERMITIDO__aviso-no-transbordo.json"))
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, quer 422: %s", w.Code, w.Body)
		}
	})

	t.Run("desativar o bloqueio permite confirmação da regra", func(t *testing.T) {
		desativar(t, amb, bloqueio)
		amb.relogio.Marcar(t, "2026-11-04T01:30:00Z")
		amb.svc.TelefoneB2C = telefoneConfirmar
		fala := func(texto string) string { return amb.falar(t, "prot-confirmar", telefoneConfirmar, texto) }
		quer(t, "visita liberada", fala("quero liberar Ana Souza hoje"), "Confirma a liberação")
		contato, err := escopo.NovoContato(administradoraE2E, nil, telefoneConfirmar)
		if err != nil {
			t.Fatal(err)
		}
		carteira, err := amb.svc.Pedidos.Ler(t.Context(), contato)
		if err != nil {
			t.Fatal(err)
		}
		if len(carteira.Pedidos) != 1 || carteira.Pedidos[0].Confirmacao == nil || carteira.Pedidos[0].Confirmacao.Entregue == nil || !*carteira.Pedidos[0].Confirmacao.Entregue {
			t.Fatal("a confirmação enviada não foi marcada como entregue no pedido persistido")
		}
		pergunta := fala("sim")
		quer(t, "pergunta da regra", pergunta, "Já é tarde, quer mesmo liberar a visita?")
		if amb.gruvi.chamou(ferramentaVisita) {
			t.Fatal("a escrita não pode ocorrer antes da confirmação da regra")
		}
	})

	t.Run("responder sim à pergunta da regra deixa a escrita passar", func(t *testing.T) {
		texto := amb.falar(t, "prot-confirmar", telefoneConfirmar, "sim")
		quer(t, "sim", texto, "Prontinho")
		if !amb.gruvi.chamou(ferramentaVisita) {
			t.Fatal("a ferramenta de escrita deveria ter sido chamada")
		}
	})

	t.Run("histórico traz a regra, a versão, a administradora e a hora de cada decisão", func(t *testing.T) {
		linhas := amb.linhasDoHistorico(t, "gestor-aurora")
		for nome, regra := range map[string]regraVisao{"código": codigo, "confirmar": confirmar} {
			achadas := linhasDaRegra(linhas, regra)
			if len(achadas) == 0 {
				t.Fatalf("%s: sem linha no histórico: %+v", nome, linhas)
			}
			l := achadas[0]
			if l.RegraVersao != regra.Versao || l.AdministradoraID != administradoraE2E || l.CondominioID != "" || l.CriadoEm.IsZero() {
				t.Errorf("%s: linha %+v, quer versão %d e administradora %s", nome, l, regra.Versao, administradoraE2E)
			}
		}
	})

	t.Run("histórico traz uma linha por prévia que cancelou o pedido", func(t *testing.T) {
		linhas := amb.linhasDoHistorico(t, "gestor-aurora")
		for nome, regra := range map[string]regraVisao{"visitante": bloqueio} {
			achadas := linhasDaRegra(linhas, regra)
			if len(achadas) != 1 {
				t.Fatalf("%s: %d linhas, quer 1 (só a prévia que cancelou): %+v", nome, len(achadas), achadas)
			}
			l := achadas[0]
			if l.Decisao != "bloquear" || l.RegraVersao != regra.Versao || l.AdministradoraID != administradoraE2E || l.CondominioID != "" || l.CriadoEm.IsZero() {
				t.Errorf("%s: linha %+v, quer bloquear na versão %d e administradora %s", nome, l, regra.Versao, administradoraE2E)
			}
		}
		if n := len(linhasDaRegra(linhas, confirmar)); n != 1 {
			t.Errorf("confirmar: %d linhas, quer 1 (a pergunta que foi ao morador)", n)
		}
	})

	t.Run("gestor de outra administradora não vê as linhas", func(t *testing.T) {
		if linhas := amb.linhasDoHistorico(t, "gestor-b"); len(linhas) != 0 {
			t.Fatalf("gestor de B viu %d linhas de A", len(linhas))
		}
	})

	t.Run("gestor da administradora recebe 403 nas rotas de edição", func(t *testing.T) {
		alterar := arquivoDeRegra(t, "visitante-so-ate-22h.json")
		for _, rota := range []struct{ metodo, url string }{
			{http.MethodPost, "/api/ganchos/regras"},
			{http.MethodPut, "/api/ganchos/regras/" + bloqueio.ID},
		} {
			if w := amb.pedir(t, "gestor-aurora", rota.metodo, rota.url, alterar); w.Code != http.StatusForbidden {
				t.Errorf("%s %s = %d, quer 403", rota.metodo, rota.url, w.Code)
			}
		}
	})
}

func arquivoInvalida(t *testing.T, nome string) string {
	t.Helper()
	corpo, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "internal", "harness", "ganchos", "testdata", "regras", "invalidas", nome))
	if err != nil {
		t.Fatal(err)
	}
	return string(corpo)
}

// desativar reenvia a regra da API com ativa=false na versão que ela tem.
func desativar(t *testing.T, amb *ambienteE2E, regra regraVisao) {
	t.Helper()
	var definicao map[string]any
	if err := json.Unmarshal(regra.Definicao, &definicao); err != nil {
		t.Fatal(err)
	}
	definicao["ativa"], definicao["versao"] = false, regra.Versao
	corpo, err := json.Marshal(definicao)
	if err != nil {
		t.Fatal(err)
	}
	if w := amb.alterar(t, regra.ID, string(corpo)); w.Code != http.StatusOK {
		t.Fatalf("desativar = %d %s", w.Code, w.Body)
	}
}
