package dados

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"go-concierge/internal/core/banco/bancotest"
	"go-concierge/internal/core/catalogo"
	okf "go-concierge/internal/core/catalogo/arquivos"
	adminpg "go-concierge/internal/core/dados/postgres/admin"
	canaispg "go-concierge/internal/core/dados/postgres/canais"
	sessoespg "go-concierge/internal/core/dados/postgres/sessoes"
	"go-concierge/internal/entrada"
	"go-concierge/internal/escopo"
	harness "go-concierge/internal/harness/agentes"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/pedidos"
	harnesstest "go-concierge/internal/harness/testutil"
	"go-concierge/internal/recurso"
)

type saidaHandoffPostgres struct{ entregas, avisos, transferencias int }

type mcpHandoffFalha struct{ chamadas int }

func (m *mcpHandoffFalha) ExecutarRecurso(_ context.Context, nome string, _ map[string]any) (*recurso.Resultado, error) {
	if nome == "gruvi.bff.building-operation.get-unit-fee-by-unit-id-controller-handle" {
		m.chamadas++
		return nil, errors.New("MCP indisponível")
	}
	return nil, errors.New("recurso MCP inesperado")
}

type carteiraHandoffConflitante struct {
	*PedidosRoteados
	conflitos int
	injetado  bool
}

func (s *carteiraHandoffConflitante) Gravar(ctx context.Context, c escopo.Contato, cart pedidos.Carteira) error {
	p := cart.Por("P-HANDOFF")
	if p != nil && p.Estado == pedidos.ComAtendente && !s.injetado {
		s.injetado = true
		atual, err := s.PedidosRoteados.Ler(ctx, c)
		if err != nil {
			return err
		}
		atual.Por("P-HANDOFF").Valores["concorrente"] = "preservado"
		if err := s.PedidosRoteados.Gravar(ctx, c, atual); err != nil {
			return err
		}
	}
	err := s.PedidosRoteados.Gravar(ctx, c, cart)
	if errors.Is(err, pedidos.ErrRevisaoConflitante) {
		s.conflitos++
	}
	return err
}

func (s *saidaHandoffPostgres) Enviar(context.Context, entrada.Destino, string) error {
	s.avisos++
	return nil
}

func (s *saidaHandoffPostgres) EnviarConteudo(context.Context, entrada.Destino, string, entrada.ConteudoSaida) error {
	s.entregas++
	return &entrada.EntregaIncerta{Erro: errors.New("timeout simulado")}
}

func (s *saidaHandoffPostgres) Transferir(context.Context, entrada.Destino, string) error {
	s.transferencias++
	return nil
}

