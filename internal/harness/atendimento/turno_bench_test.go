package atendimento

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"go-concierge/internal/core/administracao/regras"
	"go-concierge/internal/core/banco"
	"go-concierge/internal/core/banco/bancotest"
	"go-concierge/internal/core/banco/ent/ganchosauditoria"
	"go-concierge/internal/core/catalogo"
	okf "go-concierge/internal/core/catalogo/arquivos"
	adminpg "go-concierge/internal/core/dados/postgres/admin"
	auditoriapg "go-concierge/internal/core/dados/postgres/auditoria"
	canaispg "go-concierge/internal/core/dados/postgres/canais"
	memoriapg "go-concierge/internal/core/dados/postgres/memoria"
	pedidospg "go-concierge/internal/core/dados/postgres/pedidos"
	"go-concierge/internal/entrada"
	harness "go-concierge/internal/harness/agentes"
	"go-concierge/internal/harness/ganchos"
	"go-concierge/internal/harness/ganchos/fixos"
	harnesstest "go-concierge/internal/harness/testutil"
)

// idas conta as idas ao banco (uma query ou um lote inteiro) e o tempo gasto nelas.
type idas struct {
	mu     sync.Mutex
	n      int
	tempo  time.Duration
	inicio map[*pgx.Conn]time.Time
}

func (i *idas) comecar(conn *pgx.Conn) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.inicio[conn] = time.Now()
}

func (i *idas) terminar(conn *pgx.Conn) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.n++
	i.tempo += time.Since(i.inicio[conn])
	delete(i.inicio, conn)
}

func (i *idas) TraceQueryStart(ctx context.Context, conn *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	i.comecar(conn)
	return ctx
}

func (i *idas) TraceQueryEnd(_ context.Context, conn *pgx.Conn, _ pgx.TraceQueryEndData) {
	i.terminar(conn)
}

func (i *idas) TraceBatchStart(ctx context.Context, conn *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	i.comecar(conn)
	return ctx
}

func (*idas) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}

func (i *idas) TraceBatchEnd(_ context.Context, conn *pgx.Conn, _ pgx.TraceBatchEndData) {
	i.terminar(conn)
}

func (i *idas) zerar() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.n, i.tempo = 0, 0
}

func (i *idas) ate() (int, time.Duration) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.n, i.tempo
}

// marcaEnvio guarda as idas ao banco contadas até o Enviar da resposta.
type marcaEnvio struct {
	idas  *idas
	n     int
	tempo time.Duration
}

func (m *marcaEnvio) Enviar(context.Context, entrada.Destino, string) error {
	m.n, m.tempo = m.idas.ate()
	return nil
}

// regrasAtivas é o número de regras ativas do condomínio nas medições: a solicitação, o bloqueio e
// as de texto_contem que não casam com nada.
const regrasAtivas = 20

// servicoNoPostgres monta o serviço como em produção: sessões, pedidos, memória e mapeamento
// no Postgres, com os caches e os lotes do turno, os ganchos com 20 regras ativas, a
// auditoria e um contador de idas ao banco.
func servicoNoPostgres(tb testing.TB) (*Servico, banco.Banco, *idas) {
	tb.Helper()
	svc, db, contador, _ := servicoMedido(tb)
	return svc, db, contador
}

// regraDeBench é a definição de uma regra ativa de cond-001 da adm-a.
func regraDeBench(nome string, evento ganchos.NomeDoEvento, condicoes, decisao string) regras.RegraGravada {
	definicao := fmt.Sprintf(`{"nome":%q,"evento":%q,"alvo":{"administradora":"adm-a","condominios":[]},`+
		`"condicoes":[%s],"decisao":%s,"ativa":true}`, nome, evento, condicoes, decisao)
	return regras.RegraGravada{Nome: nome, Evento: evento, AdministradoraID: "adm-a", Condominios: []string{},
		Ativa: true, Definicao: []byte(definicao)}
}

