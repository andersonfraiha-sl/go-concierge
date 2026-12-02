package conciergeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	okf "go-concierge/internal/core/catalogo/arquivos"
	"go-concierge/internal/entrada"
	harness "go-concierge/internal/harness/agentes"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/canais"
	admin "go-concierge/internal/harness/configuracao"
	"go-concierge/internal/harness/memoria"
	"go-concierge/internal/testutil/semente"
)

type ambienteRotas struct {
	s        *servidor
	handler  http.Handler
	repo     *admin.EmMemoria
	sessaoA  string // conversa resolvida em adm-a
	sessaoA2 string // outra conversa de adm-a (a que a rota de reiniciar apaga)
}

type canaisConfigFake struct {
	consultadas      []string
	porIDConsultadas []string
	porID            []uuid.UUID
	resolverCalls    int
}

func (f *canaisConfigFake) Resolver(context.Context, canais.Identidade) (canais.Canal, error) {
	f.resolverCalls++
	return canais.Canal{}, canais.ErrDesconhecido
}

func (f *canaisConfigFake) PorID(_ context.Context, company string, id uuid.UUID) (canais.Canal, error) {
	f.porIDConsultadas = append(f.porIDConsultadas, company)
	f.porID = append(f.porID, id)
	return canais.Canal{CompanyID: company}, nil
}

func (f *canaisConfigFake) Casos(context.Context, canais.Canal) ([]canais.Caso, error) {
	return nil, nil
}

func (f *canaisConfigFake) ListarMetadados(_ context.Context, company string) ([]canais.Resumo, error) {
	f.consultadas = append(f.consultadas, company)
	return []canais.Resumo{{CompanyID: company, Nome: "Canal " + company}}, nil
}

// novoAmbienteRotas monta o servidor inteiro sobre uma cópia do catálogo: as escritas dos
// casos "com permissão" não tocam no okf do repositório.
func novoAmbienteRotas(t *testing.T) ambienteRotas {
	t.Helper()
	return novoAmbienteRotasEm(t, semente.Copiar(t))
}

