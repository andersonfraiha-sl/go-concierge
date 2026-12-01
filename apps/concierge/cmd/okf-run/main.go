// okf-run: roda um agente OKF pela linha de comando, com o harness Eino.
//
//	okf-run -root ./seeds/catalogo -agente agentes/concierge "posso fazer barulho depois das 22h?"
//	okf-run -root ./seeds/catalogo -agente agentes/concierge --inspecionar
//	okf-run -phone 5511999990001 "quero liberar um visitante"     (identidade pelo Nexus)
//	okf-run -autenticado "quais são as minhas unidades?"          (simula morador identificado)
//
// O provedor vem do .env: Vertex AI com ADC por padrão, ou outro LLM_MODE explícito.
// Com -mock o modelo é o falso: roteia por palavras-chave e responde com o dado lido,
// sem rede. Os recursos vêm do Nexus (NEXUS_BASE_URL, NEXUS_TOKEN, DEFAULT_ACCOUNT_ID)
// ou do instantâneo seeds/catalogo/nexus/<account>.yaml. --inspecionar imprime a projeção, as
// tools e os recursos declarados com o estado, sem gastar cota.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"go-concierge/internal/core/catalogo"
	okf "go-concierge/internal/core/catalogo/arquivos"
	conciergeapi "go-concierge/internal/core/clientes/concierge"
	harness "go-concierge/internal/harness/agentes"
	"go-concierge/internal/harness/canais"
	admin "go-concierge/internal/harness/configuracao"
	"go-concierge/internal/harness/provedores/llm"
	"go-concierge/internal/harness/provedores/mcp"
	"go-concierge/internal/harness/provedores/nexus"
)

func main() {
	os.Exit(executar())
}

