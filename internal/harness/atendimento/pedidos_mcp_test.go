package atendimento

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"go-concierge/internal/harness/pedidos"
	"go-concierge/internal/harness/provedores/mcp"
	"go-concierge/internal/recurso"
)

type chamadaMCPFluxo struct {
	nome   string
	params map[string]any
}

type mcpFluxoFalso struct {
	chamadas         []chamadaMCPFluxo
	argsPorNome      map[string]map[string]any
	falhas           map[string]error
	resultadoEmpresa *mcp.CallResult
	resultadoVisita  *mcp.CallResult
	pacotesStatus    map[string][]any
	motivosVisita    []any
	tentativasVisita int
	escritasVisita   int
}

func (m *mcpFluxoFalso) ValidarToken(context.Context) error { return nil }

func (m *mcpFluxoFalso) ExecutarRecurso(ctx context.Context, nome string, args map[string]any) (*recurso.Resultado, error) {
	r, err := m.CallTool(ctx, nome, args)
	return mcp.ConverterResultado(r), err
}

func (m *mcpFluxoFalso) CallTool(_ context.Context, nome string, params map[string]any) (*mcp.CallResult, error) {
	args := map[string]any{}
	for chave, valor := range params {
		args[chave] = valor
	}
	m.chamadas = append(m.chamadas, chamadaMCPFluxo{nome: nome, params: args})
	if nome == "gruvi.bff.building-operation.create-visit-controller-handle" {
		m.tentativasVisita++
	}
	if m.argsPorNome == nil {
		m.argsPorNome = map[string]map[string]any{}
	}
	m.argsPorNome[nome] = args
	if err := m.falhas[nome]; err != nil {
		return nil, err
	}
	switch nome {
	case "gruvi.bff.building-operation.get-company-by-document-controller-handle":
		if m.resultadoEmpresa != nil {
			return m.resultadoEmpresa, nil
		}
		return resultadoMCPFluxo(`{"data":{"units":[{"id":"unit-109","id_fastpass":"109","label":"A - 101","unit":"A - 101","resident":{"name":"Vanderlei Martins","mobile_number":"5519981621916"}}]}}`), nil
	case "gruvi.bff.building-operation.fetch-unit-packages-controller-handle":
		status := strings.ToLower(strings.TrimSpace(fmt.Sprint(params["filter_status"])))
		pacotes, existe := m.pacotesStatus[status]
		if !existe {
			pacotes = []any{map[string]any{"id": 42, "description": "Encomenda teste"}}
		}
		conteudo, _ := json.Marshal(map[string]any{"data": pacotes})
		return resultadoMCPFluxo(string(conteudo)), nil
	case "gruvi.bff.building-operation.get-package-delivery-code-controller-handle":
		return resultadoMCPFluxo(`{"data":{"delivery_code":"4831"}}`), nil
	case "gruvi.bff.building-operation.fetch-visit-reasons-controller-handle":
		motivos := m.motivosVisita
		if motivos == nil {
			motivos = []any{map[string]any{"id": 5, "reason": "Visita familiar", "type_provider": "GUEST"}}
		}
		conteudo, _ := json.Marshal(map[string]any{"data": motivos})
		return resultadoMCPFluxo(string(conteudo)), nil
	case "gruvi.bff.building-operation.create-visit-controller-handle":
		m.escritasVisita++
		if m.resultadoVisita != nil {
			return m.resultadoVisita, nil
		}
		return resultadoMCPFluxo(`{"data":{"visit":{"clearance_status":"AUTHORIZED"}}}`), nil
	default:
		return resultadoMCPFluxo(`{}`), nil
	}
}

func resultadoMCPFluxo(texto string) *mcp.CallResult {
	return &mcp.CallResult{Content: []mcp.Content{{Type: "text", Text: texto}}}
}

type extratorPedidosFunc func(context.Context, pedidos.Entrada) (pedidos.Extracao, error)

func (f extratorPedidosFunc) Extrair(ctx context.Context, entrada pedidos.Entrada) (pedidos.Extracao, error) {
	return f(ctx, entrada)
}

