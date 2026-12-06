package conciergeapi

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"go-concierge/internal/core/administracao/regras"
	"go-concierge/internal/core/banco"
	"go-concierge/internal/core/banco/bancotest"
	auditoriapg "go-concierge/internal/core/dados/postgres/auditoria"
	"go-concierge/internal/escopo"
	"go-concierge/internal/harness/ganchos"
	"go-concierge/internal/harness/ganchos/auditoria"
	"go-concierge/internal/harness/ganchos/fixos"
)

func TestMain(m *testing.M) {
	codigo := m.Run()
	bancotest.Encerrar()
	os.Exit(codigo)
}

const segredoGanchos = "segredo-da-superlogica"

type ambienteGanchos struct {
	ambienteRotas
	banco banco.Banco
}

// novoAmbienteGanchos é o servidor inteiro com as regras num Postgres próprio. fixa é o
// ADMINISTRADORA_ID da implantação (vazio = todas).
func novoAmbienteGanchos(t *testing.T, fixa, segredo string) ambienteGanchos {
	t.Helper()
	amb := novoAmbienteRotas(t)
	b := bancotest.Novo(t)
	for _, empresa := range []string{"adm-a", "adm-b"} {
		if _, err := b.Pool.Exec(t.Context(), `INSERT INTO channels(id,company_id,channel_type,provider,endpoint_identifier,feature_mode,enabled,root_agent,updated_at) VALUES($1,$2,'WEB','test',$3,'INHERIT',true,'root',now())`, uuid.New(), empresa, empresa); err != nil {
			t.Fatal(err)
		}
	}
	amb.s.banco, amb.s.regras, amb.s.segredoExportacao = b, regras.NovoPostgres(b.Ent), []byte(segredo)
	amb.s.implantacao = escopo.Implantacao{AdministradoraFixa: fixa}
	ligarConsultasParaTeste(t, amb.s)
	amb.handler = amb.s.rotear(nil)
	return ambienteGanchos{amb, b}
}

// regraJSON é uma regra válida de antes_da_ferramenta; extra entra no fim do objeto.
func regraJSON(nome, adm, extra string) string {
	return fmt.Sprintf(`{"nome":%q,"evento":"antes_da_ferramenta","alvo":{"administradora":%q},`+
		`"condicoes":[{"tipo":"ferramenta","nomes":["visitantes.liberar"]}],`+
		`"decisao":{"tipo":"bloquear","mensagem":"Liberação fechada agora."},"ativa":true%s}`, nome, adm, extra)
}

func corpoDe[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("corpo %q: %v", w.Body.String(), err)
	}
	return v
}

func (a ambienteGanchos) criar(t *testing.T, corpo string) regraVisao {
	t.Helper()
	w := a.pedir(t, http.MethodPost, "/api/ganchos/regras", corpo)
	if w.Code != http.StatusCreated {
		t.Fatalf("criar regra = %d %s", w.Code, w.Body)
	}
	return corpoDe[regraVisao](t, w)
}

func (a ambienteGanchos) alterar(t *testing.T, id, corpo string) *httptest.ResponseRecorder {
	t.Helper()
	return a.pedir(t, http.MethodPut, "/api/ganchos/regras/"+id, corpo)
}

func (a ambienteGanchos) gravadas(t *testing.T) []regras.RegraGravada {
	t.Helper()
	todas, err := a.s.regras.Listar(t.Context(), "", 200)
	if err != nil {
		t.Fatal(err)
	}
	return todas
}

type respostaDeErro struct {
	Codigo    string         `json:"codigo"`
	Problemas []problemaJSON `json:"problemas"`
}

func (r respostaDeErro) temProblema(codigo string) bool {
	return slices.ContainsFunc(r.Problemas, func(p problemaJSON) bool { return p.Codigo == codigo })
}

func TestGanchosFixosListaOsNomesPorEvento(t *testing.T) {
	amb := novoAmbienteGanchos(t, "", segredoGanchos)
	w := amb.pedir(t, "GET", "/api/ganchos/fixos", "")
	got := corpoDe[map[string]map[ganchos.NomeDoEvento][]string](t, w)["fixos"]
	if !slices.Contains(got[ganchos.EventoMensagemRecebida], fixos.EscopoDaConversa) || len(got[ganchos.EventoAntesDeResponder]) == 0 {
		t.Fatalf("fixos = %v", got)
	}
}

