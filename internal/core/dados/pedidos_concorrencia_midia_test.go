package dados

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go-concierge/internal/core/banco/bancotest"
	canaispg "go-concierge/internal/core/dados/postgres/canais"
	sessoespg "go-concierge/internal/core/dados/postgres/sessoes"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/pedidos"
)

func TestCarteiraCASConcorrenciaEChegadaTardia(t *testing.T) {
	b := bancotest.Novo(t)
	r, contato, cart := registroValido(t)
	segundoCanal := uuid.New()
	canalEmpresa := uuid.New()
	for _, id := range []uuid.UUID{r.ChannelID, segundoCanal} {
		if _, err := b.Pool.Exec(t.Context(), `INSERT INTO channels(id,company_id,condo_id,channel_type,provider,endpoint_identifier,feature_mode,enabled,root_agent,updated_at) VALUES($1,$2,$3,'WEB','test',$4,'INHERIT',true,'root',now())`, id, r.CompanyID, r.CondoID, id.String()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Pool.Exec(t.Context(), `INSERT INTO channels(id,company_id,condo_id,channel_type,provider,endpoint_identifier,feature_mode,enabled,root_agent,updated_at) VALUES($1,$2,NULL,'WEB','test',$3,'INHERIT',true,'root',now())`, canalEmpresa, r.CompanyID, canalEmpresa.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Pool.Exec(t.Context(), `INSERT INTO catalog_files(path,content,sha256,updated_at) VALUES('agentes/test/caso.yaml','','test',now()); INSERT INTO use_cases(id,file_path,agent_path,name,summary,visibility,source_sha256,updated_at) VALUES('reserva','agentes/test/caso.yaml','agentes/test','Reserva','','PUBLIC','test',now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Pool.Exec(t.Context(), `INSERT INTO company_use_cases(id,company_id,use_case_id,enabled,default_available,updated_at) VALUES($1,$2,'reserva',true,true,now())`, uuid.New(), r.CompanyID); err != nil {
		t.Fatal(err)
	}
	servidor, cliente, _, err := IniciarComDados(NovoGravadorPostgres(b), canaispg.NovoPostgres(b.Pool), sessoespg.NovoSessaoPostgres(b), NovasMemoriasPostgres(b), NovosPedidosPostgres(b))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = servidor.Fechar(context.Background()) })
	store := NovosPedidos(cliente)
	ctxA := atende.ComEscopoSessao(t.Context(), r.CompanyID, r.ChannelID)
	ctxB := atende.ComEscopoSessao(t.Context(), r.CompanyID, segundoCanal)
	ctxEmpresa := atende.ComEscopoSessao(t.Context(), r.CompanyID, canalEmpresa)
	contatoEmpresa := contato
	contatoEmpresa.CondoID = nil
	agora := time.Now()
	chave := "P-CAS:envio"
	cart.Pedidos = []*pedidos.Pedido{{Protocolo: "P-CAS", Caso: "reserva", Estado: pedidos.Coletando, CondoID: contato.CondoID, CriadoEm: agora, AtualizadoEm: agora, Valores: map[string]any{}, Fluxo: &pedidos.EstadoFluxo{Entregas: map[string]string{chave: "pendente"}}}}
	if err := store.Gravar(ctxA, contato, cart); err != nil {
		t.Fatal(err)
	}
	a, err := store.Ler(ctxA, contato)
	if err != nil {
		t.Fatal(err)
	}
	bCart, err := store.Ler(ctxB, contato)
	if err != nil {
		t.Fatal(err)
	}
	carteiraEmpresa, err := store.Ler(ctxEmpresa, contatoEmpresa)
	if err != nil || carteiraEmpresa.Revisao == nil || *carteiraEmpresa.Revisao != *a.Revisao || len(carteiraEmpresa.Pedidos) != 1 {
		t.Fatalf("escopo empresarial: %+v, %v", carteiraEmpresa, err)
	}
	if a.Revisao == nil || bCart.Revisao == nil || *a.Revisao != *bCart.Revisao {
		t.Fatal("leitura sem revisão consistente")
	}
	a.Pedidos[0].Valores["concorrente"] = "a"
	bCart.Pedidos[0].Valores["concorrente"] = "b"
	var wg sync.WaitGroup
	resultados := make(chan error, 2)
	for _, item := range []struct {
		ctx  context.Context
		cart pedidos.Carteira
	}{{ctxA, a}, {ctxB, bCart}} {
		wg.Add(1)
		go func() { defer wg.Done(); resultados <- store.Gravar(item.ctx, contato, item.cart) }()
	}
	wg.Wait()
	close(resultados)
	sucessos, conflitos := 0, 0
	for err := range resultados {
		if err == nil {
			sucessos++
		} else if errors.Is(err, pedidos.ErrRevisaoConflitante) {
			conflitos++
		} else {
			t.Fatalf("erro inesperado: %v", err)
		}
	}
	if sucessos != 1 || conflitos != 1 {
		t.Fatalf("sucessos=%d conflitos=%d", sucessos, conflitos)
	}
	reservado, err := store.ReservarEntrega(ctxA, contato, "P-CAS", chave)
	if err != nil || !reservado {
		t.Fatalf("reserva: %v %v", reservado, err)
	}
	tardia, err := store.Ler(ctxA, contato)
	if err != nil {
		t.Fatal(err)
	}
	atual, err := store.Ler(ctxB, contato)
	if err != nil {
		t.Fatal(err)
	}
	if err := pedidos.RegistrarEntrega(atual.Pedidos[0], chave, "incerta"); err != nil {
		t.Fatal(err)
	}
	atual.Pedidos[0].Fluxo.Esperando = true
	if err := store.Gravar(ctxB, contato, atual); err != nil {
		t.Fatal(err)
	}
	if err := pedidos.RegistrarEntrega(tardia.Pedidos[0], chave, "enviada"); err != nil {
		t.Fatal(err)
	}
	if err := store.Gravar(ctxA, contato, tardia); !errors.Is(err, pedidos.ErrRevisaoConflitante) {
		t.Fatalf("resultado obsoleto aceito: %v", err)
	}
	atual, err = store.Ler(ctxA, contato)
	if err != nil {
		t.Fatal(err)
	}
	if err := pedidos.RegistrarEntrega(atual.Pedidos[0], chave, "enviada"); err != nil {
		t.Fatal(err)
	}
	if err := store.Gravar(ctxA, contato, atual); err != nil {
		t.Fatal(err)
	}
	final, err := store.Ler(ctxB, contato)
	if err != nil {
		t.Fatal(err)
	}
	fluxo := final.Pedidos[0].Fluxo
	if !fluxo.Esperando || fluxo.Entregas[chave] != "incerta" || fluxo.EvidenciasTardias[chave] != "enviada" {
		t.Fatalf("resultado tardio regrediu o fluxo: %+v", fluxo)
	}
	semRevisao := final
	semRevisao.Revisao = nil
	semRevisao.Pedidos = nil
	if err := store.Gravar(ctxB, contato, semRevisao); !errors.Is(err, pedidos.ErrRevisaoConflitante) {
		t.Fatalf("escrita legada obsoleta alterou mídia: %v", err)
	}
	if _, err := store.ReservarEntrega(ctxB, contato, "P-CAS", chave); err == nil {
		t.Fatal("segunda reserva ativa foi aceita")
	}
	chaveRecuperacao := "P-CAS:recuperacao"
	final.Pedidos[0].Fluxo.Entregas[chaveRecuperacao] = "pendente"
	if err := store.Gravar(ctxA, contato, final); err != nil {
		t.Fatal(err)
	}
	anteriorAoResultado, err := store.Ler(ctxA, contato)
	if err != nil {
		t.Fatal(err)
	}
	reservada, err := store.ReservarEntrega(ctxEmpresa, contatoEmpresa, "P-CAS", chaveRecuperacao)
	if err != nil || !reservada {
		t.Fatalf("reserva de recuperação: %v, %v", reservada, err)
	}
	if _, err := store.RegistrarResultadoEntrega(ctxEmpresa, contatoEmpresa, "P-CAS", chaveRecuperacao, "incerta"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RegistrarResultadoEntrega(ctxEmpresa, contatoEmpresa, "P-CAS", chaveRecuperacao, "enviada"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RegistrarResultadoEntrega(ctxEmpresa, contatoEmpresa, "P-CAS", chaveRecuperacao, "incerta"); err != nil {
		t.Fatal(err)
	}
	if err := store.Gravar(ctxA, contato, anteriorAoResultado); !errors.Is(err, pedidos.ErrRevisaoConflitante) {
		t.Fatalf("carteira anterior ao resultado foi aceita: %v", err)
	}
	store = NovosPedidos(cliente)
	recuperada, err := store.Ler(ctxB, contato)
	if err != nil || recuperada.Pedidos[0].Fluxo.Entregas[chaveRecuperacao] != "enviada" {
		t.Fatalf("resultado durável não recuperado: %+v, %v", recuperada, err)
	}
	if err := store.Gravar(ctxB, contato, recuperada); err != nil {
		t.Fatal(err)
	}
	obsoleta, err := store.Ler(ctxA, contato)
	if err != nil {
		t.Fatal(err)
	}
	avancada, err := store.Ler(ctxB, contato)
	if err != nil {
		t.Fatal(err)
	}
	avancada.Pedidos[0].Valores["lote"] = "novo"
	if err := store.Gravar(ctxB, contato, avancada); err != nil {
		t.Fatal(err)
	}
	if err := cliente.Gravar(ctxA, r, contato, obsoleta, nil); !errors.Is(err, pedidos.ErrRevisaoConflitante) {
		t.Fatalf("lote obsoleto aceito: %v", err)
	}
	atual, err = store.Ler(ctxA, contato)
	if err != nil {
		t.Fatal(err)
	}
	if atual.Pedidos[0].Valores["lote"] != "novo" {
		t.Fatal("lote obsoleto alterou o pedido")
	}
	revisao := *atual.Revisao
	if err := cliente.Gravar(ctxA, r, contato, atual, nil); err != nil {
		t.Fatal(err)
	}
	if *atual.Revisao != revisao+1 {
		t.Fatal("lote não atualizou a revisão")
	}
}