func novoAmbienteRotasEm(t *testing.T, raiz string) ambienteRotas {
	t.Helper()
	cat, err := okf.NewCatalogo(raiz)
	if err != nil {
		t.Fatal(err)
	}
	fix, err := okf.LerRecursosFixture(filepath.Join(raiz, "nexus", "cond-001.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cat.Recursos = func() []okf.Recurso { return fix }
	repo := admin.NovaEmMemoria()
	for _, a := range []admin.Administradora{{ID: "adm-a", Nome: "A"}, {ID: "adm-b", Nome: "B"}} {
		if _, err := repo.SalvarAdministradora(t.Context(), a); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []admin.Condominio{{ID: "101", Nome: "Cond A", Administradora: "adm-a"}, {ID: "202", Nome: "Cond B", Administradora: "adm-b"}} {
		if _, err := repo.SalvarCondominio(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	memorias := memoria.NovoFake()
	outbox := &atende.Outbox{}
	storeSessoes := atende.NovaSessaoEmMemoria()
	sessoes := atende.NewSessoes(storeSessoes)
	s := &servidor{
		cat: cat, account: "cond-001", log: log.New(io.Discard, "", 0),
		atende: &atende.Servico{
			Cat: cat, Agente: "agentes/concierge", Mapeamento: repo, Sessoes: sessoes, Sender: outbox, Memorias: memorias,
			Config: harness.Config{Mock: true, Env: func(string) string { return "" }},
		},
		outbox: outbox, memorias: memorias, sessoesAdmin: storeSessoes, admin: repo,
		registro: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	}
	mcp := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return ambienteRotas{
		s: s, handler: s.rotear(mcp), repo: repo,
		sessaoA: sessaoEm(t, sessoes, "prot-a", "adm-a"), sessaoA2: sessaoEm(t, sessoes, "prot-a2", "adm-a"),
	}
}

// sessaoEm abre uma conversa já resolvida para a administradora (o Processar faria isso).
func sessaoEm(t *testing.T, sessoes *atende.Sessoes, protocolo, adm string) string {
	t.Helper()
	channel := uuid.NewSHA1(uuid.NameSpaceOID, []byte("canal-teste:"+adm))
	ctx := atende.ComEscopoSessao(t.Context(), adm, channel)
	sess, err := sessoes.Abrir(ctx, entrada.Mensagem{CompanyID: adm, ChannelID: channel, ConversaID: protocolo, Contato: entrada.Contato{Phone: "5511999990000"}, Origem: entrada.Origem{Conector: "atende-emulado", ConexaoID: "console"}})
	if err != nil {
		t.Fatal(err)
	}
	sess.AdministradoraID = adm
	sess.CompanyID = adm
	sess.ChannelID = channel
	if err := sessoes.Persistir(ctx, sess); err != nil {
		t.Fatal(err)
	}
	return sess.ID
}

func (a ambienteRotas) pedir(t *testing.T, metodo, url, corpo string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(metodo, url, strings.NewReader(corpo))
	r.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	a.handler.ServeHTTP(w, r)
	return w
}

func TestConsoleExigeChaveParaPeerRemoto(t *testing.T) {
	t.Setenv("CONSOLE_DADOS_CHAVE", chaveDeTeste)
	amb := novoAmbienteRotas(t)
	for _, tc := range []struct {
		nome, peer, chave, encaminhado string
		status                         int
	}{
		{"remoto sem chave", "", "", "", http.StatusUnauthorized},
		{"remoto com chave errada", "", "errada", "", http.StatusUnauthorized},
		{"local encaminhado", "127.0.0.1:12345", "", "203.0.113.1", http.StatusUnauthorized},
		{"remoto com chave", "", chaveDeTeste, "", http.StatusOK},
		{"local direto", "127.0.0.1:12345", "", "", http.StatusOK},
	} {
		t.Run(tc.nome, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/memoria?company_id=adm-a&phone=5519999992710", nil)
			if tc.peer != "" {
				r.RemoteAddr = tc.peer
			}
			if tc.chave != "" {
				r.Header.Set("X-Console-Dados-Chave", tc.chave)
			}
			if tc.encaminhado != "" {
				r.Header.Set("X-Forwarded-For", tc.encaminhado)
			}
			w := httptest.NewRecorder()
			amb.handler.ServeHTTP(w, r)
			if w.Code != tc.status || tc.status == http.StatusOK && !strings.Contains(w.Body.String(), `"memoria"`) {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
		})
	}
}

func TestAtendeConfigNoEscopoDaImplantacaoFixa(t *testing.T) {
	amb := novoAmbienteRotas(t)
	amb.s.implantacao.AdministradoraFixa = "adm-a"
	canaisDB := &canaisConfigFake{}
	amb.s.atende.Canais = canaisDB

	w := amb.pedir(t, http.MethodGet, "/api/atende/config", "")
	if w.Code != http.StatusOK {
		t.Fatalf("config da empresa fixa: status %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Canais []canais.Resumo `json:"canais"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Canais) != 1 || body.Canais[0].CompanyID != "adm-a" || len(canaisDB.consultadas) != 1 || canaisDB.consultadas[0] != "adm-a" {
		t.Fatalf("config retornou canais fora da implantação: %+v, consultas %v", body.Canais, canaisDB.consultadas)
	}

	w = amb.pedir(t, http.MethodGet, "/api/atende/config?company_id=adm-b", "")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "FORA_DA_IMPLANTACAO") {
		t.Fatalf("config de empresa externa: status %d: %s", w.Code, w.Body.String())
	}
	if len(canaisDB.consultadas) != 1 {
		t.Fatalf("empresa externa alcançou o repositório de canais: %v", canaisDB.consultadas)
	}
}

func TestAtendeMensagemEmuladaNoEscopoDaImplantacaoFixa(t *testing.T) {
	const company = "admin112698"
	amb := novoAmbienteRotas(t)
	amb.s.implantacao.AdministradoraFixa = company

	sessaoFixa := sessaoEm(t, amb.s.atende.Sessoes, "protocolo-fixo", company)
	sessaoExterna := sessaoEm(t, amb.s.atende.Sessoes, "protocolo-externo", "adm-b")
	body := func(protocolo, sessao string) string {
		return `{"protocol":"` + protocolo + `","session_id":"` + sessao + `","message":"resposta"}`
	}

	w := amb.pedir(t, http.MethodPost, "/api/atende/entrega-emulada/validar", body("protocolo-fixo", sessaoFixa))
	if w.Code != http.StatusNoContent {
		t.Fatalf("resposta da empresa fixa: status %d: %s", w.Code, w.Body.String())
	}

	w = amb.pedir(t, http.MethodPost, "/api/atende/entrega-emulada/validar?company_id=adm-b", body("protocolo-fixo", sessaoFixa))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "FORA_DA_IMPLANTACAO") {
		t.Fatalf("empresa externa na consulta: status %d: %s", w.Code, w.Body.String())
	}

	w = amb.pedir(t, http.MethodPost, "/api/atende/entrega-emulada/validar", body("protocolo-externo", sessaoExterna))
	if w.Code != http.StatusNotFound {
		t.Fatalf("sessão de outra empresa alcançou o emulador: status %d: %s", w.Code, w.Body.String())
	}

	w = amb.pedir(t, http.MethodPost, "/api/atende/entrega-emulada/validar", body("protocolo-externo", sessaoFixa))
	if w.Code != http.StatusNotFound {
		t.Fatalf("protocolo divergente da sessão foi aceito: status %d: %s", w.Code, w.Body.String())
	}

}

func TestAtendeWebhookEmuladoNoEscopoDaImplantacaoFixa(t *testing.T) {
	amb := novoAmbienteRotas(t)
	amb.s.implantacao.AdministradoraFixa = "adm-a"
	canaisDB := &canaisConfigFake{}
	amb.s.atende.Canais = canaisDB
	canal := uuid.NewString()
	corpo := `{"event":"com.echo.atende.user.protocol.created","id":"evt-escopo","tenant":"tenant-a","data":{"protocol":{"number":"protocolo-escopo"},"contact":{"phone":"5511999990001"},"channel":{"type":"whatsapp","displayNumber":"551940402710"},"message":{"id":"msg-escopo","type":"text","content":"FAQ"}}}`
	url := "/emulador/atende/webhook?company_id=adm-a&channel_id=" + canal
	w := amb.pedir(t, http.MethodPost, url, corpo)
	if w.Code != http.StatusBadRequest || len(canaisDB.porIDConsultadas) != 1 || canaisDB.porIDConsultadas[0] != "adm-a" || len(canaisDB.porID) != 1 || canaisDB.porID[0].String() != canal {
		t.Fatalf("webhook da empresa fixa não validou o canal por empresa e ID: status %d, empresas %v, canais %v: %s", w.Code, canaisDB.porIDConsultadas, canaisDB.porID, w.Body.String())
	}

	w = amb.pedir(t, http.MethodPost, "/emulador/atende/webhook?company_id=adm-b&channel_id="+canal, corpo)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "FORA_DA_IMPLANTACAO") {
		t.Fatalf("webhook de empresa externa: status %d: %s", w.Code, w.Body.String())
	}
	if len(canaisDB.porIDConsultadas) != 1 {
		t.Fatalf("webhook de empresa externa alcançou o repositório de canais: %v", canaisDB.porIDConsultadas)
	}
}

func TestAtendeIdentidadeV2NoEscopoDoCanal(t *testing.T) {
	amb := novoAmbienteRotas(t)
	amb.s.implantacao.AdministradoraFixa = "adm-a"
	canaisDB := &canaisConfigFake{}
	amb.s.atende.Canais = canaisDB
	canal := uuid.NewString()
	url := "/api/atende/identidade?phone=5511999990001&company_id=adm-a&channel_id=" + canal
	w := amb.pedir(t, http.MethodGet, url, "")
	if w.Code != http.StatusOK || len(canaisDB.porIDConsultadas) != 1 || canaisDB.porIDConsultadas[0] != "adm-a" {
		t.Fatalf("identidade da empresa fixa: status %d, consultas %v: %s", w.Code, canaisDB.porIDConsultadas, w.Body.String())
	}

	w = amb.pedir(t, http.MethodGet, "/api/atende/identidade?phone=5511999990001&company_id=adm-b&channel_id="+canal, "")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "FORA_DA_IMPLANTACAO") {
		t.Fatalf("identidade de empresa externa: status %d: %s", w.Code, w.Body.String())
	}
	if len(canaisDB.porIDConsultadas) != 1 {
		t.Fatalf("identidade de empresa externa alcançou o repositório de canais: %v", canaisDB.porIDConsultadas)
	}
}

func TestRotearNaoEntraEmPanico(t *testing.T) {
	for _, nome := range []string{"sem mcp", "com mcp"} {
		t.Run(nome, func(t *testing.T) {
			amb := novoAmbienteRotas(t)
			var mcp http.Handler
			if nome == "com mcp" {
				mcp = http.NotFoundHandler()
			}
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("rotear entrou em panic: %v", r)
				}
			}()
			amb.s.rotear(mcp)
		})
	}
}

