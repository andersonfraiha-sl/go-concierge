package conciergeapi

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"go-concierge/internal/core/banco/bancotest"
	"go-concierge/internal/core/catalogo"
)

func TestBootstrapAtendeDevSemeiaCanalECasosNaPrimeiraCriacao(t *testing.T) {
	db := bancotest.Novo(t)
	for _, id := range []string{"caso_a", "caso_b"} {
		caminho := "agentes/concierge/agentes/" + id + "/caso.yaml"
		_, err := db.Pool.Exec(t.Context(), `INSERT INTO catalog_files(path,content,sha256,updated_at) VALUES($1,'','sha',now())`, caminho)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Pool.Exec(t.Context(), `INSERT INTO use_cases(id,file_path,agent_path,name,summary,visibility,source_sha256,updated_at) VALUES($1,$2,'agentes/concierge',$1,'resumo','private','sha',now())`, id, caminho)
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg := configBootstrapDev{CompanyID: "empresa-opaca/9", Tenant: "tenant-dev", Telefone: "5511999999999", Agente: "agentes/concierge", APIBaseURL: "https://atende.test/v2", APIKey: "api-key-test", WebhookSecret: "webhook-secret-test", GruviCompany: "gruvi-explicita", NexusAccount: "account-explicita"}
	if err := semearBootstrapDevAtende(t.Context(), "dev", true, db, cfg); err != nil {
		t.Fatal(err)
	}
	var channelID uuid.UUID
	var company string
	var condo *int
	var name, apiKey, webhookSecret, account, gruviCompany string
	err := db.Pool.QueryRow(t.Context(), `SELECT id,company_id,condo_id,name,api_key,webhook_secret,config_jsonb->>'nexus_account_id',config_jsonb->>'gruvi_company_id' FROM channels WHERE provider='ATENDE' AND channel_type='WHATSAPP' AND external_channel_id=$1 AND endpoint_identifier=$2`, cfg.Tenant, cfg.Telefone).Scan(&channelID, &company, &condo, &name, &apiKey, &webhookSecret, &account, &gruviCompany)
	if err != nil {
		t.Fatal(err)
	}
	if channelID == uuid.Nil || company != cfg.CompanyID || condo != nil || name != "Atende" || apiKey != cfg.APIKey || webhookSecret != cfg.WebhookSecret || account != cfg.NexusAccount || gruviCompany != cfg.GruviCompany {
		t.Fatalf("canal sem os valores explícitos esperados: id=%s company=%q condo=%v name=%q", channelID, company, condo, name)
	}
	var ativacoes, habilitadas, disponiveis, semRestricao int
	err = db.Pool.QueryRow(t.Context(), `SELECT count(*),count(*) FILTER (WHERE enabled),count(*) FILTER (WHERE default_available),count(*) FILTER (WHERE cardinality(roles)=0) FROM company_use_cases WHERE company_id=$1`, cfg.CompanyID).Scan(&ativacoes, &habilitadas, &disponiveis, &semRestricao)
	if err != nil {
		t.Fatal(err)
	}
	if ativacoes != 2 || habilitadas != 2 || disponiveis != 2 || semRestricao != 2 {
		t.Fatalf("ativações iniciais incorretas: total=%d habilitadas=%d disponíveis=%d roles vazios=%d", ativacoes, habilitadas, disponiveis, semRestricao)
	}
}

func TestImportacaoSeletivaDeBoletoPreservaEmpresaEPreparaEmpresaNova(t *testing.T) {
	db := bancotest.Novo(t)
	pg := catalogo.NovoPostgres(db.Ent)
	raiz := filepath.Join("..", "..", "..", "..", "seeds", "catalogo")
	arquivos, err := catalogo.LerDisco(raiz)
	if err != nil {
		t.Fatal(err)
	}
	const prefixo = "agentes/concierge/agentes/boleto/"
	const router = "agentes/concierge/routers/rotas.md"
	var anterior []catalogo.Arquivo
	staging := t.TempDir()
	for _, arquivo := range arquivos {
		if strings.HasPrefix(arquivo.Caminho, prefixo) {
			gravarArquivo(t, staging, arquivo.Caminho, string(arquivo.Conteudo))
			continue
		}
		if arquivo.Caminho == router {
			arquivo.Conteudo = []byte("roteador personalizado")
		}
		anterior = append(anterior, arquivo)
	}
	if _, err := pg.Substituir(t.Context(), anterior); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(t.Context(), `INSERT INTO company_use_cases(id,company_id,use_case_id,enabled,default_available,roles,updated_at) VALUES($1,'empresa-existente','encomendas',false,false,ARRAY['operator'],now())`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, err := substituirCatalogo(t.Context(), pg, staging); err != nil {
		t.Fatal(err)
	}
	var conteudo []byte
	if err := db.Pool.QueryRow(t.Context(), `SELECT content FROM catalog_files WHERE path=$1`, router).Scan(&conteudo); err != nil || string(conteudo) != "roteador personalizado" {
		t.Fatalf("roteador personalizado: %q, erro=%v", conteudo, err)
	}
	var visibilidade string
	if err := db.Pool.QueryRow(t.Context(), `SELECT visibility FROM use_cases WHERE id='boleto'`).Scan(&visibilidade); err != nil || visibilidade != "private" {
		t.Fatalf("visibilidade de boleto=%q erro=%v", visibilidade, err)
	}
	var ativos int
	if err := db.Pool.QueryRow(t.Context(), `SELECT count(*) FROM company_use_cases WHERE company_id='empresa-existente' AND use_case_id='boleto'`).Scan(&ativos); err != nil || ativos != 0 {
		t.Fatalf("boleto ativado automaticamente na empresa existente: %d, erro=%v", ativos, err)
	}
	for range 2 {
		if _, err := db.Pool.Exec(t.Context(), `INSERT INTO company_use_cases(id,company_id,use_case_id,enabled,default_available,roles,updated_at) SELECT $1,'empresa-existente',id,true,true,'{}'::text[],now() FROM use_cases WHERE id='boleto' ON CONFLICT (company_id,use_case_id) DO NOTHING`, uuid.New()); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Pool.QueryRow(t.Context(), `SELECT count(*) FROM company_use_cases WHERE company_id='empresa-existente' AND use_case_id='boleto' AND enabled AND default_available`).Scan(&ativos); err != nil || ativos != 1 {
		t.Fatalf("ativação explícita de boleto: %d, erro=%v", ativos, err)
	}
	var enabled, disponivel bool
	var roles []string
	if err := db.Pool.QueryRow(t.Context(), `SELECT enabled,default_available,roles FROM company_use_cases WHERE company_id='empresa-existente' AND use_case_id='encomendas'`).Scan(&enabled, &disponivel, &roles); err != nil || enabled || disponivel || !slices.Equal(roles, []string{"operator"}) {
		t.Fatalf("configuração anterior alterada: enabled=%v disponivel=%v roles=%v erro=%v", enabled, disponivel, roles, err)
	}
	cfg := configBootstrapDev{CompanyID: "empresa-nova", Tenant: "tenant-novo", Telefone: "5511999999999", APIBaseURL: "https://atende.test/v2", APIKey: "ficticia", WebhookSecret: "ficticio"}
	if err := semearBootstrapDevAtende(t.Context(), "dev", true, db, cfg); err != nil {
		t.Fatal(err)
	}
	if err := db.Pool.QueryRow(t.Context(), `SELECT count(*) FROM company_use_cases WHERE company_id=$1 AND use_case_id='boleto' AND enabled AND default_available`, cfg.CompanyID).Scan(&ativos); err != nil || ativos != 1 {
		t.Fatalf("boleto da empresa nova: %d, erro=%v", ativos, err)
	}
}

func TestBootstrapAtendeDevReinicioPreservaAlteracoesERemocoes(t *testing.T) {
	db := bancotest.Novo(t)
	for _, id := range []string{"caso_a", "caso_b"} {
		caminho := "agentes/concierge/agentes/" + id + "/caso.yaml"
		_, err := db.Pool.Exec(t.Context(), `INSERT INTO catalog_files(path,content,sha256,updated_at) VALUES($1,'','sha',now())`, caminho)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Pool.Exec(t.Context(), `INSERT INTO use_cases(id,file_path,agent_path,name,summary,visibility,source_sha256,updated_at) VALUES($1,$2,'agentes/concierge',$1,'resumo','private','sha',now())`, id, caminho)
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg := configBootstrapDev{CompanyID: "empresa-dev", Tenant: "tenant-dev", Telefone: "5511999999999", APIBaseURL: "https://atende.test/v2", APIKey: "seed-key", WebhookSecret: "seed-secret"}
	if err := semearBootstrapDevAtende(t.Context(), "dev", true, db, cfg); err != nil {
		t.Fatal(err)
	}
	var channelID, casoMantido uuid.UUID
	var casoRemovido uuid.UUID
	if err := db.Pool.QueryRow(t.Context(), `SELECT id FROM channels WHERE company_id=$1`, cfg.CompanyID).Scan(&channelID); err != nil {
		t.Fatal(err)
	}
	if err := db.Pool.QueryRow(t.Context(), `SELECT id FROM company_use_cases WHERE company_id=$1 AND use_case_id='caso_a'`, cfg.CompanyID).Scan(&casoMantido); err != nil {
		t.Fatal(err)
	}
	if err := db.Pool.QueryRow(t.Context(), `SELECT id FROM company_use_cases WHERE company_id=$1 AND use_case_id='caso_b'`, cfg.CompanyID).Scan(&casoRemovido); err != nil {
		t.Fatal(err)
	}
	_, err := db.Pool.Exec(t.Context(), `UPDATE channels SET enabled=false,api_key='sql-key',webhook_secret='sql-secret' WHERE id=$1`, channelID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Pool.Exec(t.Context(), `UPDATE company_use_cases SET enabled=false,default_available=false,roles=ARRAY['operator'] WHERE id=$1`, casoMantido)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Pool.Exec(t.Context(), `DELETE FROM company_use_cases WHERE id=$1`, casoRemovido)
	if err != nil {
		t.Fatal(err)
	}
	overrideID := uuid.New()
	_, err = db.Pool.Exec(t.Context(), `INSERT INTO channel_use_cases(id,company_id,channel_id,company_use_case_id,enabled,updated_at) VALUES($1,$2,$3,$4,false,now())`, overrideID, cfg.CompanyID, channelID, casoMantido)
	if err != nil {
		t.Fatal(err)
	}
	cfg.APIKey, cfg.WebhookSecret = "new-key", "new-secret"
	if err := semearBootstrapDevAtende(t.Context(), "dev", true, db, cfg); err != nil {
		t.Fatal(err)
	}
	var habilitado bool
	var apiKey, webhookSecret string
	if err := db.Pool.QueryRow(t.Context(), `SELECT enabled,api_key,webhook_secret FROM channels WHERE id=$1`, channelID).Scan(&habilitado, &apiKey, &webhookSecret); err != nil {
		t.Fatal(err)
	}
	if habilitado || apiKey != "sql-key" || webhookSecret != "sql-secret" {
		t.Fatalf("canal gerenciado por SQL foi alterado: enabled=%v", habilitado)
	}
	var enabled, defaultAvailable bool
	var roles []string
	if err := db.Pool.QueryRow(t.Context(), `SELECT enabled,default_available,roles FROM company_use_cases WHERE id=$1`, casoMantido).Scan(&enabled, &defaultAvailable, &roles); err != nil {
		t.Fatal(err)
	}
	if enabled || defaultAvailable || len(roles) != 1 || roles[0] != "operator" {
		t.Fatalf("configuração empresarial gerenciada por SQL foi alterada: enabled=%v default=%v roles=%v", enabled, defaultAvailable, roles)
	}
	var count int
	if err := db.Pool.QueryRow(t.Context(), `SELECT count(*) FROM company_use_cases WHERE company_id=$1`, cfg.CompanyID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("ativação removida foi restaurada ou dados duplicados: count=%d", count)
	}
	var overrideEnabled bool
	if err := db.Pool.QueryRow(t.Context(), `SELECT enabled FROM channel_use_cases WHERE id=$1`, overrideID).Scan(&overrideEnabled); err != nil {
		t.Fatal(err)
	}
	if overrideEnabled {
		t.Fatal("override gerenciado por SQL foi alterado")
	}
}

func TestBootstrapAtendeDevSegundoCanalNaoRestauraAtivacaoDaEmpresa(t *testing.T) {
	db := bancotest.Novo(t)
	for _, id := range []string{"caso_a", "caso_b"} {
		caminho := "agentes/concierge/agentes/" + id + "/caso.yaml"
		_, err := db.Pool.Exec(t.Context(), `INSERT INTO catalog_files(path,content,sha256,updated_at) VALUES($1,'','sha',now())`, caminho)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Pool.Exec(t.Context(), `INSERT INTO use_cases(id,file_path,agent_path,name,summary,visibility,source_sha256,updated_at) VALUES($1,$2,'agentes/concierge',$1,'resumo','private','sha',now())`, id, caminho)
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg := configBootstrapDev{CompanyID: "empresa-dev", Tenant: "tenant-dev", Telefone: "5511999999999", APIBaseURL: "https://atende.test/v2", APIKey: "seed-key", WebhookSecret: "seed-secret"}
	if err := semearBootstrapDevAtende(t.Context(), "dev", true, db, cfg); err != nil {
		t.Fatal(err)
	}
	_, err := db.Pool.Exec(t.Context(), `DELETE FROM company_use_cases WHERE company_id=$1 AND use_case_id='caso_a'`, cfg.CompanyID)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Tenant = "tenant-dev-2"
	cfg.Telefone = "(11) 98888-7777"
	if err := semearBootstrapDevAtende(t.Context(), "dev", true, db, cfg); err != nil {
		t.Fatal(err)
	}
	var endpoint string
	if err := db.Pool.QueryRow(t.Context(), `SELECT endpoint_identifier FROM channels WHERE company_id=$1 AND external_channel_id=$2`, cfg.CompanyID, cfg.Tenant).Scan(&endpoint); err != nil {
		t.Fatal(err)
	}
	if endpoint != "5511988887777" {
		t.Fatalf("telefone não foi normalizado pelo runtime: %q", endpoint)
	}
	var count int
	if err := db.Pool.QueryRow(t.Context(), `SELECT count(*) FROM company_use_cases WHERE company_id=$1 AND use_case_id='caso_a'`, cfg.CompanyID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("segundo canal restaurou ativação removida da empresa: count=%d", count)
	}
}

func TestBootstrapAtendeDevExigeEmpresaEnaoExpõeSegredos(t *testing.T) {
	db := bancotest.Novo(t)
	cfg := configBootstrapDev{Tenant: "tenant-dev", Telefone: "5511999999999", APIBaseURL: "https://atende.test/v2", APIKey: "api-key-secreto", WebhookSecret: "webhook-secreto"}
	err := semearBootstrapDevAtende(t.Context(), "dev", true, db, cfg)
	if err == nil || !strings.Contains(err.Error(), "NEXUS_COMPANY_ID") {
		t.Fatalf("esperava erro claro para NEXUS_COMPANY_ID ausente; recebido %v", err)
	}
	if strings.Contains(err.Error(), cfg.APIKey) || strings.Contains(err.Error(), cfg.WebhookSecret) {
		t.Fatal("erro do bootstrap expôs credencial")
	}
	var count int
	if err := db.Pool.QueryRow(t.Context(), `SELECT count(*) FROM channels`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("canal cadastrado sem empresa explícita: count=%d", count)
	}
}

func TestBootstrapAtendeDevNaoSemeiaForaDeDev(t *testing.T) {
	db := bancotest.Novo(t)
	err := semearBootstrapDevAtende(t.Context(), "prd", true, db, configBootstrapDev{})
	if err != nil {
		t.Fatal(err)
	}
	var channels, companyUseCases int
	if err := db.Pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM channels),(SELECT count(*) FROM company_use_cases)`).Scan(&channels, &companyUseCases); err != nil {
		t.Fatal(err)
	}
	if channels != 0 || companyUseCases != 0 {
		t.Fatalf("seed ocorreu fora de dev: channels=%d company_use_cases=%d", channels, companyUseCases)
	}
}

func TestBootstrapCatalogoRealNoBancoVazioEReinicio(t *testing.T) {
	db := bancotest.Novo(t)
	raiz := filepath.Join("..", "..", "..", "..", "seeds", "catalogo")
	if _, err := abrirCatalogo(raiz, db); err != nil {
		t.Fatal(err)
	}
	cfg := configBootstrapDev{CompanyID: "empresa-seed", Tenant: "tenant-seed", Telefone: "5511999999999", APIBaseURL: "https://atende.test/v2", APIKey: "seed", WebhookSecret: "seed"}
	if err := semearBootstrapDevAtende(t.Context(), "dev", true, db, cfg); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Pool.Query(t.Context(), `SELECT u.id, c.enabled FROM use_cases u JOIN company_use_cases c ON c.use_case_id=u.id WHERE c.company_id=$1 ORDER BY u.id`, cfg.CompanyID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		var enabled bool
		if err := rows.Scan(&id, &enabled); err != nil {
			t.Fatal(err)
		}
		if !enabled {
			t.Fatalf("caso %s desativado", id)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if !slices.Equal(ids, []string{"boleto", "codigo_retirada", "encomendas", "liberacao_visitante", "listar_unidade"}) {
		t.Fatalf("casos habilitados: %v", ids)
	}
	var total int
	if err := db.Pool.QueryRow(t.Context(), `SELECT count(*) FROM use_cases`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 5 {
		t.Fatalf("total de casos: %d", total)
	}
	pg := catalogo.NovoPostgres(db.Ent)
	const caminho = "agentes/concierge/persona.md"
	if _, err := pg.Substituir(t.Context(), []catalogo.Arquivo{{Caminho: caminho, Conteudo: []byte("edição no banco")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(t.Context(), `UPDATE company_use_cases SET enabled=false WHERE company_id=$1 AND use_case_id='encomendas'`, cfg.CompanyID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(t.Context(), `DELETE FROM company_use_cases WHERE company_id=$1 AND use_case_id='codigo_retirada'`, cfg.CompanyID); err != nil {
		t.Fatal(err)
	}
	cat, err := abrirCatalogo(raiz, db)
	if err != nil {
		t.Fatal(err)
	}
	if err := semearBootstrapDevAtende(t.Context(), "dev", true, db, cfg); err != nil {
		t.Fatal(err)
	}
	persona, err := cat.LerArquivo("agentes/concierge", "persona.md")
	if err != nil || string(persona) != "edição no banco" {
		t.Fatalf("edição perdida: %q, %v", persona, err)
	}
	var enabled bool
	if err := db.Pool.QueryRow(t.Context(), `SELECT enabled FROM company_use_cases WHERE company_id=$1 AND use_case_id='encomendas'`, cfg.CompanyID).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("caso desativado foi reativado")
	}
	if err := db.Pool.QueryRow(t.Context(), `SELECT count(*) FROM company_use_cases WHERE company_id=$1 AND use_case_id='codigo_retirada'`, cfg.CompanyID).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 0 {
		t.Fatal("caso removido foi restaurado")
	}
}