func TestGanchosGravacaoRecusada(t *testing.T) {
	amb := novoAmbienteGanchos(t, "", segredoGanchos)
	existente := amb.criar(t, regraJSON("Liberação até 22h", "adm-a", ""))
	if w := amb.alterar(t, existente.ID, regraJSON("Liberação até 23h", "adm-a", `,"versao":1`)); w.Code != http.StatusOK {
		t.Fatalf("primeira alteração = %d %s", w.Code, w.Body)
	}
	semCondicao := strings.Replace(regraJSON("Sem condição", "adm-a", ""), `{"tipo":"ferramenta","nomes":["visitantes.liberar"]}`, "", 1)
	tests := []struct {
		nome, metodo, url, corpo string
		status                   int
		codigo, problema         string
	}{
		{"nome de fixo", "POST", "/api/ganchos/regras", regraJSON(fixos.EscopoDaConversa, "adm-a", ""), 422, "REGRA_INVALIDA", "NOME_DE_FIXO"},
		{"regra inválida", "POST", "/api/ganchos/regras", semCondicao, 422, "REGRA_INVALIDA", "CONDICOES_QUANTIDADE"},
		{"ferramenta fora do catálogo", "POST", "/api/ganchos/regras", strings.Replace(regraJSON("Outra", "adm-a", ""), "visitantes.liberar", "nao.existe", 1), 422, "REGRA_INVALIDA", "FERRAMENTA_DESCONHECIDA"},
		{"alterada_por no corpo", "POST", "/api/ganchos/regras", regraJSON("Outra", "adm-a", `,"alterada_por":"intruso"`), 422, "REGRA_INVALIDA", "JSON_INVALIDO"},
		{"put sem versão", "PUT", "/api/ganchos/regras/" + existente.ID, regraJSON("Liberação", "adm-a", ""), 422, "VERSAO_OBRIGATORIA", ""},
		{"put com versão velha", "PUT", "/api/ganchos/regras/" + existente.ID, regraJSON("Liberação", "adm-a", `,"versao":1`), 409, "VERSAO_VELHA", ""},
		{"put de regra que não existe", "PUT", "/api/ganchos/regras/00000000-0000-0000-0000-000000000001", regraJSON("Liberação", "adm-a", `,"versao":1`), 404, "REGRA_DESCONHECIDA", ""},
	}
	for _, tt := range tests {
		t.Run(tt.nome, func(t *testing.T) {
			w := amb.pedir(t, tt.metodo, tt.url, tt.corpo)
			resp := corpoDe[respostaDeErro](t, w)
			if w.Code != tt.status || resp.Codigo != tt.codigo || (tt.problema != "" && !resp.temProblema(tt.problema)) {
				t.Fatalf("resposta = %d %s, quer %d %s com %s", w.Code, w.Body, tt.status, tt.codigo, tt.problema)
			}
		})
	}
	if n := len(amb.gravadas(t)); n != 1 {
		t.Fatalf("regras gravadas = %d, quer só a existente", n)
	}
}

func TestGanchosGravaSemUsuario(t *testing.T) {
	amb := novoAmbienteGanchos(t, "", segredoGanchos)
	criada := amb.criar(t, regraJSON("Liberação até 22h", "adm-a", ""))
	if criada.AlteradaPor != "" || criada.Versao != 1 {
		t.Fatalf("criada = %+v, quer versão 1 sem identidade humana", criada)
	}
	var definicao map[string]any
	if err := json.Unmarshal(criada.Definicao, &definicao); err != nil {
		t.Fatal(err)
	}
	if _, temID := definicao["id"]; temID || definicao["nome"] != "Liberação até 22h" {
		t.Fatalf("definição = %v, quer a regra sem id", definicao)
	}
}

