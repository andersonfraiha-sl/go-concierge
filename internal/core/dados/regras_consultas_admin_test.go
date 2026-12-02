package dados

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"go-concierge/internal/core/administracao/regras"
	"go-concierge/internal/core/banco/bancotest"
	auditoriapg "go-concierge/internal/core/dados/postgres/auditoria"
	"go-concierge/internal/escopo"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/ganchos"
	"go-concierge/internal/harness/ganchos/auditoria"
	"go-concierge/internal/identidade"
)

func TestRegrasAdministrativasAnonimasValidamAlvosEVersoes(t *testing.T) {
	b := bancotest.Novo(t)
	autoridade, err := identidade.NovaAutoridade()
	if err != nil {
		t.Fatal(err)
	}
	ops := NovasOperacoesAdministrativas(autoridade.Verificador(), escopo.Implantacao{})
	servidor, runtime, _, err := IniciarConfigurado(Config{Turno: gravadorFunc(nil), AdministracaoPrivada: ops, Regras: regras.NovoPostgres(b.Ent)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = servidor.Fechar(context.Background()) })
	api := NovasRegrasAdministrativas(servidor.ClienteAdministrativo(), runtime)
	r := regras.RegraGravada{ID: uuid.NewString(), Nome: "teste HTTP", Evento: ganchos.EventoMensagemRecebida, AdministradoraID: "empresa", Condominios: []string{"42"}, Ativa: true, AlteradaPor: "não confiar"}
	r.Definicao, err = json.Marshal(map[string]any{"nome": r.Nome, "evento": r.Evento, "alvo": regras.Alvo{Administradora: r.AdministradoraID, Condominios: r.Condominios}, "ativa": r.Ativa})
	if err != nil {
		t.Fatal(err)
	}
	salva, err := api.Salvar(t.Context(), r, 0)
	if err != nil || salva.Versao != 1 || salva.AlteradaPor != "" {
		t.Fatalf("criação: %+v %v", salva, err)
	}
	if _, err := api.Salvar(t.Context(), r, 0); !errors.Is(err, regras.ErrVersaoVelha) {
		t.Fatalf("versão antiga: %v", err)
	}
	invalida := r
	invalida.Condominios = []string{"43"}
	if _, err := api.Salvar(t.Context(), invalida, 1); !errors.Is(err, atende.ErrEscopoSessao) {
		t.Fatalf("definição divergente: %v", err)
	}
	if _, err := NovasRegrasAdministrativas(runtime).Ler(t.Context(), r.ID); err == nil {
		t.Fatal("runtime leu regra administrativa")
	}
}