// regrasDeBench: a solicitação fora do horário pede confirmação, um termo bloqueia, e as outras 18
// procuram termos que o morador do teste não escreve.
func regrasDeBench() []regras.RegraGravada {
	rs := []regras.RegraGravada{
		regraDeBench("solicitação fora do horário", ganchos.EventoAntesDaFerramenta,
			`{"tipo":"ferramenta","nomes":["solicitacoes.executar"]},{"tipo":"fora_do_horario","inicio":"06:00","fim":"22:00","fonte":{"tipo":"agora"}}`,
			`{"tipo":"confirmar","pergunta":"Já é tarde, confirma a solicitação?"}`),
		regraDeBench("termo bloqueado", ganchos.EventoMensagemRecebida,
			`{"tipo":"texto_contem","termos":["termo bloqueado"]}`,
			`{"tipo":"bloquear","mensagem":"Solicitação bloqueada."}`),
	}
	for i := range regrasAtivas - len(rs) {
		rs = append(rs, regraDeBench(fmt.Sprintf("termo %02d", i), ganchos.EventoMensagemRecebida,
			fmt.Sprintf(`{"tipo":"texto_contem","termos":["termo-que-ninguem-escreve-%02d"]}`, i),
			`{"tipo":"bloquear","mensagem":"Não vale."}`))
	}
	return rs
}

// servicoMedido é servicoNoPostgres com o leitor das métricas dos ganchos. Monta o Conjunto
// com as mesmas peças do montarGanchos do okf-admin (que está no main e não se importa).
func servicoMedido(tb testing.TB) (*Servico, banco.Banco, *idas, *metric.ManualReader) {
	tb.Helper()
	contador := &idas{inicio: map[*pgx.Conn]time.Time{}}
	db := bancotest.Novo(tb, func(cfg *pgxpool.Config) { cfg.ConnConfig.Tracer = contador })
	cat, err := okf.NewCatalogo(harnesstest.Catalogo(tb))
	if err != nil {
		tb.Fatal(err)
	}
	fix, err := okf.LerRecursosFixture(filepath.Join(cat.Root, "nexus", "cond-001.yaml"))
	if err != nil {
		tb.Fatal(err)
	}
	cat.Recursos = func() []okf.Recurso { return fix }
	adicionarToolsMCP(cat)
	svc := &Servico{
		Canais: canaispg.NovoPostgres(db.Pool),
		Cat:    cat, Agente: "agentes/concierge", Mapeamento: mapeamentoNoPostgres(tb, db), Sender: &marcaEnvio{idas: contador},
		Config:      harness.Config{Mock: true, Env: func(string) string { return "" }, MCP: &mcpServicoFalso{}},
		TelefoneB2C: "5519981621916",
	}
	leitor := ligarGanchos(tb, svc, db)
	esfriar(svc, db)
	return svc, db, contador, leitor
}

func ligarGanchos(tb testing.TB, svc *Servico, db banco.Banco) *metric.ManualReader {
	tb.Helper()
	repo := regras.NovoPostgres(db.Ent)
	cache := regras.NovoCache(repo, regras.Compilar, nil)
	for _, r := range regrasDeBench() {
		if _, err := repo.Salvar(tb.Context(), r, 0); err != nil {
			tb.Fatal(err)
		}
	}
	if err := cache.Aquecer(tb.Context()); err != nil {
		tb.Fatal(err)
	}
	if n := cache.Indice().Ativas[ganchos.EventoMensagemRecebida] + cache.Indice().Ativas[ganchos.EventoAntesDaFerramenta]; n != regrasAtivas {
		tb.Fatalf("%d regras no índice, want %d", n, regrasAtivas)
	}
	leitor := metric.NewManualReader()
	meter := metric.NewMeterProvider(metric.WithReader(leitor)).Meter("ganchos")
	observabilidade, err := ganchos.ComObservabilidade(nil, meter)
	if err != nil {
		tb.Fatal(err)
	}
	aud := auditoriapg.NovoAuditor(db, func(string) { tb.Error("auditoria não gravada") }, time.Now)
	svc.Ganchos = ganchos.NovoConjunto(fixos.Todos(), cache.Indice, observabilidade, aud.Observador())
	svc.Auditoria = aud
	return leitor
}