func extratorVisitaMCP() pedidos.Extrator {
	return extratorPedidosFunc(func(ctx context.Context, entrada pedidos.Entrada) (pedidos.Extracao, error) {
		if strings.Contains(entrada.Mensagem, "liberar Ana Souza") {
			return pedidos.Extracao{Pedidos: []pedidos.PedidoExtraido{{Caso: "liberacao_visitante", Valores: map[string]any{
				"visitante_nome": "Ana Souza", "visitante_telefone": "5511999999999", "data_visita": "2026-10-28", "categoria_motivo": "GUEST",
			}}}}, nil
		}
		return (pedidos.Regras{}).Extrair(ctx, entrada)
	})
}

func extratorVisitaComTelefoneDaMensagem() (pedidos.Extrator, *string) {
	telefone := regexp.MustCompile(`«tel:\d+»|(?:\+?\d[\d ()-]{1,}\d)`)
	mascarado := ""
	extrator := extratorPedidosFunc(func(ctx context.Context, entrada pedidos.Entrada) (pedidos.Extracao, error) {
		marcador := telefone.FindString(entrada.Mensagem)
		if strings.HasPrefix(marcador, "«tel:") {
			mascarado = marcador
		}
		if strings.Contains(entrada.Mensagem, "liberar Ana Souza") {
			valores := map[string]any{"visitante_nome": "Ana Souza", "data_visita": "2026-10-28", "categoria_motivo": "GUEST"}
			if marcador != "" {
				valores["visitante_telefone"] = strings.TrimSpace(marcador)
			}
			return pedidos.Extracao{Pedidos: []pedidos.PedidoExtraido{{Caso: "liberacao_visitante", Valores: valores}}}, nil
		}
		if marcador != "" {
			return pedidos.Extracao{Pedidos: []pedidos.PedidoExtraido{{Caso: "liberacao_visitante", Valores: map[string]any{"visitante_telefone": strings.TrimSpace(marcador)}}}}, nil
		}
		return (pedidos.Regras{}).Extrair(ctx, entrada)
	})
	return extrator, &mascarado
}

func servicoComMCPFluxo(t *testing.T) (*Servico, *mcpFluxoFalso) {
	t.Helper()
	svc, _, _ := servicoComPedidos(t)
	fake := &mcpFluxoFalso{falhas: map[string]error{}, pacotesStatus: map[string][]any{}}
	svc.Config.MCP = fake
	return svc, fake
}

func fixarAgoraDoFluxo(t *testing.T) {
	t.Helper()
	original := pedidos.Agora
	pedidos.Agora = func() time.Time { return time.Date(2026, 10, 29, 0, 30, 0, 0, time.UTC) }
	t.Cleanup(func() { pedidos.Agora = original })
}

func conferirEscritaVisitante(t *testing.T, fake *mcpFluxoFalso, telefone string) {
	t.Helper()
	args := fake.argsPorNome["gruvi.bff.building-operation.create-visit-controller-handle"]
	visitors, _ := args["visitors"].([]any)
	var mobile any
	if len(visitors) > 0 {
		mobile = visitors[0].(map[string]any)["mobile_number"]
	}
	if fake.tentativasVisita != 1 || fake.escritasVisita != 1 || mobile != telefone {
		t.Fatalf("deve haver uma única escrita com telefone %q: tentativas=%d escritas=%d visitors=%+v args=%+v", telefone, fake.tentativasVisita, fake.escritasVisita, visitors, args)
	}
}