func executar() int {
	limpar := func() {}
	falha := func(err error) {
		if err != nil {
			limpar()
			falhar(err)
		}
	}
	defer func() { limpar() }()
	root := flag.String("root", "seeds/catalogo", "raiz do catálogo (agentes/, nexus/)")
	agente := flag.String("agente", "agentes/concierge", "caminho relativo do agente")
	inspecionar := flag.Bool("inspecionar", false, "imprime a projeção, o roteador, as tools e os recursos declarados; não chama o modelo")
	modelo := flag.String("modelo", "", "id do modelo no provedor (padrão: agent.yaml, senão MODEL_PLANNER do .env, senão o padrão do provedor)")
	mock := flag.Bool("mock", false, "força o modelo falso mesmo com chave")
	emJSON := flag.Bool("json", false, "imprime o resultado completo em JSON")
	dotenv := flag.String("env", ".env", "arquivo NOME=valor com LLM_MODE, chaves, MODEL_* e NEXUS_* (o ambiente tem precedência)")
	phone := flag.String("phone", "", "telefone do morador: resolve a identidade no Nexus (precisa de NEXUS_BASE_URL)")
	autenticado := flag.Bool("autenticado", false, "simula morador identificado (papel morador) sem consultar o Nexus")
	sessao := flag.String("sessao", "", "id da conversa para a chave de idempotência (padrão: local)")
	channelID := flag.String("channel", "", "UUID do canal persistido no banco v2")
	companyID := flag.String("company", "", "empresa Nexus dona do canal; padrão NEXUS_COMPANY_ID")
	apiURL := flag.String("api-url", "", "API pública do Concierge; padrão CONCIERGE_API_URL ou http://localhost:8090; credenciais limitadas a loopback:8090 e studio.avancado global")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "uso: okf-run [-root seeds/catalogo] [-agente agentes/x] [-modelo id] [-mock] [-json] [-phone n | -autenticado] \"mensagem\"\n     okf-run [-root seeds/catalogo] [-agente agentes/x] --inspecionar\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	llm.CarregarDotEnv(*dotenv)
	ctx := context.Background()
	var canal *canais.Canal
	var casos []canais.Caso
	var conteudo admin.Mapeamento
	if *channelID == "" && !*mock && !*inspecionar {
		falha(fmt.Errorf("informe -channel e -company para executar com a configuração persistida"))
	}
	if *channelID != "" {
		company := strings.TrimSpace(*companyID)
		if company == "" {
			company = strings.TrimSpace(os.Getenv("NEXUS_COMPANY_ID"))
		}
		id, err := uuid.Parse(*channelID)
		falha(err)
		base := strings.TrimSpace(*apiURL)
		if base == "" {
			base = strings.TrimSpace(os.Getenv("CONCIERGE_API_URL"))
		}
		if base == "" {
			base = "http://localhost:8090"
		}
		api := conciergeapi.Cliente{BaseURL: base, Token: os.Getenv("CONCIERGE_TOKEN"), UsuarioDev: os.Getenv("AUTH_DEV_USUARIO")}
		config, err := api.Configuracao(ctx, company, id)
		falha(err)
		c := config.Canal
		canal, casos, conteudo = &c, config.Casos, config.Conteudo
		copia, err := os.MkdirTemp("", "concierge-run-")
		falha(err)
		limpar = func() { _ = os.RemoveAll(copia) }
		falha(catalogo.Materializar(copia, config.Arquivos))
		*root = copia
		*agente = c.Agente
	}

	cat, err := okf.NewCatalogo(*root)
	falha(err)
	dir, err := cat.ResolveAgente(*agente)
	falha(err)
	a, err := cat.Load(dir)
	falha(err)

	account := os.Getenv("DEFAULT_ACCOUNT_ID")
	if canal != nil {
		account = canal.Integracoes.NexusAccountID
	}
	if account == "" && canal == nil {
		account = "cond-001"
	}
	cli := nexus.New(os.Getenv("NEXUS_BASE_URL"), os.Getenv("NEXUS_TOKEN"))
	mcpCli, mcpModo, err := mcp.FromEnv(os.Getenv)
	falha(err)
	fonteNexus := nexus.Fonte(cli, account, filepath.Join(cat.Root, "nexus"))
	cat.Recursos = mcp.Combinar(mcp.Fonte(mcpCli, time.Minute, nil), fonteNexus)
	origem := "nenhuma"
	switch {
	case mcpCli != nil:
		origem = "MCP " + mcpCli.URL + " (" + mcpModo + ")"
	case cli.BaseURL != "":
		origem = cli.BaseURL
	case fonteNexus != nil:
		origem = "instantâneo nexus/" + account + ".yaml"
	}

	ident := harness.Identidade{AccountID: account}
	switch {
	case *phone != "" && cli.BaseURL != "":
		id, err := cli.Identity(ctx, *phone, account)
		falha(err)
		ident = harness.Identidade{Authenticated: id.Authenticated, AccountID: id.AccountID, Role: id.Role}
		if ident.AccountID == "" {
			ident.AccountID = account
		}
	case *phone != "":
		fmt.Fprintln(os.Stderr, "okf-run: -phone ignorado: sem NEXUS_BASE_URL não há como resolver a identidade (use -autenticado para simular)")
	}
	if *autenticado {
		ident.Authenticated = true
		if ident.Role == "" {
			ident.Role = "morador"
		}
	}

	cfg := harness.Config{
		Modelos:    llm.Fabrica{},
		Modelo:     *modelo,
		Mock:       *mock || *inspecionar,
		Nexus:      cli,
		Identidade: ident,
		Sessao:     *sessao,
	}
	if canal != nil {
		cfg.CompanyID, cfg.CondoID, cfg.ChannelID = canal.CompanyID, canal.CondoID, canal.ID
		cfg.Casos = func(_ string, id string) bool {
			if id == "" {
				return canal.Habilitado
			}
			for _, caso := range casos {
				if caso.ID == id {
					return canal.Disponivel(caso, ident.Role)
				}
			}
			return false
		}
		condo := "*"
		if canal.CondoID != nil {
			condo = fmt.Sprint(*canal.CondoID)
			cfg.ValidarFerramenta = func(string, map[string]any) error {
				return fmt.Errorf("operação exige identidade e vínculo condominial comprovados pelo runtime de atendimento")
			}
		}
		cfg.Payloads = conteudo.PayloadsDe(condo)
		orient := conteudo.OrientacaoDe(condo)
		cfg.Orientacoes = orient.PorCaso
		cfg.Contexto = admin.ContextoDoCondominio(admin.Condominio{Nome: canal.Nome}, cfg.Payloads, orient.Geral)
	}
	if mcpCli != nil {
		cfg.MCP = mcpCli
	}
	ag, err := harness.Build(ctx, cat, a, cfg)
	falha(err)

	if *inspecionar {
		fmt.Printf("# %s (%s) — modelo %s · account %s · recursos: %s · identidade: %s\n\n", ag.Def.Rel, ag.Def.Tipo, ag.NomeModelo, account, origem, descreverIdentidade(ident))
		inspecao(ag, 0)
		return 0
	}
	if flag.NArg() == 0 {
		flag.Usage()
		return 2
	}
	res, err := harness.Run(ctx, ag, strings.Join(flag.Args(), " "), nil)
	falha(err)

	if *emJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		falha(enc.Encode(res))
		return 0
	}
	fmt.Println(res.Resposta)
	fmt.Fprintf(os.Stderr, "\n--- %s respondeu (modelo %s, provedor %s, %s)\n", res.Agente, ag.NomeModelo, ag.Provedor, descreverIdentidade(ident))
	for _, p := range res.Rota {
		fmt.Fprintf(os.Stderr, "  %-9s %-40s %s\n", p.Tipo, p.Agente, p.Detalhe)
	}
	fmt.Fprintf(os.Stderr, "--- uso: %d chamadas, %d entrada + %d saída = %d tokens\n", res.Uso.Chamadas, res.Uso.Entrada, res.Uso.Saida, res.Uso.Total)
	return 0
}

