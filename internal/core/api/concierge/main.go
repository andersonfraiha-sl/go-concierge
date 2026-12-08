package conciergeapi

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"go-concierge/internal/acesso"
	"go-concierge/internal/core/administracao/camadas"
	"go-concierge/internal/core/administracao/catalogonexus"
	administracaollm "go-concierge/internal/core/administracao/llm"
	"go-concierge/internal/core/administracao/regras"
	"go-concierge/internal/core/banco"
	"go-concierge/internal/core/catalogo"
	okf "go-concierge/internal/core/catalogo/arquivos"
	canaiscore "go-concierge/internal/core/clientes/canais"
	"go-concierge/internal/core/clientes/gruvi"
	"go-concierge/internal/core/dados"
	acessopg "go-concierge/internal/core/dados/postgres/acesso"
	adminpg "go-concierge/internal/core/dados/postgres/admin"
	auditoriapg "go-concierge/internal/core/dados/postgres/auditoria"
	canaispg "go-concierge/internal/core/dados/postgres/canais"
	memoriapg "go-concierge/internal/core/dados/postgres/memoria"
	pedidospg "go-concierge/internal/core/dados/postgres/pedidos"
	sessoespg "go-concierge/internal/core/dados/postgres/sessoes"
	"go-concierge/internal/env"
	"go-concierge/internal/escopo"
	"go-concierge/internal/falha"
	harness "go-concierge/internal/harness/agentes"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/canais"
	catalogoruntime "go-concierge/internal/harness/catalogo"
	admin "go-concierge/internal/harness/configuracao"
	"go-concierge/internal/harness/ganchos"
	"go-concierge/internal/harness/ganchos/auditoria"
	"go-concierge/internal/harness/ganchos/fixos"
	"go-concierge/internal/harness/ganchos/pii"
	"go-concierge/internal/harness/memoria"
	"go-concierge/internal/harness/provedores/llm"
	"go-concierge/internal/harness/provedores/mcp"
	"go-concierge/internal/harness/provedores/nexus"
	"go-concierge/internal/identidade"
)

type servidor struct {
	consultas        *dados.ConsultasHTTP
	conteudoExecucao dados.LeitorConfiguracao
	catalogoExecucao interface {
		Listar(context.Context) ([]catalogo.Arquivo, error)
	}
	cat                *okf.Catalogo
	catalogoStudio     *repositorioCatalogo
	account            string
	nexus              string // origem dos recursos: url do Nexus, "instantâneo" ou "nenhuma"
	catalogoNexusStore *okf.CatalogoNexusStore
	catalogoNexusMCP   *catalogonexus.Service
	log                *log.Logger
	// prazoDoCatalogo é o teto de parede do trabalho do catálogo por pedido (comPrazo); o
	// main põe prazoCatalogo, e zero (os testes de handler) deixa só o contexto do pedido.
	prazoDoCatalogo time.Duration

	// canal ATENDE (webhook + emulador no Console)
	atende         *atende.Servico
	entradaHarness *atende.ClienteEntrada
	entradaDados   interface {
		VerificarWebhook(context.Context, canais.Identidade, []byte, string) (canais.Canal, error)
	}
	canaisMetadados interface {
		ListarMetadados(context.Context, string) ([]canais.Resumo, error)
	}
	outbox              *atende.Outbox
	midias              *midias
	gruvi               *gruvi.Client
	gruviOK             bool
	gruviBFF            string
	gruviCompany        string
	webhookToken        string
	atendeAPISecret     string
	replyURL            string
	replyEmulada        bool
	atendeBaseURL       string
	atendeAPIKey        string
	atendeTenant        string
	atendeTelefoneCanal string
	telefoneMockB2C     string // só com AMBIENTE=dev: todo evento real vira este telefone (vazio = desligado)
	provedor            string
	memorias            memoria.Store
	admin               admin.Repositorio
	implantacao         escopo.Implantacao // ADMINISTRADORA_ID: o processo atende só essa (vazia = todas)
	banco               banco.Banco
	regras              dados.RegrasAdministrativas
	segredoExportacao   []byte                    // GANCHOS_SEGREDO_EXPORTACAO; vazio só em dev, e aí exportar e importar recusam
	chaveDeIntegracao   []byte                    // INTEGRACAO_CHAVE; vazia: a rota de integração não é registrada
	copiloto            administracaollm.Copiloto // nil: sem provedor, o painel mostra "Indisponível"
	limiteCopiloto      *limiteDoCopiloto
	turnos              sync.WaitGroup // turnos do webhook em segundo plano; o desligamento espera
	regrasAquecidas     func() bool    // readyz: o cache de regras dos ganchos já carregou
	dadosProntos        func() bool

	// acesso: quem é (autenticador) e o que pode (acessos); registro é o log JSON por requisição
	autenticador Autenticador
	autoridade   *identidade.Autoridade
	acessos      carregadorAcesso
	registro     *slog.Logger
	authMode     string // AUTH_MODE normalizado: o usuário semeado de dev só vale com "dev"
}

const (
	timeoutBoot    = 30 * time.Second
	timeoutHealthz = time.Second
)

var (
	errUnauthorized  = errors.New("não autorizado")
	errNaoEncontrado = errors.New("protocolo não encontrado")
	errTelefone      = errors.New("informe phone")
)