func TestHandoffMidiaTurnoInteiroPostgres(t *testing.T) {
	b := bancotest.Novo(t)
	ctx := t.Context()
	raiz := harnesstest.Catalogo(t)
	cat, err := okf.NewCatalogo(raiz)
	if err != nil {
		t.Fatal(err)
	}
	recursos, err := okf.LerRecursosFixture(filepath.Join(raiz, "nexus", "cond-001.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cat.Recursos = func() []okf.Recurso { return recursos }
	arquivos, err := catalogo.LerDisco(raiz)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = catalogo.NovoPostgres(b.Ent).Substituir(ctx, arquivos); err != nil {
		t.Fatal(err)
	}
	canal := uuid.New()
	if _, err = b.Pool.Exec(ctx, `INSERT INTO channels(id,company_id,name,channel_type,provider,endpoint_identifier,external_channel_id,feature_mode,enabled,root_agent,config_jsonb,updated_at) VALUES($1,'adm-a','Teste','WHATSAPP','ATENDE','551940402710','tenant','INHERIT',true,'agentes/concierge','{"nexus_account_id":"cond-001","gruvi_company_id":"5982"}',now())`, canal); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Pool.Exec(ctx, `INSERT INTO company_use_cases(id,company_id,use_case_id,enabled,default_available,updated_at) VALUES($1,'adm-a','boleto',true,true,now())`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	servidor, cliente, _, err := IniciarComDados(NovoGravadorPostgres(b), canaispg.NovoPostgres(b.Pool), sessoespg.NovoSessaoPostgres(b), NovasMemoriasPostgres(b), NovosPedidosPostgres(b))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = servidor.Fechar(context.Background()) })
	saida := &saidaHandoffPostgres{}
	store := NovosPedidos(cliente)
	conflitante := &carteiraHandoffConflitante{PedidosRoteados: store}
	svc := &atende.Servico{Canais: canaispg.NovoPostgres(b.Pool), Cat: cat, Agente: "agentes/concierge", Mapeamento: adminpg.NovoPostgres(b.Ent), Sessoes: atende.NewSessoes(NovasSessoes(cliente)), Pedidos: conflitante, GravacaoTurno: cliente, Sender: saida, Transferidor: saida, Config: harness.Config{Mock: true, Env: func(string) string { return "" }}}
	msg := entrada.Mensagem{ID: "preparo", ConversaID: "teste-handoff", ChannelID: canal, CompanyID: "adm-a", Contato: entrada.Contato{Phone: "5519981621916"}, Origem: entrada.Origem{Conector: "atende-emulado", Meio: "whatsapp"}, Destino: entrada.Destino{Conector: "atende-emulado", Meio: "whatsapp", Protocolo: "teste-handoff"}, Texto: "oi"}
	sess, err := svc.Processar(ctx, msg)
	if err != nil {
		t.Fatal(err)
	}
	contato, err := escopo.NovoContato("adm-a", nil, msg.Contato.Phone)
	if err != nil {
		t.Fatal(err)
	}
	ctxDados := atende.ComEscopoSessao(ctx, "adm-a", canal)
	caso, err := okf.LoadCaso(filepath.Join(raiz, "agentes", "concierge", "agentes", "boleto", "caso.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	contrato, err := pedidos.ContratoDe(caso)
	if err != nil {
		t.Fatal(err)
	}
	agora := time.Now()
	p := &pedidos.Pedido{Protocolo: "P-HANDOFF", CompanyID: contato.CompanyID, Telefone: contato.Telefone, SourceSessionID: sess.ID, Caso: "boleto", CasoNome: "Boleto", Agente: "boleto", Estado: pedidos.Executando, CriadoEm: agora, AtualizadoEm: agora, Valores: map[string]any{"unidade": "109", "mes_vencimento": "2026-10"}, Dados: map[string]any{"boleto": map[string]any{"fee": map[string]any{"pdf_url": "https://exemplo.invalid/boleto.pdf"}}}, Fluxo: &pedidos.EstadoFluxo{Versao: contrato.VersaoFluxo, Passo: "esperar_resposta", Esperando: true, Entregas: map[string]string{"P-HANDOFF:primeira_entrega": "incerta", "P-HANDOFF:oferecer_reenvio": "enviada"}}}
	if err := store.Gravar(ctxDados, contato, pedidos.Carteira{CompanyID: contato.CompanyID, Telefone: contato.Telefone, Pedidos: []*pedidos.Pedido{p}}); err != nil {
		t.Fatal(err)
	}
	msg.ID, msg.Texto = "segunda-incerta", "não recebi"
	sess, err = svc.Processar(ctx, msg)
	if err != nil {
		t.Fatal(err)
	}
	var status string
	if err = b.Pool.QueryRow(ctx, `SELECT status FROM requests WHERE protocol='P-HANDOFF'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	cart, err := store.Ler(ctxDados, contato)
	if err != nil {
		t.Fatal(err)
	}
	p = cart.Por("P-HANDOFF")
	if p == nil || status != "WITH_AGENT" || p.Estado != pedidos.ComAtendente || p.Fluxo.Entregas["P-HANDOFF:segunda_entrega"] != "incerta" || p.Valores["concorrente"] != "preservado" || conflitante.conflitos != 1 || saida.entregas != 1 || saida.transferencias != 1 || sess.Transbordo == nil || sess.Transbordo.Estado != "transferido" {
		t.Fatalf("status=%s pedido=%+v saída=%+v transbordo=%+v", status, p, saida, sess.Transbordo)
	}
	registro, ok, err := NovasSessoes(cliente).Carregar(ctxDados, sess.ID)
	if err != nil || !ok {
		t.Fatalf("sessão não persistida: %v %v", ok, err)
	}
	var persistida struct {
		Transbordo *atende.Transbordo `json:"transbordo"`
	}
	if err := json.Unmarshal(registro.Dados, &persistida); err != nil || persistida.Transbordo == nil || persistida.Transbordo.Estado != "transferido" {
		t.Fatalf("sessão persistida: %+v erro=%v", persistida, err)
	}

	msg.ID, msg.ConversaID, msg.Destino.Protocolo, msg.Texto = "preparo-mcp", "teste-mcp", "teste-mcp", "oi"
	sess, err = svc.Processar(ctx, msg)
	if err != nil {
		t.Fatal(err)
	}
	sess.Identidade.Authenticated = true
	mcp := &mcpHandoffFalha{}
	svc.Config.MCP = mcp
	cat.Recursos = func() []okf.Recurso {
		return append(append([]okf.Recurso{}, recursos...), okf.Recurso{Name: "gruvi.bff.building-operation.get-unit-fee-by-unit-id-controller-handle", Kind: okf.KindAPI, Visibility: "private", Origem: okf.OrigemMCP})
	}
	cart, err = store.Ler(ctxDados, contato)
	if err != nil {
		t.Fatal(err)
	}
	p = &pedidos.Pedido{Protocolo: "P-MCP", CompanyID: contato.CompanyID, Telefone: contato.Telefone, SourceSessionID: sess.ID, Caso: "boleto", CasoNome: "Boleto", Agente: "boleto", Estado: pedidos.Executando, CriadoEm: agora, AtualizadoEm: agora, Valores: map[string]any{"unidade": "109", "mes_vencimento": "2026-10"}, Fluxo: &pedidos.EstadoFluxo{Versao: contrato.VersaoFluxo, Passo: "consultar_boleto", Entregas: map[string]string{}}}
	cart.Pedidos = append(cart.Pedidos, p)
	if err := store.Gravar(ctxDados, contato, cart); err != nil {
		t.Fatal(err)
	}
	msg.ID, msg.Texto = "erro-mcp", "continue"
	sess, err = svc.Processar(ctx, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Pool.QueryRow(ctx, `SELECT status FROM requests WHERE protocol='P-MCP'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "WITH_AGENT" || mcp.chamadas != 1 || saida.transferencias != 2 || sess.Transbordo == nil || sess.Transbordo.Estado != "transferido" {
		t.Fatalf("erro MCP: status=%s chamadas=%d saída=%+v transbordo=%+v turnos=%+v", status, mcp.chamadas, saida, sess.Transbordo, sess.Turnos)
	}
	registro, ok, err = NovasSessoes(cliente).Carregar(ctxDados, sess.ID)
	if err != nil || !ok {
		t.Fatalf("sessão MCP não persistida: %v %v", ok, err)
	}
	persistida.Transbordo = nil
	if err := json.Unmarshal(registro.Dados, &persistida); err != nil || persistida.Transbordo == nil || persistida.Transbordo.Estado != "transferido" {
		t.Fatalf("sessão MCP persistida: %+v erro=%v", persistida, err)
	}
}