func TestGanchosListaPaginadaComDisparos(t *testing.T) {
	amb := novoAmbienteGanchos(t, "", segredoGanchos)
	for _, nome := range []string{"Regra um", "Regra dois", "Regra três"} {
		amb.criar(t, regraJSON(nome, "adm-a", ""))
	}
	todas := amb.gravadas(t)
	disparo := auditoria.Linha{CriadoEm: time.Now(), Origem: ganchos.OrigemConcierge, Evento: "antes_da_ferramenta",
		Gancho: "regra", RegraID: todas[0].ID, RegraVersao: 1, Decisao: "bloquear", Motivo: "Liberação fechada agora.", AdministradoraID: "adm-a"}
	if err := auditoriapg.Gravar(t.Context(), amb.banco, []auditoria.Linha{disparo, disparo}, nil); err != nil {
		t.Fatal(err)
	}

	primeira := corpoDe[paginaDeRegras](t, amb.pedir(t, "GET", "/api/ganchos/regras?administradora=adm-a&limite=2", ""))
	if len(primeira.Regras) != 2 || primeira.Proximo != todas[1].ID || primeira.Regras[0].Disparos7d != 2 || primeira.Regras[1].Disparos7d != 0 {
		t.Fatalf("primeira página = %+v", primeira)
	}
	segunda := corpoDe[paginaDeRegras](t, amb.pedir(t, "GET", "/api/ganchos/regras?administradora=adm-a&limite=2&depois="+primeira.Proximo, ""))
	if len(segunda.Regras) != 1 || segunda.Regras[0].ID != todas[2].ID || segunda.Proximo != "" {
		t.Fatalf("segunda página = %+v", segunda)
	}
	for _, consulta := range []string{"limite=0", "limite=201", "limite=x", "depois=nao-e-id"} {
		if w := amb.pedir(t, "GET", "/api/ganchos/regras?"+consulta, ""); w.Code != http.StatusBadRequest {
			t.Errorf("?%s = %d, quer 400", consulta, w.Code)
		}
	}
}

func TestGanchosVersaoUsaOAlvoDaDefinicaoGravada(t *testing.T) {
	amb := novoAmbienteGanchos(t, "", segredoGanchos)
	definicao := func(condo, extra string) string {
		return strings.Replace(regraJSON("Liberação até 22h", "adm-a", extra), `"administradora":"adm-a"`, `"administradora":"adm-a","condominios":["`+condo+`"]`, 1)
	}
	regra := amb.criar(t, definicao("101", ""))
	if w := amb.alterar(t, regra.ID, definicao("102", `,"versao":1`)); w.Code != http.StatusOK {
		t.Fatalf("mudar alvo = %d %s", w.Code, w.Body)
	}
	base := "/api/ganchos/regras/" + regra.ID + "/versoes/"
	tests := []struct {
		versao string
		quer   int
	}{
		{"1", 200},
		{"2", 200},
		{"9", 404},
		{"zero", 400},
	}
	for _, tt := range tests {
		t.Run("v"+tt.versao, func(t *testing.T) {
			if w := amb.pedir(t, "GET", base+tt.versao, ""); w.Code != tt.quer {
				t.Fatalf("status = %d, quer %d: %s", w.Code, tt.quer, w.Body)
			}
		})
	}
	v1 := corpoDe[map[string]any](t, amb.pedir(t, "GET", base+"1", ""))
	if !strings.Contains(fmt.Sprint(v1["definicao"]), "101") {
		t.Fatalf("versão 1 = %v", v1)
	}
	v2 := corpoDe[map[string]any](t, amb.pedir(t, "GET", base+"2", ""))
	if !strings.Contains(fmt.Sprint(v2["definicao"]), "102") {
		t.Fatalf("versão 2 = %v", v2)
	}
}

func (a ambienteGanchos) exportar(t *testing.T, consulta string) arquivoDeRegras {
	t.Helper()
	w := a.pedir(t, "GET", "/api/ganchos/regras/exportar"+consulta, "")
	if w.Code != http.StatusOK {
		t.Fatalf("exportar = %d %s", w.Code, w.Body)
	}
	return corpoDe[arquivoDeRegras](t, w)
}

func (a ambienteGanchos) importar(t *testing.T, arquivo any) *httptest.ResponseRecorder {
	t.Helper()
	corpo, ok := arquivo.(string)
	if !ok {
		bruto, err := json.Marshal(arquivo)
		if err != nil {
			t.Fatal(err)
		}
		corpo = string(bruto)
	}
	return a.pedir(t, "POST", "/api/ganchos/regras/importar", corpo)
}