func descreverIdentidade(id harness.Identidade) string {
	if !id.Authenticated {
		return "contato público"
	}
	return "identificado (" + id.Role + ")"
}

// inspecao imprime tools e recursos do agente e dos subagentes; no nível 0 também
// o roteador e a projeção.
func inspecao(ag *harness.Agente, nivel int) {
	ind := strings.Repeat("  ", nivel)
	if nivel == 0 {
		fmt.Println("## Tools")
	} else {
		fmt.Printf("%s- %s (%s), modelo %s\n", ind, ag.Def.Rel, ag.Def.Tipo, ag.NomeModelo)
	}
	for _, t := range ag.Tools {
		info, err := t.Info(context.Background())
		if err != nil {
			continue
		}
		if nivel == 0 {
			fmt.Printf("- `%s` — %s\n", info.Name, info.Desc)
		} else {
			fmt.Printf("%s  tool `%s`\n", ind, info.Name)
		}
	}
	perms := ag.Permissoes()
	if nivel == 0 && len(perms) > 0 {
		fmt.Println("\n## Recursos declarados")
	}
	for _, p := range perms {
		estado := "ok"
		switch {
		case !p.Permitido:
			estado = p.Motivo
		case !p.Conferido:
			estado = "não conferido (sem Nexus)"
		}
		if nivel == 0 {
			fmt.Printf("- `%s` (%s) — %s\n", p.Nome, p.Origem, estado)
		} else {
			fmt.Printf("%s  recurso `%s` (%s) — %s\n", ind, p.Nome, p.Origem, estado)
		}
	}
	nomes := make([]string, 0, len(ag.Subagentes))
	for n := range ag.Subagentes {
		nomes = append(nomes, n)
	}
	sort.Strings(nomes)
	if nivel == 0 {
		if len(nomes) > 0 {
			fmt.Println("\n## Subagentes")
		}
		for _, n := range nomes {
			inspecao(ag.Subagentes[n], 1)
		}
		if ag.Roteador != "" {
			fmt.Print("\n## Roteador (passada de rota)\n\n")
			fmt.Println(ag.Roteador)
		}
		fmt.Print("\n## Projeção (instrução do agente)\n\n")
		fmt.Println(ag.Instrucao)
		return
	}
	for _, n := range nomes {
		inspecao(ag.Subagentes[n], nivel+1)
	}
}

func falhar(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "okf-run:", err)
		os.Exit(1)
	}
}