func TestCasoRealListaUnidadesPeloMCP(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, fake := servicoComMCPFluxo(t)
	fake.resultadoEmpresa = resultadoMCPFluxo(`{"data":{"name":"Residencial Exemplo","units":[{"id":"unit-109","id_external_gruvi":"op-109","id_fastpass":"109","block":"A","unit":"A - 101","resident":{"name":"Vanderlei Martins","mobile_number":"5519981621916"}},{"id":"unit-110","id_external_gruvi":"op-110","id_fastpass":"110","block":"B","unit":"B - 202","resident":{"name":"Outra pessoa","mobile_number":"5511999999999"}}]}}`)
	sess := falar(t, svc, "mcp-unidades", "quais são minhas unidades?")
	texto := ultimoConcierge(sess).Texto
	if !strings.Contains(texto, "A - 101") || strings.Contains(texto, "B - 202") {
		t.Fatalf("resposta deve incluir só a unidade vinculada ao telefone: %q", texto)
	}
	if len(fake.chamadas) != 1 || fake.chamadas[0].nome != "gruvi.bff.building-operation.get-company-by-document-controller-handle" {
		t.Fatalf("listagem de unidades não foi pelo MCP: %+v", fake.chamadas)
	}
	if !sess.Identidade.Authenticated || len(sess.Identidade.Units) != 1 {
		t.Fatalf("vínculo comprovado deveria autenticar o telefone e as unidades: %+v", sess.Identidade)
	}
	if len(sess.resultadosMCP()) != 1 {
		t.Fatalf("resposta de vínculo deveria ficar em cache por sessão: %+v", sess.resultadosMCP())
	}
	cached := sess.resultadosMCP()["gruvi.bff.building-operation.get-company-by-document-controller-handle"].(map[string]any)
	if units, ok := cached["units"].([]any); !ok || len(units) != 1 {
		t.Fatalf("cache deve conter somente a unidade vinculada: %+v", cached)
	}
}

func TestTokenB2CSemVinculoNaoAutentica(t *testing.T) {
	svc, fake := servicoComMCPFluxo(t)
	fake.resultadoEmpresa = resultadoMCPFluxo(`{"data":{"units":[{"id":"unit-109","id_fastpass":"109","resident":{"name":"Outra pessoa","mobile_number":"5511999999999"}}]}}`)
	ev, err := Parse([]byte(strings.Replace(eventoExemplo, "posso fazer barulho depois das 22h?", "oi", 1)))
	if err != nil {
		t.Fatal(err)
	}
	ev.ID = "mcp-identidade-sem-vinculo"
	sess, err := svc.Processar(context.Background(), ev.Normalizar())
	if err != nil {
		t.Fatalf("contato sem vínculo pode continuar como público: %v", err)
	}
	if sess.Identidade.Authenticated || sess.Identidade.Role != "" || len(sess.Identidade.Units) != 0 {
		t.Fatalf("token válido sem correspondência telefônica não eleva identidade: %+v", sess.Identidade)
	}
	if len(fake.chamadas) != 1 || len(sess.resultadosMCP()) != 0 {
		t.Fatalf("resultado sem vínculo não deve ser reutilizado como contexto privado: chamadas=%+v cache=%+v", fake.chamadas, sess.resultadosMCP())
	}
}

func TestFalhaMCPNaValidacaoDeVinculoMantemSessaoNaoAutenticada(t *testing.T) {
	svc, fake := servicoComMCPFluxo(t)
	const company = "gruvi.bff.building-operation.get-company-by-document-controller-handle"
	fake.falhas[company] = errors.New("MCP indisponível")
	ev, err := Parse([]byte(strings.Replace(eventoExemplo, "posso fazer barulho depois das 22h?", "oi", 1)))
	if err != nil {
		t.Fatal(err)
	}
	ev.ID = "mcp-identidade-falha"
	sess, err := svc.Processar(context.Background(), ev.Normalizar())
	if err == nil || !strings.Contains(err.Error(), "MCP indisponível") || sess.Identidade.Authenticated {
		t.Fatalf("falha ao comprovar vínculo deve manter identidade não autenticada: sessão=%+v erro=%v", sess.Identidade, err)
	}
	if len(fake.chamadas) != 1 || len(sess.resultadosMCP()) != 0 {
		t.Fatalf("falha de vínculo não deve usar cache nem fallback: chamadas=%+v cache=%+v", fake.chamadas, sess.resultadosMCP())
	}
}