// duracaoDosGanchosMs soma o histograma ganchos.duracao (ms) acumulado no leitor.
func duracaoDosGanchosMs(tb testing.TB, leitor *metric.ManualReader) float64 {
	tb.Helper()
	var rm metricdata.ResourceMetrics
	if err := leitor.Collect(tb.Context(), &rm); err != nil {
		tb.Fatal(err)
	}
	soma := 0.0
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if h, ok := m.Data.(metricdata.Histogram[float64]); ok && m.Name == "ganchos.duracao" {
				for _, dp := range h.DataPoints {
					soma += dp.Sum
				}
			}
		}
	}
	return soma
}

// esfriar troca os caches por contato e as sessões vivas por novos, vazios.
func esfriar(svc *Servico, db banco.Banco) {
	svc.Sessoes = NewSessoes(NovoSessaoPostgres(db))
	svc.Pedidos = pedidospg.NovoCache(pedidospg.NovoPostgres(db))
	svc.Memorias = memoriapg.NovoCache(memoriapg.NovoPostgres(db))
}

var idCanalTurno = uuid.MustParse("7ef88804-a535-4e17-9e5d-f82e787767d0")

func mapeamentoNoPostgres(tb testing.TB, db banco.Banco) *adminpg.Postgres {
	tb.Helper()
	arquivos, err := catalogo.LerDisco(harnesstest.Catalogo(tb))
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := catalogo.NovoPostgres(db.Ent).Substituir(tb.Context(), arquivos); err != nil {
		tb.Fatal(err)
	}
	_, err = db.Pool.Exec(tb.Context(), `INSERT INTO channels(id,company_id,name,channel_type,provider,endpoint_identifier,external_channel_id,feature_mode,enabled,root_agent,config_jsonb,updated_at) VALUES($1,'adm-a','Atendimento amplo','WHATSAPP','ATENDE','551940402710',$2,'INHERIT',true,'agentes/concierge','{"nexus_account_id":"cond-001","gruvi_company_id":"5982"}',now())`, idCanalTurno, tenantExemplo)
	if err != nil {
		tb.Fatal(err)
	}
	rows, err := db.Pool.Query(tb.Context(), `SELECT id FROM use_cases`)
	if err != nil {
		tb.Fatal(err)
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			tb.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if _, err := db.Pool.Exec(tb.Context(), `INSERT INTO company_use_cases(id,company_id,use_case_id,enabled,default_available,updated_at) VALUES($1,'adm-a',$2,true,true,now())`, uuid.New(), id); err != nil {
			tb.Fatal(err)
		}
	}
	repo := adminpg.NovoPostgres(db.Ent)
	return repo
}

func percentil(ordenado []time.Duration, p float64) time.Duration {
	return ordenado[int(float64(len(ordenado)-1)*p)]
}

const (
	textoTurno = "quero fazer o segundo pedido"
	casoTurno  = "segundo_teste"
)

// textoSemPedido é a pergunta do eventoExemplo: o concierge responde sem abrir pedido.
const textoSemPedido = "posso fazer barulho depois das 22h?"

func eventoDoTurno(tb testing.TB) Evento { return eventoCom(tb, textoTurno) }

func eventoCom(tb testing.TB, texto string) Evento {
	tb.Helper()
	ev, err := Parse([]byte(strings.Replace(eventoExemplo, textoSemPedido, texto, 1)))
	if err != nil {
		tb.Fatal(err)
	}
	return *ev
}

// mensagemDoMorador é a mensagem i da conversa: conversas diferentes, protocolos diferentes.
func mensagemDoMorador(base Evento, conversa, i int) entrada.Mensagem {
	ev := base
	ev.ID = fmt.Sprintf("evt-bench-%d-%d", conversa, i)
	ev.Data.Protocol.Number = fmt.Sprintf("protocolo-bench-%d", conversa)
	msg := ev.Normalizar()
	msg.ChannelID, msg.CompanyID = idCanalTurno, "adm-a"
	return msg
}