func TestGanchosExportarEImportarNumaImplantacaoDedicada(t *testing.T) {
	origem := novoAmbienteGanchos(t, "", segredoGanchos)
	origem.criar(t, regraJSON("Liberação até 22h", "adm-a", ""))
	origem.criar(t, regraJSON("Regra de todos", "", `,"fuso":"America/Manaus"`))
	arquivo := origem.exportar(t, "")
	destino := novoAmbienteGanchos(t, "adm-a", segredoGanchos)

	for rodada := 1; rodada <= 2; rodada++ {
		if w := destino.importar(t, arquivo); w.Code != http.StatusOK {
			t.Fatalf("importar rodada %d = %d %s", rodada, w.Code, w.Body)
		}
	}

	esperadas, importadas := origem.gravadas(t), destino.gravadas(t)
	if len(importadas) != len(esperadas) {
		t.Fatalf("importadas = %d, quer %d", len(importadas), len(esperadas))
	}
	for i, imp := range importadas {
		if imp.ID != esperadas[i].ID || imp.Versao != 2 || imp.AlteradaPor != "" || !jsonIgual(t, imp.Definicao, esperadas[i].Definicao) {
			t.Errorf("regra %d = %+v, quer a mesma de origem na versão 2 (importada duas vezes)", i, imp)
		}
	}
}

// assinado monta um arquivo assinado com o segredo, como a exportação faria.
func assinado(t *testing.T, segredo string, itens ...string) arquivoDeRegras {
	t.Helper()
	return assinadoNoFormato(t, segredo, formatoDasRegras, itens...)
}

func assinadoNoFormato(t *testing.T, segredo, formato string, itens ...string) arquivoDeRegras {
	t.Helper()
	brutos := make([]json.RawMessage, len(itens))
	for i, item := range itens {
		brutos[i] = json.RawMessage(item)
	}
	mac, err := assinar([]byte(segredo), formato, brutos)
	if err != nil {
		t.Fatal(err)
	}
	return arquivoDeRegras{Formato: formato, Regras: brutos, Assinatura: hex.EncodeToString(mac)}
}

func TestGanchosImportarRecusaSemGravarNada(t *testing.T) {
	valida := regraJSON("Liberação até 22h", "adm-a", "")
	invalida := regraJSON(fixos.EscopoDaConversa, "adm-a", "")
	alterada := assinado(t, segredoGanchos, valida)
	alterada.Regras[0] = json.RawMessage(strings.Replace(valida, "fechada", "aberta", 1))
	semAssinatura := assinado(t, segredoGanchos, valida)
	semAssinatura.Assinatura = ""
	mil := make([]string, limiteRegrasImportadas+1)
	for i := range mil {
		mil[i] = valida
	}
	tests := []struct {
		nome, segredoDestino string
		arquivo              any
		status               int
		codigo, problema     string
	}{
		{"regra alterada depois de assinar", segredoGanchos, alterada, 422, "ASSINATURA_INVALIDA", ""},
		{"sem assinatura", segredoGanchos, semAssinatura, 422, "ARQUIVO_NAO_ASSINADO", ""},
		{"assinado com outro segredo", "segredo-de-outra-instalacao", assinado(t, segredoGanchos, valida), 422, "ASSINATURA_INVALIDA", ""},
		{"regra de outra administradora", segredoGanchos, assinado(t, segredoGanchos, valida, regraJSON("Da B", "adm-b", "")), 422, "ALVO_FORA_DA_IMPLANTACAO", "ALVO_FORA_DA_IMPLANTACAO"},
		{"uma inválida cancela todas", segredoGanchos, assinado(t, segredoGanchos, valida, invalida), 422, "REGRA_INVALIDA", "NOME_DE_FIXO"},
		{"mais de mil regras", segredoGanchos, assinado(t, segredoGanchos, mil...), 422, "ARQUIVO_GRANDE_DEMAIS", ""},
		{"mais de 5 MB", segredoGanchos, `{"assinatura":"` + strings.Repeat("a", limiteArquivo) + `"}`, 413, "ARQUIVO_GRANDE_DEMAIS", ""},
		{"formato trocado depois de assinar", segredoGanchos, func() arquivoDeRegras {
			a := assinado(t, segredoGanchos, valida)
			a.Formato = "outro/1"
			return a
		}(), 422, "ASSINATURA_INVALIDA", ""},
		{"formato desconhecido", segredoGanchos, assinadoNoFormato(t, segredoGanchos, "outro/1", valida), 422, "FORMATO_DESCONHECIDO", ""},
	}
	for _, tt := range tests {
		t.Run(tt.nome, func(t *testing.T) {
			destino := novoAmbienteGanchos(t, "adm-a", tt.segredoDestino)
			w := destino.importar(t, tt.arquivo)
			resp := corpoDe[respostaDeErro](t, w)
			if w.Code != tt.status || resp.Codigo != tt.codigo || (tt.problema != "" && !resp.temProblema(tt.problema)) {
				t.Fatalf("resposta = %d %.300s, quer %d %s com %s", w.Code, w.Body, tt.status, tt.codigo, tt.problema)
			}
			if n := len(destino.gravadas(t)); n != 0 {
				t.Fatalf("regras gravadas = %d, quer 0", n)
			}
		})
	}
}