func Executar() {
	if len(os.Args) > 1 && os.Args[1] == subcomandoImportarJSON {
		os.Exit(importarJSON(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == subcomandoImportarCatalogo {
		os.Exit(importarCatalogo(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == subcomandoSaude {
		os.Exit(saude(os.Args[2:], os.Stderr))
	}
	root := flag.String("root", "seeds/catalogo", "semente do catálogo (agentes/, nexus/) para banco vazio")
	addr := flag.String("addr", "127.0.0.1:8090", "endereço HTTP")
	abrir := flag.Bool("open", false, "abre o navegador")
	dotenv := flag.String("env", ".env", "arquivo NOME=valor (LLM_MODE e chaves, NEXUS_*, DEFAULT_ACCOUNT_ID, GRUVI_*, ATENDE_*)")
	migrar := flag.Bool("migrar", false, "aplica as migrations no boot (padrão: ligado com AMBIENTE vazio ou dev, lido também do -env)")
	flag.Parse()
	env.Carregar(*dotenv)
	registro := novoRegistro(os.Stderr)
	slog.SetDefault(registro) // o log.Printf legado passa a sair pelo mesmo handler JSON
	cfg := normalizarConfig(Config{Ambiente: os.Getenv("AMBIENTE"), AuthMode: os.Getenv("AUTH_MODE"), AtendeSecret: os.Getenv("ATENDE_API_SECRET"),
		SegredoExportacao: os.Getenv("GANCHOS_SEGREDO_EXPORTACAO"),
		IntegracaoChave:   strings.TrimSpace(os.Getenv("INTEGRACAO_CHAVE")), AdminInicial: os.Getenv("ACESSO_ADMIN_INICIAL")})
	if err := validarConfig(cfg); err != nil {
		log.Fatal(err)
	}
	deveMigrar := migrarPorPadrao(cfg.Ambiente)
	if flagInformada("migrar") {
		deveMigrar = *migrar
	}

	db, err := abrirBanco(os.Getenv("DATABASE_URL"), deveMigrar)
	if err != nil {
		log.Fatal(err)
	}
	if err := garantirAdminDev(context.Background(), cfg.Ambiente, cfg.AuthMode, acessopg.NovoPostgres(db.Ent).Atribuir); err != nil {
		log.Fatal(err)
	}

	cat, err := abrirCatalogo(*root, db)
	if err != nil {
		log.Fatal(err)
	}
	if err := semearBootstrapDevAtende(context.Background(), cfg.Ambiente, strings.EqualFold(strings.TrimSpace(os.Getenv("BOOTSTRAP_DEV_ATENDE")), "true"), db, configBootstrapDev{
		CompanyID: os.Getenv("NEXUS_COMPANY_ID"), Tenant: os.Getenv("ATENDE_TENANT_ID"),
		Telefone: os.Getenv("ATENDE_TENANT_TELEFONE"), Agente: os.Getenv("ATENDE_AGENTE"),
		APIBaseURL: os.Getenv("ATENDE_API_BASE_URL"), APIKey: os.Getenv("ATENDE_API_KEY"),
		WebhookSecret: os.Getenv("ATENDE_API_SECRET"), GruviCompany: os.Getenv("GRUVI_COMPANY_ID"),
		NexusAccount: os.Getenv("DEFAULT_ACCOUNT_ID"),
	}); err != nil {
		log.Fatal(err)
	}
	account := env.Ou("DEFAULT_ACCOUNT_ID", "cond-001")
	catalogoNexusStore, err := okf.NewCatalogoNexusStorePostgres(account, catalogo.NovoPostgres(db.Ent))
	if err != nil {
		log.Fatal(err)
	}
	if err := migrarCatalogoNexusLegado(*root, account, catalogo.NovoPostgres(db.Ent)); err != nil {
		log.Fatal(err)
	}
	var catalogoNexusMCP *catalogonexus.Service
	if token := strings.TrimSpace(os.Getenv("LLM_LUNA_GATEWAY_TOKEN")); token != "" {
		endpoint := env.Ou("CATALOGO_NEXUS_MCP_URL", catalogonexus.DefaultURL)
		caller, err := catalogonexus.NewMCPCaller(endpoint, token)
		if err != nil {
			log.Fatal(err)
		}
		catalogoNexusMCP = catalogonexus.New(caller)
	}
	cli := nexus.New(os.Getenv("NEXUS_BASE_URL"), os.Getenv("NEXUS_TOKEN"))
	// Recursos: o catálogo MCP (tools/list) tem precedência; depois o Nexus ao vivo ou o
	// instantâneo nexus/<account>.yaml. Sem nenhum, o catálogo não confere declarações.
	mcpCli, mcpModo, err := mcp.FromEnv(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	nexusAoVivo := nexus.FonteAoVivo(cli, account)
	fonteMCP := mcp.Fonte(mcpCli, time.Minute, log.Printf)
	fonteDoRetrato := func(c *okf.Catalogo) func() []okf.Recurso {
		fonteNexus := fonteNexusDoRetrato(c, account, nexusAoVivo)
		return mcp.Combinar(fonteMCP, fonteNexus)
	}
	prepararRecursos := func(c *okf.Catalogo) func() func() []okf.Recurso {
		return prepararRecursosDoRetrato(c, account, fonteMCP, nexusAoVivo)
	}
	cat.Recursos = fonteDoRetrato(cat)
	temFixture := cat.TemInstantaneoDaConta(account)
	s := &servidor{cat: cat, account: account, nexus: "nenhuma", catalogoNexusStore: catalogoNexusStore, catalogoNexusMCP: catalogoNexusMCP, log: log.Default(), banco: db,
		prazoDoCatalogo:   prazoCatalogo,
		implantacao:       escopo.Implantacao{AdministradoraFixa: strings.TrimSpace(os.Getenv("NEXUS_COMPANY_ID"))},
		autenticador:      novoAutenticador(cfg.AuthMode, os.Getenv("AUTH_DEV_USUARIO")),
		authMode:          cfg.AuthMode,
		acessos:           acessopg.NovoPostgres(db.Ent),
		registro:          registro,
		regras:            regras.NovoPostgres(db.Ent),
		segredoExportacao: []byte(cfg.SegredoExportacao),
		chaveDeIntegracao: []byte(cfg.IntegracaoChave),
	}
	var origens []string
	if mcpCli != nil {
		origens = append(origens, "MCP "+mcpCli.URL+" ("+mcpModo+")")
	}
	switch {
	case cli.BaseURL != "":
		origens = append(origens, cli.BaseURL)
	case temFixture:
		origens = append(origens, "instantâneo nexus/"+account+".yaml")
	}
	if len(origens) > 0 {
		s.nexus = strings.Join(origens, " + ")
	}
	// canal ATENDE: identidade pelo Gruvi, concierge pelo harness, resposta pela caixa de saída
	var tokenGruvi gruvi.TokenProvider
	if mcpCli != nil && mcpModo == "b2c" {
		tokenGruvi = mcpCli.Token
	}
	s.gruvi = gruvi.New(os.Getenv("GRUVI_BFF_URL"), os.Getenv("GRUVI_COMPANY_ID"), os.Getenv("MCP_B2C_MOBILE"), tokenGruvi)
	s.gruviOK, s.gruviBFF, s.gruviCompany = s.gruvi.Configurado(), s.gruvi.BFFURL, s.gruvi.CompanyID
	s.webhookToken = os.Getenv("ATENDE_WEBHOOK_TOKEN")
	s.atendeAPISecret = os.Getenv("ATENDE_API_SECRET")
	s.replyURL = strings.TrimSpace(os.Getenv("CONSOLE_REPLY_URL"))
	s.atendeBaseURL = os.Getenv("ATENDE_API_BASE_URL")
	s.atendeAPIKey = os.Getenv("ATENDE_API_KEY")
	s.atendeTenant = os.Getenv("ATENDE_TENANT_ID")
	s.atendeTelefoneCanal = os.Getenv("ATENDE_TENANT_TELEFONE")
	s.outbox = &atende.Outbox{}
	s.midias = novasMidias(os.Getenv("MIDIA_PUBLIC_BASE_URL"))
	transferidores := atende.TransferidoresPorConector{Emulado: &atende.TransferidorEmulado{Outbox: s.outbox}}
	s.replyEmulada = s.replyURL != ""
	if s.replyEmulada {
		s.outbox.Emulado = &canaiscore.HTTPSender{URL: s.replyURL, Token: os.Getenv("ATENDE_REPLY_TOKEN")}
	}
	canaisPG := canaispg.NovoPostgres(db.Pool)
	sessoesPG := sessoespg.NovoSessaoPostgres(db)
	auditoriaPG := dados.NovaAuditoriaPostgres(db)
	autoridade, err := identidade.NovaAutoridade()
	if err != nil {
		log.Fatal(err)
	}
	adminPG := adminpg.NovoPostgres(db.Ent)
	acessosDados := dados.NovosAcessosPrivados(autoridade.Verificador(), s.acessos, s.implantacao).ComContatos(memoriapg.NovoPostgres(db), pedidospg.NovoPostgres(db))
	servidorDados, gravacaoTurno, _, err := dados.IniciarConfigurado(dados.Config{Turno: dados.NovoGravadorPostgres(db), Canais: canaisPG, Sessoes: sessoesPG, Memorias: dados.NovasMemoriasPostgres(db), Pedidos: dados.NovosPedidosPostgres(db), Auditoria: auditoriaPG, Acessos: acessosDados, Conteudo: camadas.NovoPostgres(db.Ent).Repo(), Regras: s.regras, Manutencao: dados.NovaManutencaoPostgres(db), Configuracao: adminPG, Catalogo: catalogo.NovoPostgres(db.Ent), ContaPadrao: account, RecursosNexus: nexusAoVivo, Administracao: adminPG, Consultas: dados.NovasConsultasPostgres(db, canaisPG)})
	if err != nil {
		log.Fatal(err)
	}
	s.dadosProntos = servidorDados.Pronto
	s.regras = dados.NovasRegrasAdministrativas(gravacaoTurno)
	s.catalogoStudio = &repositorioCatalogo{banco: servidorDados.Catalogo(), recursos: fonteDoRetrato, prepararRecursos: prepararRecursos}
	s.catalogoNexusStore, err = okf.NewCatalogoNexusStorePostgres(account, servidorDados.Catalogo())
	if err != nil {
		log.Fatal(err)
	}
	s.autoridade, s.acessos = autoridade, gravacaoTurno
	s.entradaDados, s.canaisMetadados = dados.NovaEntradaLocal(canaisPG), dados.NovasConsultas(gravacaoTurno)
	s.consultas = dados.NovasConsultas(gravacaoTurno)
	s.conteudoExecucao, s.catalogoExecucao = gravacaoTurno, servidorDados.Catalogo()
	s.outbox.ATENDE = canaiscore.SenderPorCanal{Canais: canaisPG}
	transferidores.ATENDE = canaiscore.TransferidorPorCanal{Canais: canaisPG}
	servidorSaida, clienteSaida, err := iniciarSaidaHTTP(s.outbox, transferidores, configSaida{midias: s.midias, pool: db.Pool})
	if err != nil {
		log.Fatal(err)
	}
	// o sinal de desligamento cancela o ctx do servidor: o HTTP para de aceitar conexões e a
	// retenção da auditoria para. Um segundo sinal volta ao padrão e mata na hora.
	prazoDesligar, err := prazoDeDesligamento(os.Getenv("DESLIGAMENTO_PRAZO"))
	if err != nil {
		log.Fatal(err)
	}
	ctxServidor, pararSinais := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctxServidor.Done()
		pararSinais()
		log.Printf("okf-admin: desligando, esperando até %s pelo que está em andamento", prazoDesligar)
	}()
	conjunto, auditor, err := s.montarGanchos(ctxServidor, noop.NewMeterProvider().Meter("ganchos"), auditoriaTransporte{cliente: gravacaoTurno, store: auditoriaPG})
	if err != nil {
		log.Fatal(err)
	}
	retencaoParou := make(chan struct{})
	go func() {
		defer close(retencaoParou)
		auditoriapg.ReterCom(ctxServidor, servidorDados.Manutencao().ReterAuditoria)
	}()

	s.provedor = llm.ResolverProvedor(os.Getenv).Nome
	cfgHarness := harness.Config{Nexus: cli, Env: os.Getenv, Modelos: llm.Fabrica{Env: os.Getenv}, Ganchos: conjunto}
	if mcpCli != nil {
		cfgHarness.MCP = mcpCli
	}
	// o Studio e o turno dividem o cache: as escritas de um aparecem no outro
	s.memorias = dados.NovasMemorias(gravacaoTurno)
	s.atende = &atende.Servico{
		Regras: gravacaoTurno, Conteudo: gravacaoTurno,
		Canais: gravacaoTurno,
		Cat:    cat, Agente: env.Ou("ATENDE_AGENTE", "agentes/concierge"), Implantacao: s.implantacao,
		Config: cfgHarness,
		Sender: clienteSaida, Transferidor: clienteSaida, Sessoes: atende.NewSessoes(dados.NovasSessoes(gravacaoTurno)), Timeout: 120 * time.Second, Log: s.log,
		Memorias: s.memorias, Extrator: harness.NovoExtrator(context.Background(), cfgHarness),
		GravacaoTurno: gravacaoTurno, Ganchos: conjunto, Auditoria: auditor,
	}
	fonteCatalogo := &catalogoruntime.Fonte{Dados: gravacaoTurno}
	if mcpCli != nil {
		fonteCatalogo.MCP = mcpCli
	}
	s.atende.Catalogos = fonteCatalogo
	if mcpModo == "b2c" {
		s.atende.TelefoneB2C = os.Getenv("MCP_B2C_MOBILE")
	}
	s.telefoneMockB2C = telefoneMockB2C(cfg.Ambiente, s.atende.TelefoneB2C)
	if s.telefoneMockB2C != "" {
		slog.Warn("webhook: mock B2C ligado, todo morador do ATENDE é tratado como o telefone de teste",
			"operacao", "mock_telefone_b2c", "ambiente", cfg.Ambiente, "telefone", escopo.MascararTelefone(s.telefoneMockB2C))
	}
	// registro de pedidos por contato (PEDIDOS=off desliga: a conversa segue só pelo orquestrador)
	if strings.ToLower(strings.TrimSpace(os.Getenv("PEDIDOS"))) != "off" {
		s.atende.Pedidos = dados.NovosPedidos(gravacaoTurno)
		s.atende.ExtratorPedidos = harness.NovoExtratorPedidos(context.Background(), cfgHarness)
	}

	s.admin = dados.NovaAdministracao(gravacaoTurno)
	if err := garantirAdminInicial(context.Background(), cfg.AdminInicial, acessopg.NovoPostgres(db.Ent).Atribuir); err != nil {
		log.Fatal(err)
	}
	s.atende.Mapeamento = gravacaoTurno
	servidorHarness, clienteHarness, err := atende.IniciarEntradaHTTP(s.atende)
	if err != nil {
		log.Fatal(err)
	}
	s.entradaHarness = clienteHarness
	if c, ok := administracaollm.NovoCopiloto(s.atende.Config); ok {
		s.copiloto = c
	}
	s.limiteCopiloto = novoLimiteDoCopiloto(time.Now)

	// O servidor MCP só escuta em loopback (na rede deste contêiner): /mcp/ aqui o repassa,
	// para testar de fora (Inspector, curl) pela porta do concierge. O token NÃO é injetado:
	// o cliente manda o seu Authorization.
	var proxy http.Handler
	if mcpCli != nil {
		p, base, err := proxyMCP(mcpCli)
		if err != nil {
			log.Printf("okf-admin: proxy do MCP desligado: %v", err)
		} else {
			proxy = semPrazoDeEscrita(p) // SSE: a resposta dura o quanto o MCP quiser
			log.Printf("okf-admin: MCP exposto em http://%s%s (repassa a %s; Authorization do cliente)", *addr, mcpPath(mcpCli.URL), base)
		}
	}
	handler := s.rotear(proxy)

	log.Printf("okf-admin: catálogo %s · account %s · recursos: %s · modelo: %s · gruvi: %v · http://%s", cat.Root, account, s.nexus, s.provedor, s.gruviOK, *addr)
	if *abrir {
		go func() {
			time.Sleep(300 * time.Millisecond)
			abrirNavegador(strings.TrimRight(env.Ou("BACKDOOR_URL", "http://127.0.0.1:8091"), "/") + "/studio/")
		}()
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	err = servir(ctxServidor, novoServidorHTTP(handler), ln, desligamento{prazo: prazoDesligar, parar: func(ctx context.Context) error {
		return errors.Join(servidorHarness.Fechar(ctx), servidorSaida.Fechar(ctx))
	}, aguardar: func() {
		s.turnos.Wait()
		s.atende.Aguardar()
		<-retencaoParou
	}})
	pararSinais()
	ctxDados, cancelarDados := context.WithTimeout(context.Background(), prazoDesligar)
	errDados := servidorDados.Fechar(ctxDados)
	cancelarDados()
	err = errors.Join(err, errDados)
	if err != nil {
		encerrarComErro(errors.Join(err, db.Fechar()))
	}
	if err := db.Fechar(); err != nil {
		encerrarComErro(err)
	}
	log.Print("okf-admin: desligado")
}

// novoRegistro é o log do processo: JSON, com CPF e telefone mascarados em toda mensagem e
// atributo de texto antes de sair (a pilha também); ERROR ganha fonte e, sem stack, a pilha
// curta do projeto.
func novoRegistro(w io.Writer) *slog.Logger {
	return slog.New(falha.ComFonte(pii.NovoHandler(slog.NewJSONHandler(w, nil))))
}

// montarGanchos monta o Conjunto único do servidor: os fixos, as regras do cache (aquecido
// aqui; sem ele o boot falha), log e métricas em m, e o auditor que grava as decisões. O
// mesmo Conjunto vai no turno do concierge e no harness; o auditor, no Servico, para o turno
// gravar a auditoria no lote pós resposta.
type auditoriaTransporte struct {
	cliente *dados.Cliente
	store   *dados.AuditoriaPostgres
}

func (s *servidor) montarGanchos(ctx context.Context, m metric.Meter, transporte auditoriaTransporte) (*ganchos.Conjunto, *auditoria.Auditor, error) {
	if transporte.cliente == nil || transporte.store == nil {
		return nil, nil, errors.New("ganchos exigem transporte de dados")
	}
	var recarga func(resultado string)
	// o cache só recarrega a partir do Aquecer, quando recarga já existe
	cache := regras.NovoCache(transporte.cliente, regras.Compilar, func(resultado string) { recarga(resultado) })
	recarga, auditoriaFalhou, err := ganchos.Contadores(m, cache.Indice)
	if err != nil {
		return nil, nil, fmt.Errorf("montar ganchos: %w", err)
	}
	if err := cache.Aquecer(ctx); err != nil {
		return nil, nil, fmt.Errorf("montar ganchos: %w", err)
	}
	s.regrasAquecidas = func() bool { return cache.Indice() != nil }
	observabilidade, err := ganchos.ComObservabilidade(slog.Default(), m)
	if err != nil {
		return nil, nil, fmt.Errorf("montar ganchos: %w", err)
	}
	transporte.store.AoFalhar(auditoriaFalhou)
	auditor := auditoria.NovoAuditorComGravador(func(ctx context.Context, linhas []auditoria.Linha) {
		if err := transporte.cliente.GravarAuditoria(ctx, linhas); err != nil {
			slog.ErrorContext(ctx, "auditoria: gravação por HTTP falhou", "operacao", "gravar_auditoria", "linhas", len(linhas), "erro", err)
		}
	}, time.Now)
	return ganchos.NovoConjunto(fixos.Todos(), cache.Indice, observabilidade, auditor.Observador()), auditor, nil
}

// migrarPorPadrao liga as migrations no boot só em desenvolvimento; nos demais ambientes
// elas rodam como job antes do deploy.
func migrarPorPadrao(ambiente string) bool { return ehDesenvolvimento(ambiente) }

// ehDesenvolvimento: AMBIENTE vazio ou dev.
func ehDesenvolvimento(ambiente string) bool { return ambiente == "" || ambiente == "dev" }

// flagInformada diz se a flag veio na linha de comando (e não do padrão).
func flagInformada(nome string) bool {
	informada := false
	flag.Visit(func(f *flag.Flag) { informada = informada || f.Name == nome })
	return informada
}

const comoSubirPostgres = "suba o Postgres com ./build.sh --run, ou com docker compose up -d postgres e " +
	"DATABASE_URL=postgres://concierge:concierge@127.0.0.1:5432/concierge_v2?sslmode=disable"

func abrirBanco(url string, migrar bool) (banco.Banco, error) {
	if url == "" {
		return banco.Banco{}, errors.New("DATABASE_URL vazia: " + comoSubirPostgres)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeoutBoot)
	defer cancel()
	db, err := banco.Abrir(ctx, url)
	if err != nil {
		return banco.Banco{}, fmt.Errorf("%w (%s)", err, comoSubirPostgres)
	}
	if !migrar {
		return db, nil
	}
	if err := banco.Migrar(ctx, db); err != nil {
		return banco.Banco{}, errors.Join(err, db.Fechar())
	}
	return db, nil
}

// semearMapeamento: em desenvolvimento, um banco sem mapeamento ganha a administradora de
// exemplo, dona do condomínio de exemplo (ligado à account, ao Gruvi e ao tenant do ATENDE).
// Fora de dev o boot não grava nada: mapeamento vazio só gera um WARN pedindo o importar-json.
func semearMapeamento(repo admin.Repositorio, ambiente string, exemplo admin.Condominio) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeoutBoot)
	defer cancel()
	m, err := repo.Ler(ctx)
	if err != nil {
		return fmt.Errorf("semear mapeamento: %w", err)
	}
	if len(m.Condominios) > 0 || len(m.Administradoras) > 0 {
		return nil
	}
	if !ehDesenvolvimento(ambiente) {
		slog.WarnContext(ctx, "mapeamento das administradoras vazio; rode okf-admin importar-json",
			"operacao", "semear_mapeamento", "ambiente", ambiente)
		return nil
	}
	err = gravarExemplo(ctx, repo, exemplo)
	if errors.Is(err, admin.ErrInvalido) {
		slog.WarnContext(ctx, "mapeamento de exemplo não semeado", "operacao", "semear_mapeamento", "erro", err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("semear mapeamento: %w", err)
	}
	return nil
}

// gravarExemplo grava o condomínio primeiro, ainda sem dona: um DEFAULT_ACCOUNT_ID fora da
// regra de id é recusado antes de qualquer outra escrita.
func gravarExemplo(ctx context.Context, repo admin.Repositorio, exemplo admin.Condominio) error {
	semDona := exemplo
	semDona.Administradora = ""
	if _, err := repo.SalvarCondominio(ctx, semDona); err != nil {
		return err
	}
	if _, err := repo.SalvarAdministradora(ctx, admin.Administradora{ID: exemplo.Administradora, Nome: "Administradora exemplo"}); err != nil {
		return err
	}
	_, err := repo.SalvarCondominio(ctx, exemplo)
	return err
}

// healthz é a liveness: o processo responde. Sem I/O, para o orquestrador não reiniciar o
// concierge por causa do banco.
func healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz é a readiness: 503 enquanto o Postgres não responde em timeoutHealthz ou as regras
// dos ganchos não foram aquecidas; o orquestrador só manda tráfego depois do 200.
func (s *servidor) readyz(w http.ResponseWriter, r *http.Request) {
	if s.regrasAquecidas == nil || !s.regrasAquecidas() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "indisponivel", "motivo": "regras não aquecidas"})
		return
	}
	if s.dadosProntos == nil || !s.dadosProntos() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "indisponivel", "motivo": "dados indisponíveis"})
		return
	}
	if s.banco.Pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "indisponivel", "motivo": "postgres não configurado"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeoutHealthz)
	defer cancel()
	if err := s.banco.Pool.Ping(ctx); err != nil {
		slog.WarnContext(ctx, "readyz: postgres não respondeu", "operacao", "readyz", "erro", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "indisponivel", "motivo": "postgres não respondeu"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "pronto"})
}