// exigirAgendamento falha se o turno não fez o trabalho que se mede.
func exigirAgendamento(tb testing.TB, svc *Servico, db banco.Banco, msg entrada.Mensagem) {
	tb.Helper()
	sess, err := svc.Processar(context.Background(), msg)
	if err != nil {
		tb.Fatal(err)
	}
	svc.Aguardar()
	if ultimoConcierge(sess).Texto == "" {
		tb.Fatal("turno sem resposta do concierge")
	}
	carteira, err := pedidospg.NovoPostgres(db).Ler(context.Background(), contatoDeTeste(tb, "adm-a"))
	if err != nil {
		tb.Fatal(err)
	}
	for _, p := range carteira.Abertos() {
		if p.Caso == casoTurno {
			return
		}
	}
	tb.Fatalf("pedido %s não gravado no banco: %+v", casoTurno, carteira.Pedidos)
}

// novaConversa zera, fora do cronômetro, sessões, pedidos e memória no banco e nos caches: o
// morador é o único identificado pelo token B2C, então a conversa nova vem de estado novo.
func novaConversa(tb testing.TB, svc *Servico, db banco.Banco) {
	tb.Helper()
	ctx := tb.Context()
	for _, tabela := range []string{"request_events", "requests", "sessions", "memory_facts", "contact_memories"} {
		if _, err := db.Pool.Exec(ctx, "DELETE FROM "+tabela); err != nil {
			tb.Fatal(err)
		}
	}
	esfriar(svc, db)
}

// medida de um turno: a latência inteira (Processar + Aguardar) e as idas ao banco até o
// Enviar da resposta.
type medida struct {
	turno, banco time.Duration
	idas         int
}

func medir(tb testing.TB, svc *Servico, contador *idas, msg entrada.Mensagem) medida {
	tb.Helper()
	contador.zerar()
	inicio := time.Now()
	if _, err := svc.Processar(context.Background(), msg); err != nil {
		tb.Fatal(err)
	}
	svc.Aguardar()
	turno := time.Since(inicio)
	envio := svc.Sender.(*marcaEnvio)
	return medida{turno: turno, banco: envio.tempo, idas: envio.n}
}

func relatar(b *testing.B, medidas []medida) {
	turnos := make([]time.Duration, 0, len(medidas))
	bancos := make([]time.Duration, 0, len(medidas))
	maxIdas := 0
	for _, m := range medidas {
		turnos, bancos = append(turnos, m.turno), append(bancos, m.banco)
		maxIdas = max(maxIdas, m.idas)
	}
	slices.Sort(turnos)
	slices.Sort(bancos)
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	b.ReportMetric(ms(percentil(turnos, 0.50)), "p50-ms")
	b.ReportMetric(ms(percentil(turnos, 0.95)), "p95-ms")
	b.ReportMetric(ms(percentil(bancos, 0.50)), "banco-antes-envio-p50-ms")
	b.ReportMetric(ms(percentil(bancos, 0.95)), "banco-antes-envio-p95-ms")
	b.ReportMetric(float64(maxIdas), "idas-antes-envio-max")
}

// BenchmarkTurnoMock: cada iteração é o primeiro turno de uma conversa nova de um contato
// frio (caches vazios), para que o histórico não cresça com -benchtime. Mesma carga do
// "Antes" do documento de medição.
func BenchmarkTurnoMock(b *testing.B) {
	svc, db, contador := servicoNoPostgres(b)
	ev := eventoDoTurno(b)
	exigirAgendamento(b, svc, db, mensagemDoMorador(ev, 0, 0))
	medidas := make([]medida, 0, b.N)
	b.ResetTimer()
	for i := 1; i <= b.N; i++ {
		b.StopTimer()
		novaConversa(b, svc, db)
		msg := mensagemDoMorador(ev, i, 0)
		b.StartTimer()
		medidas = append(medidas, medir(b, svc, contador, msg))
	}
	b.StopTimer()
	relatar(b, medidas)
}