func TestRotasAnonimas(t *testing.T) {
	amb := novoAmbienteRotas(t)
	casos := []struct {
		nome, url string
		status    int
		trecho    string
	}{
		{nome: "sem cabeçalho e sem usuário padrão", url: "/api/agentes", status: http.StatusOK},
		{nome: "núcleo não hospeda a raiz", url: "/", status: http.StatusNotFound},
		{nome: "Admin antigo fica fora do núcleo", url: "/admin", status: http.StatusNotFound},
		{nome: "arquivo do Admin fica fora do núcleo", url: "/admin.js", status: http.StatusNotFound},
		{nome: "Studio fica fora do núcleo", url: "/studio/", status: http.StatusNotFound},
		{nome: "Console fica fora do núcleo", url: "/console", status: http.StatusNotFound},
		{nome: "Backdoor fica fora do núcleo", url: "/backdoor", status: http.StatusNotFound},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			w := amb.pedir(t, "GET", c.url, "")
			if w.Code != c.status || !strings.Contains(w.Body.String(), c.trecho) {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

// TestSessaoFicaComAAdministradoraGravada: a conversa gravada em A continua de A depois que o
// condomínio passa para B; o gestor de B não a vê.
func TestSessaoFicaComAAdministradoraGravada(t *testing.T) {
	amb := novoAmbienteRotas(t)
	if _, err := amb.repo.SalvarCondominio(t.Context(), admin.Condominio{ID: "101", Nome: "Cond A", Administradora: "adm-b"}); err != nil {
		t.Fatal(err)
	}
	url := "/api/atende/sessao?id=" + strings.ReplaceAll(amb.sessaoA, ":", "%3A") + "&administradora=adm-b"
	if w := amb.pedir(t, "GET", url, ""); w.Code != http.StatusNotFound {
		t.Fatalf("gestor de B: status %d: %s", w.Code, w.Body.String())
	}
	urlDeA := "/api/atende/sessao?company_id=adm-a&id=" + strings.ReplaceAll(amb.sessaoA, ":", "%3A")
	if w := amb.pedir(t, "GET", urlDeA, ""); w.Code != http.StatusOK {
		t.Fatalf("gestor de A: status %d: %s", w.Code, w.Body.String())
	}
	w := amb.pedir(t, "GET", "/api/atende/sessoes?administradora=adm-b", "")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "assuma o atendimento") {
		t.Fatalf("lista de B traz a conversa de A: %d %s", w.Code, w.Body.String())
	}
}

func TestLogDoMiddleware(t *testing.T) {
	amb := novoAmbienteRotas(t)
	var buf bytes.Buffer
	amb.s.registro = slog.New(slog.NewJSONHandler(&buf, nil))
	amb.handler = amb.s.rotear(nil)
	if w := amb.pedir(t, "GET", "/api/memoria?phone=5519999992710&administradora=adm-a", ""); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	linhas := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(linhas) != 1 {
		t.Fatalf("quero uma linha, veio:\n%s", buf.String())
	}
	var linha map[string]any
	if err := json.Unmarshal([]byte(linhas[0]), &linha); err != nil {
		t.Fatalf("linha não é JSON: %v: %s", err, linhas[0])
	}
	for _, campo := range []string{"request_id", "operacao", "duracao_ms"} {
		if _, ok := linha[campo]; !ok {
			t.Fatalf("falta %s: %s", campo, linhas[0])
		}
	}
	if linha["operacao"] != "GET /api/memoria" {
		t.Fatalf("linha: %s", linhas[0])
	}
	if !strings.Contains(linhas[0], "5519****2710") || strings.Contains(linhas[0], "5519999992710") {
		t.Fatalf("telefone sem máscara: %s", linhas[0])
	}
}

func TestRotaAdministrativaDeTransbordoRemovida(t *testing.T) {
	amb := novoAmbienteRotas(t)
	w := amb.pedir(t, http.MethodPost, "/api/atende/transbordo?company_id=adm-a", `{"acao":"assumir"}`)
	if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("rota removida: status %d: %s", w.Code, w.Body.String())
	}
}

func TestLogDeRotaInexistenteDaAPI(t *testing.T) {
	amb := novoAmbienteRotas(t)
	var buf bytes.Buffer
	amb.s.registro = slog.New(slog.NewJSONHandler(&buf, nil))
	amb.handler = amb.s.rotear(nil)
	amb.pedir(t, "GET", "/api/nao-existe", "")
	amb.pedir(t, "GET", "/styles.css", "")
	if n := strings.Count(buf.String(), "\n"); n != 2 || !strings.Contains(buf.String(), `"caminho":"/api/nao-existe"`) || !strings.Contains(buf.String(), `"caminho":"/styles.css"`) {
		t.Fatalf("rotas inexistentes devem ser registradas no núcleo:\n%s", buf.String())
	}
}