// proxyMCP repassa /mcp/... ao servidor MCP configurado (MCP_URL), com o Host que ele
// exige. Só o caminho e o corpo passam; a autenticação é do cliente.
func proxyMCP(c *mcp.Client) (http.Handler, string, error) {
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" {
		return nil, "", fmt.Errorf("MCP_URL inválida: %q", c.URL)
	}
	alvo := &url.URL{Scheme: u.Scheme, Host: u.Host}
	host := c.HostHeader
	if host == "" {
		host = u.Host
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(alvo)
			pr.Out.Host = host
		},
		FlushInterval: -1, // Streamable HTTP responde em SSE
	}
	return rp, alvo.String(), nil
}

func mcpPath(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Path != "" {
		return u.Path
	}
	return "/mcp/"
}

func (s *servidor) rotas(mux *http.ServeMux) {
	mux.HandleFunc(padraoHealthz, healthz)
	mux.HandleFunc(padraoReadyz, s.readyz)
	if s.midias != nil {
		mux.HandleFunc("GET /midia/qr/{token}", s.midias.servir)
	}

	// leitura do catálogo: skills.ler em qualquer escopo
	for padrao, h := range map[string]http.HandlerFunc{
		"GET /api/anatomia":                s.anatomia,
		"GET /api/agentes":                 s.comCatalogo((*servidor).arvore),
		"GET /api/agente":                  s.comCatalogo((*servidor).agente),
		"GET /api/agentes/exportar":        s.comCatalogo((*servidor).exportar),
		"GET /api/arquivo":                 s.comCatalogo((*servidor).lerArquivo),
		"GET /api/arquivo/modelo":          s.modelo,
		"GET /api/projecao":                s.comCatalogo((*servidor).projecao),
		"GET /api/nexus/recursos":          s.comCatalogo((*servidor).recursos),
		"GET /api/catalogo-nexus/recursos": s.listarCatalogoNexus,
		"POST /api/catalogo-nexus/search":  s.buscarCatalogoNexus,
		"POST /api/catalogo-nexus/detail":  s.detalharCatalogoNexus,
	} {
		mux.Handle(padrao, s.protegidaEmAlgum(acesso.SkillsLer, h))
	}
	// fluxo dos agentes: skills.editar_fluxo na Superlógica
	for padrao, h := range map[string]http.HandlerFunc{
		"POST /api/agentes":          s.comCatalogo((*servidor).criar),
		"PUT /api/agente/config":     s.comCatalogo((*servidor).config),
		"DELETE /api/agente":         s.comCatalogo((*servidor).excluir),
		"POST /api/agentes/mover":    s.mover,
		"POST /api/agentes/importar": s.comCatalogo((*servidor).importar),
		"PUT /api/arquivo":           s.comCatalogo((*servidor).salvarArquivo),
		"DELETE /api/arquivo":        s.comCatalogo((*servidor).excluirArquivo),
	} {
		mux.Handle(padrao, s.protegida(acesso.SkillsEditarFluxo, alvoSuperlogica, h))
	}
	// recursos do Nexus: ferramentas.editar na Superlógica
	for padrao, h := range map[string]http.HandlerFunc{
		"PUT /api/nexus/recurso":             s.comCatalogo((*servidor).salvarRecurso),
		"DELETE /api/nexus/recurso":          s.comCatalogo((*servidor).removerRecurso),
		"POST /api/agente/recursos":          s.comCatalogo((*servidor).vincular),
		"PUT /api/catalogo-nexus/recurso":    s.salvarCatalogoNexus,
		"DELETE /api/catalogo-nexus/recurso": s.removerCatalogoNexus,
	} {
		mux.Handle(padrao, s.protegida(acesso.FerramentasEditar, alvoSuperlogica, h))
	}
}