// BenchmarkTurnoMockQuente (reporta também ganchos-ms/turno: a soma de ganchos.duracao só do
// turno medido, dividida pelos turnos): o segundo turno de uma conversa já aberta, com o contato quente;
// o primeiro turno roda fora do cronômetro.
func BenchmarkTurnoMockQuente(b *testing.B) {
	svc, db, contador, leitor := servicoMedido(b)
	ev := eventoDoTurno(b)
	exigirAgendamento(b, svc, db, mensagemDoMorador(ev, 0, 0))
	medidas := make([]medida, 0, b.N)
	b.ResetTimer()
	ganchosMs := 0.0
	for i := 1; i <= b.N; i++ {
		b.StopTimer()
		novaConversa(b, svc, db)
		if _, err := svc.Processar(context.Background(), mensagemDoMorador(ev, i, 0)); err != nil {
			b.Fatal(err)
		}
		svc.Aguardar()
		msg := mensagemDoMorador(ev, i, 1)
		antes := duracaoDosGanchosMs(b, leitor)
		b.StartTimer()
		medidas = append(medidas, medir(b, svc, contador, msg))
		b.StopTimer()
		ganchosMs += duracaoDosGanchosMs(b, leitor) - antes
	}
	b.StopTimer()
	relatar(b, medidas)
	b.ReportMetric(ganchosMs/float64(b.N), "ganchos-ms/turno")
}

// BenchmarkTurnoMockQuenteNovoPedido: o segundo turno da conversa, com o contato quente,
// abre o pedido (a gravação vai antes da resposta); o primeiro turno, uma pergunta sem
// pedido, roda fora do cronômetro.
func BenchmarkTurnoMockQuenteNovoPedido(b *testing.B) {
	svc, db, contador := servicoNoPostgres(b)
	pergunta, agendamento := eventoCom(b, textoSemPedido), eventoDoTurno(b)
	exigirAgendamento(b, svc, db, mensagemDoMorador(agendamento, 0, 0))
	medidas := make([]medida, 0, b.N)
	b.ResetTimer()
	for i := 1; i <= b.N; i++ {
		b.StopTimer()
		novaConversa(b, svc, db)
		if _, err := svc.Processar(context.Background(), mensagemDoMorador(pergunta, i, 0)); err != nil {
			b.Fatal(err)
		}
		svc.Aguardar()
		msg := mensagemDoMorador(agendamento, i, 1)
		b.StartTimer()
		medidas = append(medidas, medir(b, svc, contador, msg))
	}
	b.StopTimer()
	relatar(b, medidas)
}

// BenchmarkIdaAoBanco mede o piso de uma ida ao banco neste ambiente: SELECT 1.
func BenchmarkIdaAoBanco(b *testing.B) {
	db := bancotest.Novo(b)
	var um int
	if err := db.Pool.QueryRow(b.Context(), "SELECT 1").Scan(&um); err != nil {
		b.Fatal(err)
	}
	latencias := make([]time.Duration, 0, b.N)
	b.ResetTimer()
	for range b.N {
		inicio := time.Now()
		if err := db.Pool.QueryRow(b.Context(), "SELECT 1").Scan(&um); err != nil {
			b.Fatal(err)
		}
		latencias = append(latencias, time.Since(inicio))
	}
	b.StopTimer()
	slices.Sort(latencias)
	b.ReportMetric(float64(percentil(latencias, 0.50).Microseconds())/1000, "p50-ms")
	b.ReportMetric(float64(percentil(latencias, 0.95).Microseconds())/1000, "p95-ms")
}