func TestConsultasAuditoriaRestringemEmpresaCursorEContagem(t *testing.T) {
	b := bancotest.Novo(t)
	autoridade, err := identidade.NovaAutoridade()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Pool.Exec(t.Context(), `INSERT INTO channels(id,company_id,condo_id,channel_type,provider,endpoint_identifier,feature_mode,enabled,root_agent,updated_at) VALUES ('10000000-0000-0000-0000-000000000001','empresa-a',42,'WEB','test','a','INHERIT',true,'root',now()),('10000000-0000-0000-0000-000000000002','empresa-b',42,'WEB','test','b','INHERIT',true,'root',now())`); err != nil {
		t.Fatal(err)
	}
	servidor, runtime, _, err := IniciarConfigurado(Config{Turno: gravadorFunc(nil), AdministracaoPrivada: NovasOperacoesAdministrativas(autoridade.Verificador(), escopo.Implantacao{}), Consultas: NovasConsultasPostgres(b, nil)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = servidor.Fechar(context.Background()) })
	agora := time.Now().UTC().Add(-time.Minute)
	regra := uuid.NewString()
	linhas := []auditoria.Linha{}
	for _, empresa := range []string{"empresa-a", "empresa-a", "empresa-b"} {
		linhas = append(linhas, auditoria.Linha{CriadoEm: agora, Origem: ganchos.OrigemConcierge, Evento: string(ganchos.EventoAntesDeResponder), Gancho: "teste", Decisao: "bloquear", Motivo: "teste", AdministradoraID: empresa, CondominioID: "42", Protocolo: "protocolo", RegraID: regra, RegraVersao: 1})
	}
	if err := auditoriapg.Gravar(t.Context(), b, linhas, nil); err != nil {
		t.Fatal(err)
	}
	api := NovasConsultas(servidor.ClienteAdministrativo())
	f := auditoriapg.Filtro{Desde: agora.Add(-time.Hour), Ate: agora.Add(time.Hour), AdministradoraID: "empresa-a", CondominioID: "42"}
	primeira, cursor, err := api.Historico(t.Context(), f, nil, 1)
	if err != nil || len(primeira) != 1 || cursor == nil || primeira[0].AdministradoraID != "empresa-a" || primeira[0].Protocolo != "" {
		t.Fatalf("primeira página: %+v %v", primeira, err)
	}
	segunda, proximo, err := api.Historico(t.Context(), f, cursor, 1)
	if err != nil || len(segunda) != 1 || proximo != nil || segunda[0].ID == primeira[0].ID || segunda[0].AdministradoraID != "empresa-a" || segunda[0].Protocolo != "" {
		t.Fatalf("segunda página: %+v %v", segunda, err)
	}
	contagem, err := api.DisparosDaEmpresa(t.Context(), "empresa-a", agora.Add(-time.Hour), []string{regra})
	if err != nil || contagem[regra] != 2 {
		t.Fatalf("contagem empresa-a: %+v %v", contagem, err)
	}
	contagem, err = api.DisparosDaEmpresa(t.Context(), "empresa-b", agora.Add(-time.Hour), []string{regra})
	if err != nil || contagem[regra] != 1 {
		t.Fatalf("contagem empresa-b: %+v %v", contagem, err)
	}
	semEmpresa := f
	semEmpresa.AdministradoraID = ""
	if _, _, err := api.Historico(t.Context(), semEmpresa, nil, 1); !errors.Is(err, atende.ErrEscopoSessao) {
		t.Fatalf("empresa ausente: %v", err)
	}
	if _, err := api.DisparosDaEmpresa(t.Context(), "empresa-inexistente", agora.Add(-time.Hour), []string{regra}); !errors.Is(err, atende.ErrEscopoSessao) {
		t.Fatalf("empresa desconhecida: %v", err)
	}
	if _, _, err := NovasConsultas(runtime).Historico(t.Context(), f, nil, 1); err == nil {
		t.Fatal("token runtime acessou auditoria")
	}
	if _, _, err := NovasConsultas(servidor.ClienteIntegracao()).Historico(t.Context(), f, nil, 1); err == nil {
		t.Fatal("token integração acessou auditoria")
	}
	fixo, _, _, err := IniciarConfigurado(Config{Turno: gravadorFunc(nil), AdministracaoPrivada: NovasOperacoesAdministrativas(autoridade.Verificador(), escopo.Implantacao{AdministradoraFixa: "empresa-a"}), Consultas: NovasConsultasPostgres(b, nil)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fixo.Fechar(context.Background()) })
	outro := f
	outro.AdministradoraID = "empresa-b"
	if _, _, err := NovasConsultas(fixo.ClienteAdministrativo()).Historico(t.Context(), outro, nil, 1); !errors.Is(err, atende.ErrEscopoSessao) {
		t.Fatalf("empresa fora da implantação: %v", err)
	}
}

func TestTransporteDadosRejeitaDestinoExternoAntesDeEnviar(t *testing.T) {
	for _, destino := range []string{"http://externo.invalid:8090/dados", "https://127.0.0.1:8090/dados", "http://usuario:segredo@127.0.0.1:8090/dados", "http://127.0.0.1/dados"} {
		_, enviada, err := requisitarJSON(t.Context(), &http.Client{}, destino, "credencial", struct{}{}, &struct{}{}, 1024, 1024, time.Second)
		if err == nil || enviada {
			t.Fatalf("destino indevido chegou ao transporte: %s %v", destino, err)
		}
	}
}