// ---- handlers ------------------------------------------------------------

func (s *servidor) anatomia(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{
		"caixinhas":    okf.Caixinhas,
		"tipos_okf":    okf.TiposOKF,
		"raiz":         []string{okf.AgentYAML, okf.PersonaMD, okf.CasoYAML},
		"account":      s.account,
		"nexus_origem": s.nexus,
	})
}

func (s *servidor) criar(w http.ResponseWriter, r *http.Request) {
	var n okf.NovoAgente
	if err := json.NewDecoder(io.LimitReader(r.Body, 100<<20)).Decode(&n); err != nil {
		writeErr(w, 400, err)
		return
	}
	rel, mud, err := s.cat.CriarAgente(n)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 201, map[string]any{"caminho": rel, "mudancas": mud})
}

func (s *servidor) excluir(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("agente")
	if err := s.cat.ExcluirSkill(rel); err != nil {
		writeErr(w, 400, err)
		return
	}
	// ExcluirSkill não devolve as rotas que ajustou (ao contrário da ExcluirAgente antiga);
	// mudancas fica vazia em vez de ausente, pois backdoor.js:464 lê r.mudancas.length sem
	// checar undefined.
	writeJSON(w, 200, map[string]any{"excluido": rel, "mudancas": []string{}})
}

// mover: a árvore do Backdoor ainda tem o drag-and-drop de mover/clonar agente, mas o
// catálogo não tem mais Mover (retirado na fase 1 do Studio, junto da limpeza que
// manteve o Admin no ar). A rota continua registrada para o Backdoor não
// quebrar ao carregar; o retorno é um erro claro em vez de fingir que moveu algo.
func (s *servidor) mover(w http.ResponseWriter, _ *http.Request) {
	writeErr(w, http.StatusGone, errors.New("mover agente: recurso retirado do catálogo nesta fase"))
}