func TestTurnoNoPostgresIdasAntesDaResposta(t *testing.T) {
	t.Run("arquivos do catálogo", func(t *testing.T) { idasAntesDaResposta(t, false) })
	// a skill composta vem de memória: ligar as camadas não pode somar nenhuma ida ao banco
	t.Run("skills efetivas", func(t *testing.T) { idasAntesDaResposta(t, true) })
}

func idasAntesDaResposta(t *testing.T, comSkillsEfetivas bool) {
	t.Helper()
	svc, db, contador := servicoNoPostgres(t)
	if comSkillsEfetivas {
		svc.SkillsDe = skillsEfetivasDoCatalogo(t, svc.Cat.(*okf.Catalogo), svc.Agente)
	}
	pergunta, agendamento := eventoCom(t, textoSemPedido), eventoDoTurno(t)
	bloqueada := eventoCom(t, "mensagem com termo bloqueado")
	tests := []struct {
		nome string
		msg  entrada.Mensagem
		idas int
	}{
		{"contato frio, sem pedido", mensagemDoMorador(pergunta, 1, 0), 22},
		{"contato quente, pedido novo", mensagemDoMorador(agendamento, 1, 1), 22},
		{"contato quente, pedido sem mudança", mensagemDoMorador(agendamento, 1, 2), 19},
		{"contato quente com 20 regras e um bloqueio", mensagemDoMorador(bloqueada, 1, 3), 5},
	}
	for _, tt := range tests {
		if got := medir(t, svc, contador, tt.msg).idas; got != tt.idas {
			t.Errorf("%s: %d idas antes da resposta, want %d", tt.nome, got, tt.idas)
		}
	}
	if linhas := linhasDaRegraBloqueada(t, db); linhas == 0 {
		t.Fatal("bloqueio da regra sem linha de auditoria depois da resposta")
	}
	exigirAgendamento(t, svc, db, mensagemDoMorador(agendamento, 1, 4))
	ctx, roteada, err := svc.autorizarMensagem(t.Context(), normalizarRoteamento(mensagemDoMorador(agendamento, 1, 4)))
	if err != nil {
		t.Fatal(err)
	}
	if _, achou, err := NovoSessaoPostgres(db).Carregar(ctx, idSessao(roteada.Origem, roteada.ConversaID)); err != nil || !achou {
		t.Fatalf("sessão não gravada depois da resposta: %v", err)
	}
}

// linhasDaRegraBloqueada conta as linhas de auditoria de decisão "bloquear" de regra (não fixo).
func linhasDaRegraBloqueada(t *testing.T, db banco.Banco) int {
	t.Helper()
	n, err := db.Ent.GanchosAuditoria.Query().Where(ganchosauditoria.Decisao("BLOCK"), ganchosauditoria.RegraIDNotNil()).Count(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// skillsEfetivasDoCatalogo é a consulta em memória das camadas: a skill composta de cada
// caso de uso é a do catálogo, lida uma vez antes do turno, como a composição faria.
func skillsEfetivasDoCatalogo(tb testing.TB, cat *okf.Catalogo, agente string) func(string, string, time.Time) func(string) (okf.SkillEfetiva, bool) {
	tb.Helper()
	arvore, err := cat.Tree()
	if err != nil {
		tb.Fatal(err)
	}
	raiz := okf.Find(arvore, agente)
	if raiz == nil {
		tb.Fatalf("agente %s não encontrado no catálogo", agente)
	}
	efetivas := map[string]okf.SkillEfetiva{}
	for _, s := range raiz.Subagentes {
		principal, err := os.ReadFile(filepath.Join(s.Path, "workflows", "principal.md"))
		if err != nil && !os.IsNotExist(err) {
			tb.Fatal(err)
		}
		efetivas[s.Nome] = okf.SkillEfetiva{Caso: s.Caso, Descricao: s.Descricao, Principal: string(principal)}
	}
	return func(string, string, time.Time) func(string) (okf.SkillEfetiva, bool) {
		return func(nome string) (okf.SkillEfetiva, bool) {
			efetiva, ok := efetivas[nome]
			return efetiva, ok
		}
	}
}