func TestCasoRealEncomendasUsaStatusExplicitoOuWaitingPadrao(t *testing.T) {
	testes := []struct {
		nome, id, mensagem, status string
		vazio                      bool
	}{
		{"waiting padrão", "waiting-padrao", "minhas encomendas?", "waiting", false},
		{"delivered", "delivered", "minhas encomendas entregues", "delivered", false},
		{"canceled", "canceled", "minhas encomendas canceladas", "canceled", false},
		{"sem encomendas", "sem-encomendas", "minhas encomendas?", "waiting", true},
	}
	for _, teste := range testes {
		t.Run(teste.nome, func(t *testing.T) {
			fixarAgoraDoFluxo(t)
			svc, fake := servicoComMCPFluxo(t)
			if teste.vazio {
				fake.pacotesStatus[teste.status] = []any{}
			}
			sess := falar(t, svc, "mcp-encomendas-"+teste.id, teste.mensagem)
			args := fake.argsPorNome["gruvi.bff.building-operation.fetch-unit-packages-controller-handle"]
			if args == nil || args["filter_status"] != teste.status {
				t.Fatalf("filter_status enviado ao MCP: %+v, esperado %s; chamadas=%+v", args, teste.status, fake.chamadas)
			}
			if _, ok := args["unitId"].(string); !ok {
				t.Fatalf("unitId deve chegar como texto segundo a OpenAPI: %+v", args)
			}
			texto := ultimoConcierge(sess).Texto
			if teste.vazio {
				if !strings.Contains(texto, "Não há encomendas aguardando retirada") {
					t.Fatalf("resposta vazia para o status padrão: %q", texto)
				}
			} else if !strings.Contains(texto, "Encomenda teste") {
				t.Fatalf("encomenda não apareceu na resposta: %q", texto)
			}
		})
	}
}

func TestCasoRealCodigoRetiradaConsultaSomenteWaiting(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, fake := servicoComMCPFluxo(t)
	sender := &senderConteudoTeste{}
	svc.Sender = sender
	sess := falar(t, svc, "mcp-codigo", "qual o código de retirada da minha encomenda?")
	if sender.chamadas != 1 || sender.textos != 0 || len(sender.conteudos) != 1 || sender.conteudos[0].Tipo != "imagem" || sender.conteudos[0].QR != "4831" {
		t.Fatalf("esperada uma imagem com o código e nenhuma resposta duplicada: %+v", sender)
	}
	if ultimoConcierge(sess).Texto != "" {
		t.Fatalf("conclusão não deve repetir a saída: %q", ultimoConcierge(sess).Texto)
	}
	packages := fake.argsPorNome["gruvi.bff.building-operation.fetch-unit-packages-controller-handle"]
	if packages == nil || packages["filter_status"] != "waiting" {
		t.Fatalf("código deve buscar apenas encomendas aguardando retirada: %+v", packages)
	}
	codeArgs := fake.argsPorNome["gruvi.bff.building-operation.get-package-delivery-code-controller-handle"]
	if packageID, ok := codeArgs["packageId"].(string); !ok || packageID != "42" {
		t.Fatalf("packageId deve ser string e usar a encomenda listada: %+v", codeArgs)
	}
	if _, ok := packages["unitId"].(string); !ok {
		t.Fatalf("unitId deve chegar como texto segundo a OpenAPI: %+v", packages)
	}
}