func (s *servidor) arvore(w http.ResponseWriter, _ *http.Request) {
	tree, err := s.cat.Tree()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"agentes": resumir(tree)})
}

type no struct {
	Caminho    string `json:"caminho"`
	Nome       string `json:"nome"`
	Tipo       string `json:"tipo"`
	Descricao  string `json:"descricao"`
	Caso       bool   `json:"caso"`
	Erros      int    `json:"erros"`
	Avisos     int    `json:"avisos"`
	Subagentes []no   `json:"subagentes"`
}

func resumir(tree []*okf.Agent) []no {
	out := []no{}
	for _, a := range tree {
		n := no{Caminho: a.Rel, Nome: a.Nome, Tipo: a.Tipo, Descricao: a.Descricao, Caso: a.Caso != nil, Subagentes: resumir(a.Subagentes)}
		for _, p := range a.Problemas {
			if p.Nivel == "erro" {
				n.Erros++
			} else {
				n.Avisos++
			}
		}
		out = append(out, n)
	}
	return out
}

func (s *servidor) carregar(rel string) (*okf.Agent, error) {
	dir, err := s.cat.ResolveAgente(rel)
	if err != nil {
		return nil, err
	}
	if !s.cat.IsAgent(dir) {
		return nil, fmt.Errorf("agente não existe: %s", rel)
	}
	return s.cat.Load(dir)
}