func TestGanchosExportarEImportarSemSegredoRecusam(t *testing.T) {
	amb := novoAmbienteGanchos(t, "", "")
	for _, pedido := range []struct{ metodo, url string }{{"GET", "/api/ganchos/regras/exportar"}, {"POST", "/api/ganchos/regras/importar"}} {
		if w := amb.pedir(t, pedido.metodo, pedido.url, "{}"); w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s = %d, quer 503", pedido.metodo, pedido.url, w.Code)
		}
	}
}

func jsonIgual(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatal(err)
	}
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return string(ja) == string(jb)
}

// Fluxo real da instalação dedicada: a Superlógica tem regras de A, de B e globais; o arquivo
// de A leva as de A e as globais, e a implantação de A importa sem trazer nada de B.
func TestGanchosExportarPorAdministradoraParaAImplantacaoDedicada(t *testing.T) {
	origem := novoAmbienteGanchos(t, "", segredoGanchos)
	daA := origem.criar(t, regraJSON("Liberação até 22h", "adm-a", ""))
	origem.criar(t, regraJSON("Regra da B", "adm-b", ""))
	global := origem.criar(t, regraJSON("Regra de todos", "", ""))
	if n := len(origem.exportar(t, "").Regras); n != 3 {
		t.Fatalf("exportar sem administradora = %d regras, quer 3", n)
	}
	arquivo := origem.exportar(t, "?administradora=adm-a")
	destino := novoAmbienteGanchos(t, "adm-a", segredoGanchos)

	if w := destino.importar(t, arquivo); w.Code != http.StatusOK {
		t.Fatalf("importar = %d %s", w.Code, w.Body)
	}

	got := idsDe(destino.gravadas(t))
	quer := []string{daA.ID, global.ID}
	slices.Sort(quer)
	if !slices.Equal(got, quer) {
		t.Fatalf("importadas = %v, quer só a de A e a global %v", got, quer)
	}
}

// Numa implantação dedicada a exportação é sempre da administradora fixa.
func TestGanchosExportacaoNaImplantacaoDedicadaUsaAFixa(t *testing.T) {
	s := &servidor{implantacao: escopo.Implantacao{AdministradoraFixa: "adm-a"}}
	r := httptest.NewRequest("GET", "/api/ganchos/regras/exportar?administradora=adm-b", nil)
	if adm, err := s.administradoraDaExportacao(r); err != nil || adm != "adm-a" {
		t.Fatalf("administradora = %q, %v; quer adm-a", adm, err)
	}
}

// O admin da Superlógica entra: o modelo de acesso o permite na administradora fixa
// (acesso_test: "admin superlogica permitido em A com fixa A"), e ele ainda precisa do
// arquivo assinado.
func TestGanchosImportarNaImplantacaoDedicada(t *testing.T) {
	destino := novoAmbienteGanchos(t, "adm-a", segredoGanchos)
	arquivo := assinado(t, segredoGanchos, regraJSON("Liberação até 22h", "adm-a", ""))
	if w := destino.importar(t, arquivo); w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
}

// A implantação dedicada aceita regra global na importação, então o histórico dela é visível
// lá para quem tem ganchos.historico na administradora fixa.
func TestGanchosVersaoDeRegraGlobalNaImplantacaoDedicada(t *testing.T) {
	destino := novoAmbienteGanchos(t, "adm-a", segredoGanchos)
	if w := destino.importar(t, assinado(t, segredoGanchos, regraJSON("Regra de todos", "", ""))); w.Code != http.StatusOK {
		t.Fatalf("importar = %d %s", w.Code, w.Body)
	}
	url := "/api/ganchos/regras/" + destino.gravadas(t)[0].ID + "/versoes/1"
	if w := destino.pedir(t, "GET", url, ""); w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
}