func TestCasoRealVisitanteConfirmaEEscreveUmaVezPeloMotor(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, fake := servicoComMCPFluxo(t)
	svc.ExtratorPedidos = extratorVisitaMCP()
	sess := falar(t, svc, "mcp-visita-1", "quero liberar Ana Souza hoje")
	if !strings.Contains(ultimoConcierge(sess).Texto, "Confirma a liberação") || fake.tentativasVisita != 0 {
		t.Fatalf("a primeira etapa deve pedir confirmação sem escrever: resposta=%q chamadas=%+v", ultimoConcierge(sess).Texto, fake.chamadas)
	}
	sess = falar(t, svc, "mcp-visita-2", "sim")
	if fake.tentativasVisita != 1 || fake.escritasVisita != 1 || !strings.Contains(ultimoConcierge(sess).Texto, "Prontinho") {
		t.Fatalf("confirmação válida deve criar uma visita: resposta=%q chamadas=%+v", ultimoConcierge(sess).Texto, fake.chamadas)
	}
	falar(t, svc, "mcp-visita-3", "sim")
	if fake.tentativasVisita != 1 || fake.escritasVisita != 1 {
		t.Fatalf("a visita concluída não pode ser escrita novamente: chamadas=%+v", fake.chamadas)
	}
	args := fake.argsPorNome["gruvi.bff.building-operation.create-visit-controller-handle"]
	if args == nil || args["unitId"] != "109" || fmt.Sprint(args["reason"]) != "5" {
		t.Fatalf("a escrita deve usar unidade e motivo escolhidos pelo caso: %+v", args)
	}
	if _, ok := args["unitId"].(string); !ok {
		t.Fatalf("unitId deve chegar como texto segundo a OpenAPI: %+v", args)
	}
	if _, ok := args["reason"].(float64); !ok {
		t.Fatalf("reason deve chegar como número: %+v", args)
	}
	if _, ok := args["resident"].(map[string]any); !ok {
		t.Fatalf("resident deve chegar como objeto: %+v", args)
	}
	if _, ok := args["visitors"].([]any); !ok {
		t.Fatalf("visitors deve chegar como lista: %+v", args)
	}
}

func TestCasoRealVisitanteTelefoneInvalidoNaEntradaMantemPendenciaEPodeSerCorrigido(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, fake := servicoComMCPFluxo(t)
	svc.ExtratorPedidos, _ = extratorVisitaComTelefoneDaMensagem()
	sess := falar(t, svc, "mcp-visita-telefone-1", "quero liberar Ana Souza 123 hoje")
	if !strings.Contains(ultimoConcierge(sess).Texto, "telefone") || fake.tentativasVisita != 0 {
		t.Fatalf("telefone curto informado na mensagem inicial deve manter a pendência e impedir a escrita: resposta=%q tentativas=%d", ultimoConcierge(sess).Texto, fake.tentativasVisita)
	}
	svcRetomado, fakeRetomado := servicoComMCPFluxo(t)
	svcRetomado.Pedidos = svc.Pedidos
	extrator, marcador := extratorVisitaComTelefoneDaMensagem()
	svcRetomado.ExtratorPedidos = extrator
	sess = falar(t, svcRetomado, "mcp-visita-telefone-2", "(11) 90000-0001")
	if !strings.HasPrefix(*marcador, "«tel:") || !strings.Contains(ultimoConcierge(sess).Texto, "Confirma a liberação") || fake.tentativasVisita != 0 || fakeRetomado.tentativasVisita != 0 {
		t.Fatalf("telefone válido respondido à pendência retomada deve chegar à confirmação sem escrita: resposta=%q tentativas iniciais=%d", ultimoConcierge(sess).Texto, fake.tentativasVisita)
	}
	sess = falar(t, svcRetomado, "mcp-visita-telefone-3", "sim")
	conferirEscritaVisitante(t, fakeRetomado, "5511900000001")
	if !strings.Contains(ultimoConcierge(sess).Texto, "Prontinho") {
		t.Fatalf("após confirmação a visita deve concluir: resposta=%q", ultimoConcierge(sess).Texto)
	}
}

func TestCasoRealVisitanteTelefoneValidoNaMensagemInicialRestauraMascaraAntesDaConfirmacao(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, fake := servicoComMCPFluxo(t)
	extrator, marcador := extratorVisitaComTelefoneDaMensagem()
	svc.ExtratorPedidos = extrator
	sess := falar(t, svc, "mcp-visita-telefone-inicial", "quero liberar Ana Souza (11) 90000-0001 hoje")
	if !strings.HasPrefix(*marcador, "«tel:") || !strings.Contains(ultimoConcierge(sess).Texto, "Confirma a liberação") || fake.tentativasVisita != 0 {
		t.Fatalf("telefone mascarado na entrada deve chegar à confirmação sem escrita: resposta=%q tentativas=%d", ultimoConcierge(sess).Texto, fake.tentativasVisita)
	}
	sess = falar(t, svc, "mcp-visita-telefone-inicial-sim", "sim")
	conferirEscritaVisitante(t, fake, "5511900000001")
	if !strings.Contains(ultimoConcierge(sess).Texto, "Prontinho") {
		t.Fatalf("telefone inicial deve concluir após sim: resposta=%q", ultimoConcierge(sess).Texto)
	}
}