func (s *servidor) agente(w http.ResponseWriter, r *http.Request) {
	a, err := s.carregar(r.URL.Query().Get("agente"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"agente":        a,
		"vinculos":      s.cat.Vinculos(a),
		"recursos":      s.cat.RecursosDoAgente(a),
		"conhecimento":  s.cat.Conhecimento(a),
		"indice":        s.cat.Indice(a),
		"procedimentos": s.cat.Procedimentos(a),
		"workflow":      workflowPrincipal(s.cat, a),
		"pai":           paiRel(a.Rel),
	})
}

// workflowPrincipal devolve o texto de workflows/principal.md (sem frontmatter), que a
// ficha mostra como "a ordem do acontecimento" do agente.
func workflowPrincipal(cat *okf.Catalogo, a *okf.Agent) string {
	raw, err := cat.LerArquivo(a.Rel, "workflows/principal.md")
	if err != nil {
		return ""
	}
	return okf.StripFrontmatter(string(raw))
}

func paiRel(rel string) string {
	i := strings.LastIndex(rel, "/"+okf.DirAgentes+"/")
	if i == -1 {
		return ""
	}
	return rel[:i]
}

func (s *servidor) config(w http.ResponseWriter, r *http.Request) {
	var corpo struct {
		Agente string         `json:"agente"`
		Campos map[string]any `json:"campos"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 100<<20)).Decode(&corpo); err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := s.cat.SalvarConfig(corpo.Agente, corpo.Campos); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"salvo": corpo.Agente})
}

func (s *servidor) importar(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("caminho")
	dados, err := io.ReadAll(io.LimitReader(r.Body, 100<<20))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	arqs, err := s.cat.ImportarZip(rel, dados)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"instalado": rel, "arquivos": arqs})
}

func (s *servidor) exportar(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("agente")
	dados, err := s.cat.ExportarZip(rel)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(rel)+".zip"))
	w.Write(dados)
}

func (s *servidor) lerArquivo(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	raw, err := s.cat.LerArquivo(q.Get("agente"), q.Get("caminho"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, map[string]any{"caminho": q.Get("caminho"), "conteudo": string(raw), "versao": okf.Versao(string(raw))})
}

func (s *servidor) salvarArquivo(w http.ResponseWriter, r *http.Request) {
	var corpo struct {
		Agente   string  `json:"agente"`
		Caminho  string  `json:"caminho"`
		Conteudo string  `json:"conteudo"`
		Versao   *string `json:"versao,omitempty"`
	}
	if err := decodificarJSON(w, r, &corpo, limiteCorpoArquivo); err != nil {
		writeErr(w, 400, err)
		return
	}
	if corpo.Versao != nil {
		versao, err := s.cat.SalvarArquivoVersionado(corpo.Agente, corpo.Caminho, []byte(corpo.Conteudo), *corpo.Versao)
		if errors.Is(err, okf.ErrVersaoDesatualizada) {
			writeJSON(w, http.StatusConflict, erroAPI{Codigo: "VERSAO_DESATUALIZADA", Mensagem: "Este arquivo mudou desde que você abriu."})
			return
		}
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]any{"salvo": corpo.Caminho, "versao": versao})
		return
	}
	if err := s.cat.SalvarArquivo(corpo.Agente, corpo.Caminho, []byte(corpo.Conteudo)); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"salvo": corpo.Caminho})
}

func (s *servidor) excluirArquivo(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if err := s.cat.ExcluirArquivo(q.Get("agente"), q.Get("caminho")); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"excluido": q.Get("caminho")})
}

func (s *servidor) modelo(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("caminho")
	writeJSON(w, 200, map[string]any{"caminho": rel, "conteudo": okf.ModeloDeArquivo(rel)})
}

func (s *servidor) projecao(w http.ResponseWriter, r *http.Request) {
	a, err := s.carregar(r.URL.Query().Get("agente"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, map[string]any{"projecao": s.cat.Projecao(a), "roteador": s.cat.Roteador(a)})
}

func (s *servidor) listarCatalogoNexus(w http.ResponseWriter, r *http.Request) {
	lista, err := s.catalogoNexusStore.Listar()
	if err != nil {
		s.responderErroInterno(w, r, "ler catálogo Nexus de recursos", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": s.account, "recursos": lista})
}

func (s *servidor) buscarCatalogoNexus(w http.ResponseWriter, r *http.Request) {
	var corpo struct {
		Query string `json:"q"`
	}
	if err := json.NewDecoder(r.Body).Decode(&corpo); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("informe a busca em q"))
		return
	}
	resultados, err := s.catalogoNexusMCP.Search(r.Context(), corpo.Query)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"resultados": resultados})
}

func (s *servidor) detalharCatalogoNexus(w http.ResponseWriter, r *http.Request) {
	var corpo struct {
		ServiceID   string `json:"serviceId"`
		OperationID string `json:"operationId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&corpo); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("informe serviceId e operationId"))
		return
	}
	detalhes, err := s.catalogoNexusMCP.GetOperation(r.Context(), corpo.ServiceID, corpo.OperationID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, detalhes)
}