func TestCasoRealVisitanteSimRevalidaTelefoneLegadoCurtoAntesDeEscrever(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, fake := servicoComMCPFluxo(t)
	extrator, _ := extratorVisitaComTelefoneDaMensagem()
	svc.ExtratorPedidos = extrator
	sess := falar(t, svc, "mcp-visita-legado-1", "quero liberar Ana Souza (11) 90000-0001 hoje")
	if !strings.Contains(ultimoConcierge(sess).Texto, "Confirma a liberação") || fake.tentativasVisita != 0 {
		t.Fatalf("pedido deve chegar à confirmação sem escrita: resposta=%q tentativas=%d", ultimoConcierge(sess).Texto, fake.tentativasVisita)
	}
	cart, err := svc.Pedidos.Ler(context.Background(), sess.contato())
	if err != nil || len(cart.Abertos()) != 1 {
		t.Fatalf("pedido confirmado deve estar persistido: erro=%v pedidos=%+v", err, cart.Pedidos)
	}
	pedido := cart.Abertos()[0]
	confirmacaoAnterior := pedido.Confirmacao
	if confirmacaoAnterior == nil {
		t.Fatal("pedido deve ter confirmação persistida antes da simulação do legado")
	}
	pedido.Valores["visitante_telefone"] = "123"
	if err := svc.Pedidos.Gravar(context.Background(), sess.contato(), cart); err != nil {
		t.Fatalf("gravar telefone legado curto: %v", err)
	}
	persistido, err := svc.Pedidos.Ler(context.Background(), sess.contato())
	if err != nil || len(persistido.Abertos()) != 1 || persistido.Abertos()[0].Confirmacao == nil || persistido.Abertos()[0].Confirmacao.Texto != confirmacaoAnterior.Texto || string(persistido.Abertos()[0].Confirmacao.Valores) != string(confirmacaoAnterior.Valores) {
		t.Fatalf("alterar somente o telefone legado deve preservar a confirmação gravada: erro=%v pedidos=%+v", err, persistido.Pedidos)
	}
	sess = falar(t, svc, "mcp-visita-legado-sim-antigo", "sim")
	if !strings.Contains(strings.ToLower(ultimoConcierge(sess).Texto), "telefone") || fake.tentativasVisita != 0 || fake.escritasVisita != 0 {
		t.Fatalf("sim da confirmação antiga deve reabrir telefone sem chamar a escrita: resposta=%q tentativas=%d escritas=%d", ultimoConcierge(sess).Texto, fake.tentativasVisita, fake.escritasVisita)
	}
	cart, err = svc.Pedidos.Ler(context.Background(), sess.contato())
	if err != nil || len(cart.Abertos()) != 1 || cart.Abertos()[0].Confirmacao != nil {
		t.Fatalf("telefone inválido deve invalidar a confirmação antiga: erro=%v pedidos=%+v", err, cart.Pedidos)
	}
	sess = falar(t, svc, "mcp-visita-legado-telefone-corrigido", "(11) 90000-0001")
	if !strings.Contains(ultimoConcierge(sess).Texto, "Confirma a liberação") || fake.tentativasVisita != 0 || fake.escritasVisita != 0 {
		t.Fatalf("telefone corrigido exige nova confirmação e ainda não escreve: resposta=%q tentativas=%d escritas=%d", ultimoConcierge(sess).Texto, fake.tentativasVisita, fake.escritasVisita)
	}
	sess = falar(t, svc, "mcp-visita-legado-sim-novo", "sim")
	conferirEscritaVisitante(t, fake, "5511900000001")
	if !strings.Contains(ultimoConcierge(sess).Texto, "Prontinho") {
		t.Fatalf("segunda confirmação deve concluir a visita: resposta=%q", ultimoConcierge(sess).Texto)
	}
}