func (s *servidor) salvarCatalogoNexus(w http.ResponseWriter, r *http.Request) {
	var corpo struct {
		Original string      `json:"original"`
		Recurso  okf.Recurso `json:"recurso"`
	}
	if err := json.NewDecoder(r.Body).Decode(&corpo); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("corpo de recurso inválido"))
		return
	}
	if err := s.catalogoNexusStore.Salvar(corpo.Original, corpo.Recurso); err != nil {
		switch {
		case errors.Is(err, okf.ErrRecursoCatalogoDuplicado):
			writeJSON(w, http.StatusConflict, map[string]string{"codigo": "RECURSO_DUPLICADO", "error": "já existe um recurso com esse nome"})
		case errors.Is(err, okf.ErrRecursoCatalogoAusente):
			writeJSON(w, http.StatusNotFound, map[string]string{"codigo": "RECURSO_NAO_ENCONTRADO", "error": "o recurso que está sendo editado não existe mais"})
		case strings.Contains(err.Error(), "inválido") || strings.Contains(err.Error(), "desconhecido") || strings.Contains(err.Error(), "precisa ser") || strings.Contains(err.Error(), "sem nome"):
			writeErr(w, http.StatusBadRequest, err)
		default:
			s.responderErroInterno(w, r, "salvar catálogo Nexus de recursos", err)
			return
		}
		return
	}
	s.listarCatalogoNexus(w, r)
}

func (s *servidor) removerCatalogoNexus(w http.ResponseWriter, r *http.Request) {
	nome := strings.TrimSpace(r.URL.Query().Get("nome"))
	if nome == "" {
		writeErr(w, http.StatusBadRequest, errors.New("informe nome"))
		return
	}
	if err := s.catalogoNexusStore.Remover(nome); err != nil {
		if errors.Is(err, okf.ErrRecursoCatalogoAusente) {
			writeJSON(w, http.StatusNotFound, map[string]string{"codigo": "RECURSO_NAO_ENCONTRADO", "error": err.Error()})
		} else {
			s.responderErroInterno(w, r, "remover do catálogo Nexus de recursos", err)
		}
		return
	}
	s.listarCatalogoNexus(w, r)
}

func (s *servidor) recursos(w http.ResponseWriter, _ *http.Request) {
	lista := s.cat.RecursosNexus()
	if lista == nil {
		lista = []okf.Recurso{}
	}
	writeJSON(w, 200, map[string]any{"account": s.account, "origem": s.nexus, "conferido": s.cat.TemNexus(), "recursos": lista})
}

// instantaneoEditavel: o catálogo só se edita aqui quando vem do instantâneo YAML; ao
// vivo, o dono é o Nexus.
func (s *servidor) instantaneoEditavel() error {
	if strings.HasPrefix(s.nexus, "http") || strings.Contains(s.nexus, "+ http") {
		return errors.New("catálogo ao vivo do Nexus: edite o recurso lá")
	}
	return nil
}

func (s *servidor) salvarRecurso(w http.ResponseWriter, r *http.Request) {
	var corpo struct {
		Original string      `json:"original"`
		Recurso  okf.Recurso `json:"recurso"`
	}
	if err := decodificarJSON(w, r, &corpo, limiteCorpoJSON); err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := s.instantaneoEditavel(); err != nil {
		writeErr(w, 409, err)
		return
	}
	err := s.cat.SalvarRecursoDaConta(s.account, corpo.Original, corpo.Recurso)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if s.catalogoStudio != nil && s.catalogoStudio.recursos != nil {
		s.cat.Recursos = s.catalogoStudio.recursos(s.cat)
	}
	s.recursos(w, r)
}

func (s *servidor) removerRecurso(w http.ResponseWriter, r *http.Request) {
	nome := r.URL.Query().Get("nome")
	if err := s.instantaneoEditavel(); err != nil {
		writeErr(w, 409, err)
		return
	}
	err := s.cat.RemoverRecursoDaConta(s.account, nome)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	s.recursos(w, r)
}

func (s *servidor) vincular(w http.ResponseWriter, r *http.Request) {
	var corpo struct {
		Agente string `json:"agente"`
		Nome   string `json:"nome"`
		Ligar  bool   `json:"ligar"`
	}
	if err := decodificarJSON(w, r, &corpo, limiteCorpoJSON); err != nil {
		writeErr(w, 400, err)
		return
	}
	mud, err := s.cat.VincularRecurso(corpo.Agente, corpo.Nome, corpo.Ligar)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if mud == nil {
		mud = []string{"nada a fazer"}
	}
	writeJSON(w, 200, map[string]any{"recurso": corpo.Nome, "ligado": corpo.Ligar, "mudancas": mud})
}

// ---- util ----------------------------------------------------------------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// Tetos dos corpos JSON lidos por decodificarJSON. O maior arquivo de okf/ hoje tem 12,6 KB
// (okf/nexus/cond-001.yaml) e o escape do JSON pode multiplicar o texto por até 6 (é):
// 1 MiB deixa mais de 10x de folga. Os formulários administrativos (administradora,
// condomínio, payload, orientação, orquestração) somam poucos KB; 256 KiB cobre o maior com folga.
const (
	limiteCorpoArquivo = 1 << 20
	limiteCorpoJSON    = 256 << 10
)

// decodificarJSON lê o corpo JSON até limite bytes. Acima do limite o erro carrega um
// *http.MaxBytesError, que writeErr responde como 413.
func decodificarJSON(w http.ResponseWriter, r *http.Request, v any, limite int64) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, limite)).Decode(v)
}

// writeErr responde o erro em JSON. Um 5xx é falha do servidor: vai para a linha de ERROR da
// requisição, com a cadeia, a pilha (se capturada) e quem respondeu. Corpo acima do teto
// (decodificarJSON) é sempre 413, seja qual for o code pedido.
func writeErr(w http.ResponseWriter, code int, err error) {
	if err == nil {
		err = errors.New("erro")
	}
	if grande, ok := errors.AsType[*http.MaxBytesError](err); ok {
		code, err = http.StatusRequestEntityTooLarge, fmt.Errorf("corpo grande demais (máximo %d bytes)", grande.Limit)
	}
	mensagem := err.Error()
	if errors.Is(err, okf.ErrPersistir) { // o texto do banco fica no log, não na resposta
		code, mensagem = http.StatusInternalServerError, "não deu para salvar o catálogo no banco; tente de novo"
	}
	if code >= http.StatusInternalServerError {
		anotarFalha(context.Background(), w, err, 1)
	}
	writeJSON(w, code, map[string]string{"error": mensagem})
}

func abrirNavegador(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	_ = cmd.Start()
}