func TestCasoVisitanteConcluiQuandoExecucaoMCPTemSucesso(t *testing.T) {
	testes := []struct {
		nome, corpo, link string
		vazio             bool
	}{
		{"pending com link", `{"data":{"visit":{"clearance_status":"PENDING","shareable_link":"https://example.test/visits/123"}}}`, "https://example.test/visits/123", false},
		{"outro status", `{"statusCode":201,"success":false,"data":{"visit":{"clearance_status":"NON_AUTHORIZED"}}}`, "", false},
		{"sem link", `{"data":{"visit":{"clearance_status":"AUTHORIZED"}}}`, "", false},
		{"corpo objeto vazio", `{}`, "", false},
		{"corpo texto", `visita cadastrada`, "", false},
		{"corpo vazio", "", "", true},
	}
	for _, teste := range testes {
		t.Run(teste.nome, func(t *testing.T) {
			fixarAgoraDoFluxo(t)
			svc, fake := servicoComMCPFluxo(t)
			if teste.vazio {
				fake.resultadoVisita = &mcp.CallResult{}
			} else {
				fake.resultadoVisita = resultadoMCPFluxo(teste.corpo)
			}
			svc.ExtratorPedidos = extratorVisitaMCP()
			sess := falar(t, svc, "mcp-visita-sucesso-"+strings.ReplaceAll(teste.nome, " ", "-"), "quero liberar Ana Souza hoje")
			if !strings.Contains(ultimoConcierge(sess).Texto, "Confirma a liberação") || fake.tentativasVisita != 0 {
				t.Fatalf("a visita deve aguardar confirmação antes da escrita: resposta=%q tentativas=%d", ultimoConcierge(sess).Texto, fake.tentativasVisita)
			}
			sess = falar(t, svc, "mcp-visita-sucesso-sim-"+strings.ReplaceAll(teste.nome, " ", "-"), "sim")
			turno := ultimoConcierge(sess)
			texto := turno.Texto
			if !strings.Contains(texto, "Visita cadastrada com sucesso") || fake.tentativasVisita != 1 || fake.escritasVisita != 1 {
				t.Fatalf("execução MCP bem-sucedida deve concluir sem consultar clearance_status: resposta=%q tentativas=%d escritas=%d", texto, fake.tentativasVisita, fake.escritasVisita)
			}
			if len(turno.Pedidos) != 1 || turno.Pedidos[0].Evento != "concluido" || turno.Pedidos[0].Estado != "concluido" {
				t.Fatalf("pedido deve registrar evento e estado concluídos: %+v", turno.Pedidos)
			}
			if teste.link != "" && !strings.Contains(texto, teste.link) {
				t.Fatalf("resposta deve incluir o link retornado pela API: %q", texto)
			}
			if teste.link == "" && (strings.Contains(texto, "https://") || strings.Contains(texto, "http://")) {
				t.Fatalf("resposta não deve inventar link ausente da API: %q", texto)
			}
			falar(t, svc, "mcp-visita-sucesso-repetido-"+strings.ReplaceAll(teste.nome, " ", "-"), "sim")
			if fake.tentativasVisita != 1 || fake.escritasVisita != 1 {
				t.Fatalf("pedido concluído não deve repetir a escrita: tentativas=%d escritas=%d", fake.tentativasVisita, fake.escritasVisita)
			}
		})
	}
}

func TestCasoVisitanteErroMCPExplicitoNaoConcluiNemRepete(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, fake := servicoComMCPFluxo(t)
	fake.resultadoVisita = &mcp.CallResult{IsError: true, Content: []mcp.Content{{Type: "text", Text: `{"message":"MCP recusou a visita"}`}}}
	svc.ExtratorPedidos = extratorVisitaMCP()
	sess := falar(t, svc, "mcp-visita-erro-1", "quero liberar Ana Souza hoje")
	if !strings.Contains(ultimoConcierge(sess).Texto, "Confirma a liberação") || fake.tentativasVisita != 0 {
		t.Fatalf("a visita deve aguardar confirmação antes da escrita: resposta=%q tentativas=%d", ultimoConcierge(sess).Texto, fake.tentativasVisita)
	}
	sess = falar(t, svc, "mcp-visita-erro-2", "sim")
	texto := ultimoConcierge(sess).Texto
	if !strings.Contains(texto, "MCP recusou a visita") || strings.Contains(texto, "Visita cadastrada com sucesso") || fake.tentativasVisita != 1 {
		t.Fatalf("erro explícito MCP deve ser preservado sem reportar sucesso: resposta=%q tentativas=%d", texto, fake.tentativasVisita)
	}
	falar(t, svc, "mcp-visita-erro-3", "sim")
	if fake.tentativasVisita != 1 {
		t.Fatalf("erro MCP não deve repetir a escrita: tentativas=%d", fake.tentativasVisita)
	}
}

func TestCasoRealVisitanteComListaDeMotivosVazia(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, fake := servicoComMCPFluxo(t)
	fake.motivosVisita = []any{}
	svc.ExtratorPedidos = extratorVisitaMCP()
	sess := falar(t, svc, "mcp-visita-sem-motivos", "quero liberar Ana Souza hoje")
	texto := ultimoConcierge(sess).Texto
	if !strings.Contains(texto, "Não há motivos disponíveis para essa categoria") || fake.tentativasVisita != 0 {
		t.Fatalf("lista vazia de motivos deve encerrar o caso sem escrita: resposta=%q chamadas=%+v", texto, fake.chamadas)
	}
}

func TestCasoVisitanteResultadoIncertoNaoRepeteEscrita(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, fake := servicoComMCPFluxo(t)
	const visita = "gruvi.bff.building-operation.create-visit-controller-handle"
	fake.falhas[visita] = errors.New("timeout")
	svc.ExtratorPedidos = extratorVisitaMCP()
	sess := falar(t, svc, "mcp-visita-incerta-1", "quero liberar Ana Souza hoje")
	if !strings.Contains(ultimoConcierge(sess).Texto, "Confirma a liberação") || fake.tentativasVisita != 0 {
		t.Fatalf("pedido deve aguardar confirmação antes da escrita: resposta=%q", ultimoConcierge(sess).Texto)
	}
	sess = falar(t, svc, "mcp-visita-incerta-2", "sim")
	if fake.tentativasVisita != 1 || !strings.Contains(ultimoConcierge(sess).Texto, "incerto após o envio") {
		t.Fatalf("timeout deve ser tratado como resultado incerto sem retry: resposta=%q chamadas=%+v", ultimoConcierge(sess).Texto, fake.chamadas)
	}
	falar(t, svc, "mcp-visita-incerta-3", "sim")
	if fake.tentativasVisita != 1 {
		t.Fatalf("resultado incerto não pode repetir a escrita: chamadas=%+v", fake.chamadas)
	}
}

func TestFalhaMCPDeEncomendasNaoUsaFallback(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, fake := servicoComMCPFluxo(t)
	const packages = "gruvi.bff.building-operation.fetch-unit-packages-controller-handle"
	fake.falhas[packages] = errors.New("bff indisponível")
	sess := falar(t, svc, "mcp-falha", "minhas encomendas?")
	if !strings.Contains(ultimoConcierge(sess).Texto, "Não consegui concluir") || !strings.Contains(ultimoConcierge(sess).Texto, "bff indisponível") {
		t.Fatalf("falha do MCP precisa chegar ao morador: %q", ultimoConcierge(sess).Texto)
	}
	if len(fake.chamadas) != 2 || fake.chamadas[0].nome != "gruvi.bff.building-operation.get-company-by-document-controller-handle" || fake.chamadas[1].nome != packages {
		t.Fatalf("não deve executar fallback após falha MCP: %+v", fake.chamadas)
	}
}
