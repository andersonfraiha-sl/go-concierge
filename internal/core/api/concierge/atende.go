package conciergeapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	atendeapi "go-concierge/internal/core/api/atende"
	"go-concierge/internal/core/clientes/gruvi"
	"go-concierge/internal/entrada"
	"go-concierge/internal/escopo"
	"go-concierge/internal/falha"
	harness "go-concierge/internal/harness/agentes"
	atende "go-concierge/internal/harness/atendimento"
	"go-concierge/internal/harness/canais"
	"go-concierge/internal/harness/pedidos"
)

// Canal ATENDE: o webhook que recebe os eventos, e a API do Console (emulador):
// sessões por protocolo, caixa de saída e consulta de identidade no Gruvi.

func (s *servidor) rotasAtende(mux *http.ServeMux) {
	mux.HandleFunc("POST /webhook/atende", s.webhookAtende) // público: confere o HMAC
	mux.HandleFunc("POST /emulador/atende/webhook", s.comAcessoTecnico(s.webhookEmulado))
	// a caixa de saída emulada recebe do próprio servidor (o HTTPSender passa pelo usuário
	// padrão do modo dev)
	mux.HandleFunc("POST /api/atende/entrega-emulada/validar", s.comStoresAdministrativos(s.validarEntregaEmulada, capacidadeSessoes))
	// conversas: a administradora pedida ou, quando há conversa, a gravada nela
	mux.HandleFunc("GET /api/atende/config", s.comAcessoTecnico(s.atendeConfig))
	mux.HandleFunc("GET /api/atende/identidade", s.comAcessoTecnico(s.atendeIdentidade))
	mux.HandleFunc("GET /api/atende/sessoes", s.comStoresAdministrativos(s.atendeSessoes, capacidadeSessoes))
	mux.HandleFunc("GET /api/atende/sessao", s.comStoresAdministrativos(s.atendeSessao, capacidadeSessoes))
	mux.HandleFunc("GET /api/atende/saidas", s.comStoresAdministrativos(s.atendeSaidas, capacidadeSessoes))
	mux.HandleFunc("DELETE /api/atende/sessao", s.comStoresAdministrativos(s.atendeReiniciar, capacidadeSessoes))
	mux.HandleFunc("GET /api/pedidos", s.comStoresAdministrativos(s.comCatalogoDePedidos((*servidor).pedidosLer), capacidadePedidos))
	mux.HandleFunc("GET /api/pedidos/exportar", s.comStoresAdministrativos(s.comCatalogoDePedidos((*servidor).pedidosExportar), capacidadePedidos))
	mux.HandleFunc("POST /api/pedidos/acao", s.comStoresAdministrativos(s.pedidosAcao, capacidadePedidos|capacidadeSessoes))
	mux.HandleFunc("GET /api/memoria", s.comStoresAdministrativos(s.memoriaLer, capacidadeMemorias))
	mux.HandleFunc("GET /api/memorias", s.comStoresAdministrativos(s.memoriasListar, capacidadeMemorias))
	mux.HandleFunc("DELETE /api/memoria", s.comStoresAdministrativos(s.memoriaEsquecer, capacidadeMemorias))
}

func (s *servidor) validarEntregaEmulada(w http.ResponseWriter, r *http.Request) {
	company, err := administradoraPedida(r, s.implantacao)
	if err != nil {
		responderErroDeAlvo(w, r, err)
		return
	}
	var corpo struct {
		Protocol  string `json:"protocol"`
		SessionID string `json:"session_id"`
		Message   string `json:"message"`
	}
	if err := espiarCorpo(r, &corpo); err != nil {
		responderErroDeAlvo(w, r, err)
		return
	}
	if corpo.Protocol == "" || strings.TrimSpace(corpo.Message) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("esperado {protocol, message}"))
		return
	}
	identificador := corpo.SessionID
	if identificador == "" {
		identificador = corpo.Protocol
	}
	ctx := r.Context()
	if company != "" {
		ctx = atende.ComEscopoSessao(ctx, company, uuid.Nil)
	}
	sess, ok, err := s.atende.Sessao(ctx, identificador)
	if errors.Is(err, atende.ErrEscopoSessao) || err == nil && (!ok || sess == nil) {
		writeJSON(w, http.StatusNotFound, map[string]string{"codigo": "NAO_ENCONTRADO", "error": "sessão não encontrada"})
		return
	}
	if err != nil {
		s.responderErroInterno(w, r, "validar sessão da resposta emulada", err)
		return
	}
	if (company != "" && sess.CompanyID != company) || sess.Origem.Conector != "atende-emulado" || sess.Protocolo != corpo.Protocol || (s.atende.Canais != nil && sess.ChannelID == uuid.Nil) {
		writeJSON(w, http.StatusNotFound, map[string]string{"codigo": "NAO_ENCONTRADO", "error": "sessão não encontrada"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- escopo das rotas de memória e pedidos -----------------------------

// administradoraDaRota: a administradora pedida (?administradora=), ou a fixa da
// implantação (regras em administradoraPedida).
func (s *servidor) administradoraDaRota(w http.ResponseWriter, r *http.Request) (string, bool) {
	adm, err := administradoraPedida(r, s.implantacao)
	if err != nil {
		responderErroDeAlvo(w, r, err)
		return "", false
	}
	return adm, true
}

func (s *servidor) contatoDaRota(w http.ResponseWriter, r *http.Request, phone string) (escopo.Contato, bool) {
	adm, ok := s.administradoraDaRota(w, r)
	if !ok {
		return escopo.Contato{}, false
	}
	var condo *int
	if raw := r.URL.Query().Get("condo_id"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			writeErr(w, 400, errors.New("condo_id deve ser inteiro"))
			return escopo.Contato{}, false
		}
		condo = &n
	}
	c, err := escopo.NovoContato(adm, condo, phone)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errTelefone)
		return escopo.Contato{}, false
	}
	return c, true
}

// ---- memória relacional por contato ------------------------------------

func (s *servidor) memoriaLer(w http.ResponseWriter, r *http.Request) {
	contato, ok := s.contatoDaRota(w, r, r.URL.Query().Get("phone"))
	if !ok {
		return
	}
	m, err := s.memoriasDaOperacao(r.Context()).Ler(r.Context(), contato)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"memoria": m})
}

func (s *servidor) memoriaEsquecer(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	contato, ok := s.contatoDaRota(w, r, q.Get("phone"))
	if !ok {
		return
	}
	m, err := s.atende.EsquecerMemoria(r.Context(), contato, strings.TrimSpace(q.Get("chave")))
	if err != nil {
		if errors.Is(err, atende.ErrFatoNaoEncontrado) {
			writeErr(w, 404, err)
			return
		}
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"memoria": m})
}

func (s *servidor) memoriasListar(w http.ResponseWriter, r *http.Request) {
	adm, ok := s.administradoraDaRota(w, r)
	if !ok {
		return
	}
	l, err := s.memoriasDaOperacao(r.Context()).Listar(r.Context(), adm)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"administradora": adm, "memorias": l})
}

// webhookAtende aceita o evento (202) e processa em segundo plano; a resposta ao
// morador sai pelo Sender (caixa de saída do emulador e, se configurado, o ATENDE).
func (s *servidor) webhookAtende(w http.ResponseWriter, r *http.Request) {
	s.receberEventoAtende(w, r, false)
}

func (s *servidor) webhookEmulado(w http.ResponseWriter, r *http.Request) {
	s.receberEventoAtende(w, r, true)
}

func (s *servidor) receberEventoAtende(w http.ResponseWriter, r *http.Request, emulado bool) {
	if emulado && s.webhookToken != "" {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if bearer != s.webhookToken && r.URL.Query().Get("token") != s.webhookToken {
			writeErr(w, 401, errUnauthorized)
			return
		}
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if !emulado && (s.atende == nil || s.atende.Canais == nil) {
		if err := atendeapi.VerificarAssinatura(s.atendeAPISecret, r.Header.Get("X-Atende-Signature"), raw); err != nil {
			writeErr(w, http.StatusUnauthorized, errUnauthorized)
			return
		}
	}
	ev, err := atendeapi.Parse(raw)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	tipo := ev.Classificar()
	if tipo == atendeapi.EventoIgnorado {
		writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "ignored": true, "event": ev.ID})
		return
	}
	if err := ev.Validar(tipo); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	msg := ev.Normalizar()
	msg.TelefoneOriginal = msg.Contato.Phone
	if !emulado && s.atende != nil && s.atende.Canais != nil {
		if s.entradaDados == nil {
			writeErr(w, http.StatusUnauthorized, errUnauthorized)
			return
		}
		canal, err := s.entradaDados.VerificarWebhook(r.Context(), canais.Identidade{Provider: msg.Provider, Tipo: msg.ChannelType, Tenant: msg.Tenant, Endpoint: msg.Endpoint}, raw, r.Header.Get("X-Atende-Signature"))
		if err != nil {
			writeErr(w, http.StatusUnauthorized, errUnauthorized)
			return
		}
		msg.ChannelID, msg.CompanyID = canal.ID, canal.CompanyID
	}
	if !emulado && s.atende.Canais == nil && (s.atendeTenant == "" || s.atendeTelefoneCanal == "" || s.atendeBaseURL == "" || s.atendeAPIKey == "") {
		writeErr(w, http.StatusServiceUnavailable, errors.New("configuração real do ATENDE incompleta"))
		return
	}
	if !emulado && s.atende.Canais == nil {
		if err := ev.ValidarConexao(s.atendeTenant, s.atendeTelefoneCanal); err != nil {
			writeErr(w, http.StatusForbidden, err)
			return
		}
	}
	if tipo == atendeapi.EventoElegivel && !strings.EqualFold(ev.Data.Message.Type, "text") {
		writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "ignored": true, "event": ev.ID})
		return
	}
	if !emulado && s.telefoneMockB2C != "" {
		// só em dev: o token B2C é de um telefone só, então todo morador vira ele
		msg.Contato.Phone = s.telefoneMockB2C
		msg.Destino.Telefone = s.telefoneMockB2C
	}
	if emulado {
		if !s.condominioEmulado(w, r, &msg) {
			return
		}
		msg.Origem = entrada.Origem{Conector: "atende-emulado", Meio: "whatsapp", ConexaoID: "console"}
		msg.Destino = entrada.Destino{Conector: "atende-emulado", Meio: "whatsapp", ConexaoID: "console", Protocolo: ev.Data.Protocol.Number, Telefone: ev.Data.Contact.Phone, Canal: msg.Canal}
		msg.Destino.ChannelID = msg.ChannelID
		msg.Destino.CompanyID = msg.CompanyID
	}
	if s.entradaHarness != nil {
		operacao := "iniciar"
		if tipo == atendeapi.EventoHumano {
			operacao = "humano"
		} else if tipo == atendeapi.EventoFechado {
			operacao = "encerrar"
		}
		ctx, cancelar := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancelar()
		resposta, status, err := s.entradaHarness.Aplicar(ctx, operacao, msg, w.Header().Get("X-Request-Id"))
		if err != nil {
			if status != http.StatusForbidden {
				status = http.StatusInternalServerError
			}
			writeErr(w, status, err)
			return
		}
		if operacao != "iniciar" {
			writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "event": ev.ID, "protocol": ev.Data.Protocol.Number})
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "event": ev.ID, "protocol": resposta.Protocolo, "session_id": resposta.SessaoID})
		return
	}
	if tipo == atendeapi.EventoHumano {
		if _, err := s.atende.RegistrarHumano(r.Context(), msg); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "event": ev.ID, "protocol": ev.Data.Protocol.Number})
		return
	}
	if tipo == atendeapi.EventoFechado {
		if _, err := s.atende.Encerrar(r.Context(), msg); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "event": ev.ID, "protocol": ev.Data.Protocol.Number})
		return
	}
	if !s.atende.PermiteTelefone(msg.Contato.Phone) {
		writeErr(w, http.StatusForbidden, errors.New("telefone diferente do morador configurado para o token B2C"))
		return
	}
	msg, sess, err := s.atende.PrepararMensagem(r.Context(), msg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	requestID := w.Header().Get("X-Request-Id") // a linha da falha do turno liga com a do webhook
	s.turnos.Add(1)
	go func() {
		defer s.turnos.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		defer cancel()
		defer falha.Recuperar(ctx, "turno_atende")
		if _, err := s.atende.Processar(ctx, msg); err != nil {
			falha.Registrar(ctx, "turno do concierge falhou", err, slog.String("operacao", "turno_atende"),
				slog.String("request_id", requestID), slog.String("protocolo", ev.Data.Protocol.Number))
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "event": ev.ID, "protocol": sess.Protocolo, "session_id": sess.ID})
}

// condominioEmulado: com ?condominio=, a mensagem forjada pelo Console sai com o tenant
// e a company daquele condomínio (é por eles que o concierge resolve o condomínio).
func (s *servidor) condominioEmulado(w http.ResponseWriter, r *http.Request, msg *entrada.Mensagem) bool {
	if s.atende != nil && s.atende.Canais != nil {
		id, err := uuid.Parse(r.URL.Query().Get("channel_id"))
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("informe channel_id válido do canal persistido"))
			return false
		}
		msg.ChannelID = id
		company, err := empresaDaConsulta(r)
		if err != nil {
			responderErroDeAlvo(w, r, err)
			return false
		}
		if company == "" {
			writeErr(w, 400, errors.New("informe company_id"))
			return false
		}
		msg.CompanyID = company
		candidata := *msg
		candidata.Origem.Conector = "atende-emulado"
		if _, err := s.atende.ResolverCanal(r.Context(), candidata); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return false
		}
		return true
	}
	id := strings.TrimSpace(r.URL.Query().Get("condominio"))
	if id == "" {
		return true
	}
	m, err := s.admin.Ler(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("condomínio do emulador: %w", err))
		return false
	}
	c, ok := m.Condominio(id)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"codigo": "CONDOMINIO_DESCONHECIDO", "error": "condomínio desconhecido: " + id})
		return false
	}
	company, err := s.recorteDeDados(r)
	if err != nil {
		responderErroDeAlvo(w, r, err)
		return false
	}
	if !s.implantacao.Permite(c.CompanyID) || company != "" && company != c.CompanyID {
		writeErr(w, http.StatusForbidden, errors.New("condomínio fora da empresa solicitada"))
		return false
	}
	msg.Tenant, msg.CompanyID = c.Tenant, c.CompanyID
	return true
}

func (s *servidor) atendeConfig(w http.ResponseWriter, r *http.Request) {
	var metadados []canais.Resumo
	var repo interface {
		ListarMetadados(context.Context, string) ([]canais.Resumo, error)
	}
	if s.canaisMetadados != nil {
		repo = s.canaisMetadados
	} else {
		repo, _ = s.atende.Canais.(interface {
			ListarMetadados(context.Context, string) ([]canais.Resumo, error)
		})
	}
	if repo != nil {
		var err error
		metadados, err = repo.ListarMetadados(r.Context(), s.implantacao.AdministradoraFixa)
		if err != nil {
			s.responderErroInterno(w, r, "ler metadados dos canais", err)
			return
		}
	}
	writeJSON(w, 200, map[string]any{
		"canais":                  metadados,
		"agente":                  s.atende.Agente,
		"account":                 s.account,
		"gruvi":                   map[string]any{"configurado": s.gruviOK, "bff_url": s.gruviBFF, "company_id": s.gruviCompany},
		"webhook_token":           s.webhookToken != "",
		"hmac_verificacao_ativa":  true,
		"atende_real_configurado": s.atendeTenant != "" && s.atendeTelefoneCanal != "" && s.atendeBaseURL != "" && s.atendeAPIKey != "",
		"atende_api_base_url":     s.atendeBaseURL,
		"webhook_real":            "/webhook/atende",
		"webhook_emulado":         "/emulador/atende/webhook",
		"reply_url":               s.replyURL,
		"reply_emulada":           s.replyEmulada,
		"nexus_origem":            s.nexus,
		"modelo_provedor":         s.provedor,
		"telefone_b2c":            s.atende.TelefoneB2C,
		"ambiente_dev":            ehDesenvolvimento(s.ambiente),
	})
}

// atendeSessoes: as sessões da administradora pedida (?administradora=) ou da fixa da
// implantação; sem nenhuma, todas.
func (s *servidor) atendeSessoes(w http.ResponseWriter, r *http.Request) {
	adm, ok := s.administradoraDaRota(w, r)
	if !ok {
		return
	}
	sessoes, err := s.atende.Sessoes.Lista(atende.ComEscopoSessao(r.Context(), adm, uuid.Nil), adm)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, 200, map[string]any{"sessoes": sessoes})
}

// sessaoDaRota: a sessão pelo identificador (ID interno ou protocolo), visível nesta
// implantação e, com ?administradora=, dessa administradora. Sessão alheia responde 404,
// como inexistente. Devolve false quando a resposta já foi escrita.
func (s *servidor) sessaoDaRota(w http.ResponseWriter, r *http.Request, identificador string) (*atende.Sessao, bool) {
	company, ok := s.administradoraDaRota(w, r)
	if !ok {
		return nil, false
	}
	if strings.TrimSpace(identificador) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("informe a sessão ou protocolo"))
		return nil, false
	}
	*r = *r.WithContext(atende.ComEscopoSessao(r.Context(), company, uuid.Nil))
	sess, ok, err := s.atende.Sessao(r.Context(), identificador)
	if errors.Is(err, atende.ErrEscopoSessao) {
		writeJSON(w, http.StatusNotFound, map[string]string{"codigo": "NAO_ENCONTRADO", "error": "sessão não encontrada"})
		return nil, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return nil, false
	}
	if ok && sess.CompanyID != company {
		ok = false
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"codigo": "NAO_ENCONTRADO", "error": "sessão não encontrada"})
	}
	return sess, ok
}

// statusDaFalha: persistência que falhou é do servidor (500); o resto é do pedido (400).
func statusDaFalha(err error) int {
	if errors.Is(err, atende.ErrSessaoNaoPersistida) {
		return http.StatusInternalServerError
	}
	return http.StatusBadRequest
}

func (s *servidor) atendeSessao(w http.ResponseWriter, r *http.Request) {
	identificador := r.URL.Query().Get("id")
	if identificador == "" {
		identificador = r.URL.Query().Get("protocolo")
	}
	sess, ok := s.sessaoDaRota(w, r, identificador)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"sessao": sess, "saidas": s.outbox.Itens(sess.ID), "reply_emulada": sess.Origem.Conector == "atende-emulado"})
}

func (s *servidor) atendeReiniciar(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("id")
	if p == "" {
		p = r.URL.Query().Get("protocolo")
	}
	sess, ok := s.sessaoDaRota(w, r, p)
	if !ok {
		return
	}
	if err := s.atende.Sessoes.Remover(r.Context(), sess.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, 200, map[string]any{"removido": p})
}

func (s *servidor) atendeSaidas(w http.ResponseWriter, r *http.Request) {
	identificador := r.URL.Query().Get("id")
	if identificador == "" {
		identificador = r.URL.Query().Get("protocolo")
	}
	if identificador != "" {
		sess, ok := s.sessaoDaRota(w, r, identificador)
		if !ok {
			return
		}
		writeJSON(w, 200, map[string]any{"saidas": s.outbox.Itens(sess.ID)})
		return
	}
	company, ok := s.administradoraDaRota(w, r)
	if !ok {
		return
	}
	ctx := atende.ComEscopoSessao(r.Context(), company, uuid.Nil)
	saidas := make([]atende.Saida, 0)
	for _, saida := range s.outbox.Itens("") {
		if saida.SessaoID == "" {
			continue
		}
		sess, achou, err := s.atende.Sessao(ctx, saida.SessaoID)
		if err != nil && !errors.Is(err, atende.ErrEscopoSessao) {
			s.responderErroInterno(w, r, "ler sessão da saída", err)
			return
		}
		if achou && sess.CompanyID == company {
			saidas = append(saidas, saida)
		}
	}
	writeJSON(w, 200, map[string]any{"saidas": saidas})
}

func (s *servidor) atendeIdentidade(w http.ResponseWriter, r *http.Request) {
	phone := strings.TrimSpace(r.URL.Query().Get("phone"))
	if phone == "" {
		writeErr(w, 400, errTelefone)
		return
	}
	company, ok := s.administradoraDaRota(w, r)
	if !ok {
		return
	}
	if s.atende != nil && s.atende.Canais != nil {
		channel, err := uuid.Parse(r.URL.Query().Get("channel_id"))
		if err != nil || company == "" {
			writeErr(w, 400, errors.New("informe company_id e channel_id"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		id, err := s.atende.IdentificarCanal(ctx, company, channel, phone)
		if err != nil {
			writeJSON(w, 200, map[string]any{"configurado": true, "erro": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"configurado": true, "identidade": id})
		return
	}
	if !s.gruviOK || s.gruvi == nil || !s.gruvi.PermiteTelefone(phone) {
		writeJSON(w, 200, map[string]any{"configurado": false, "erro": "Gruvi não configurado (MCP_AUTH=b2c, MCP_B2C_MOBILE, MCP_URL e GRUVI_COMPANY_ID no .env)"})
		return
	}
	if s.gruvi.CompanyID != company {
		writeErr(w, http.StatusForbidden, errors.New("identidade fora da empresa solicitada"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	c, ok := s.atende.Config.MCP.(interface{ ValidarToken(context.Context) error })
	if !ok {
		writeJSON(w, 200, map[string]any{"configurado": false, "erro": "cliente MCP não valida o token B2C"})
		return
	}
	if err := c.ValidarToken(ctx); err != nil {
		writeJSON(w, 200, map[string]any{"configurado": true, "erro": err.Error()})
		return
	}
	name := "gruvi.bff.building-operation.get-company-by-document-controller-handle"
	res, err := s.atende.Config.MCP.ExecutarRecurso(ctx, name, map[string]any{
		"companyId":            s.gruvi.CompanyID,
		"filter_mobile_number": gruvi.NormalizarTelefone(phone),
	})
	if err != nil {
		writeJSON(w, 200, map[string]any{"configurado": true, "erro": err.Error()})
		return
	}
	data, err := harness.NormalizarResultadoMCP(name, res)
	if err != nil {
		writeJSON(w, 200, map[string]any{"configurado": true, "erro": err.Error()})
		return
	}
	identidade := gruvi.IdentidadeDoResultadoMCP(phone, s.gruvi.CompanyID, data)
	writeJSON(w, 200, map[string]any{"configurado": true, "identidade": identidade})
}

// ---- pedidos: o registro por contato e as ações do atendente ----

func (s *servidor) comCatalogoDePedidos(h func(*servidor, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	comCatalogo := s.comCatalogo(h)
	return func(w http.ResponseWriter, r *http.Request) {
		if s.atende.Pedidos == nil {
			h(s, w, r)
			return
		}
		comCatalogo(w, r)
	}
}

func (s *servidor) carteiraAtual(ctx context.Context, contato escopo.Contato) (pedidos.Carteira, map[string][]*pedidos.Slot, error) {
	if s.catalogoStudio != nil {
		return s.atende.CarteiraComCatalogo(ctx, contato, s.cat)
	}
	return s.atende.Carteira(ctx, contato)
}

func (s *servidor) pedidosLer(w http.ResponseWriter, r *http.Request) {
	contato, ok := s.contatoDaRota(w, r, r.URL.Query().Get("phone"))
	if !ok {
		return
	}
	if s.atende.Pedidos == nil {
		writeJSON(w, 200, map[string]any{"ligado": false})
		return
	}
	cart, slots, err := s.carteiraAtual(r.Context(), contato)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ligado": true, "carteira": cart, "slots": slots})
}

func (s *servidor) pedidosAcao(w http.ResponseWriter, r *http.Request) {
	var corpo struct {
		Acao      string         `json:"acao"` // preencher | cancelar | remover
		Protocolo string         `json:"protocolo"`
		SessaoID  string         `json:"sessao_id"`
		Pedido    string         `json:"pedido"`
		Phone     string         `json:"phone"`
		Atendente string         `json:"atendente"`
		Valores   map[string]any `json:"valores"`
		Confirmar bool           `json:"confirmar"`
		Motivo    string         `json:"motivo"`
	}
	if err := decodificarJSON(w, r, &corpo, limiteCorpoJSON); err != nil {
		writeErr(w, 400, err)
		return
	}
	if corpo.SessaoID != "" {
		corpo.Protocolo = corpo.SessaoID
	}
	switch corpo.Acao {
	case "preencher":
		alvo, ok := s.sessaoDaRota(w, r, corpo.Protocolo)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
		defer cancel()
		sess, p, saida, err := s.atende.PreencherPedido(ctx, alvo.ID, corpo.Pedido, corpo.Atendente, corpo.Valores, corpo.Confirmar)
		if err != nil {
			writeErr(w, statusDaFalha(err), err)
			return
		}
		writeJSON(w, 200, map[string]any{"pedido": p, "saida": saida, "sessao": sess, "saidas": s.outbox.Itens(sess.ID), "reply_emulada": sess.Origem.Conector == "atende-emulado"})
	case "cancelar":
		ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
		defer cancel()
		contato, ok := s.contatoDaRota(w, r, corpo.Phone)
		if !ok {
			return
		}
		p, err := s.atende.CancelarPedido(ctx, contato, corpo.Pedido, corpo.Atendente, corpo.Motivo)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]any{"pedido": p})
	case "remover":
		ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
		defer cancel()
		contato, ok := s.contatoDaRota(w, r, corpo.Phone)
		if !ok {
			return
		}
		if err := s.atende.RemoverPedido(ctx, contato, corpo.Pedido); err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]any{"removido": corpo.Pedido})
	default:
		writeErr(w, 400, errors.New("acao: preencher | cancelar | remover"))
	}
}

// pedidosExportar baixa a carteira do telefone: JSON (completo, com histórico) ou CSV
// (uma linha por pedido, para planilha).
func (s *servidor) pedidosExportar(w http.ResponseWriter, r *http.Request) {
	contato, ok := s.contatoDaRota(w, r, r.URL.Query().Get("phone"))
	if !ok {
		return
	}
	if s.atende.Pedidos == nil {
		writeErr(w, 400, errors.New("registro de pedidos desligado"))
		return
	}
	cart, slots, err := s.carteiraAtual(r.Context(), contato)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	nome := "pedidos-" + contato.AdministradoraID + "-" + contato.Telefone + "-" + time.Now().Format("20060102-1504")
	if strings.EqualFold(r.URL.Query().Get("formato"), "csv") {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\""+nome+".csv\"")
		w.Write([]byte("\xEF\xBB\xBF")) // BOM: o Excel abre em UTF-8
		cw := csv.NewWriter(w)
		cw.Comma = ';'
		cw.Write([]string{"protocolo", "caso", "estado", "criado_em", "atualizado_em", "parametros", "faltando", "pergunta_em_aberto", "confirmacao", "resultado", "protocolo_recurso", "erro", "protocolo_atende"})
		for _, p := range cart.Pedidos {
			var params, faltam []string
			for _, sl := range slots[p.Caso] {
				if _, ok := p.Valores[sl.Nome]; ok {
					params = append(params, sl.Nome+"="+p.Rotulos[sl.Nome]+" ("+p.Origens[sl.Nome]+")")
				} else if sl.Obrigatorio && p.Aberto() {
					faltam = append(faltam, sl.Titulo)
				}
			}
			pergunta, confirmacao, resultado, protRec := "", "", "", ""
			if p.Pendencia != nil {
				pergunta = fmt.Sprintf("%s (%dx)", p.Pendencia.Pergunta, p.Pendencia.Vezes)
			}
			if p.Confirmacao != nil {
				confirmacao = p.Confirmacao.Texto
				if p.Confirmacao.Resposta != "" {
					confirmacao += " -> " + p.Confirmacao.Resposta + " (" + p.Confirmacao.Por + ")"
				}
			}
			if p.Resultado != nil {
				resultado, protRec = p.Resultado.Texto, p.Resultado.Protocolo
			}
			cw.Write([]string{p.Protocolo, p.CasoNome, p.Estado, p.CriadoEm.Format(time.RFC3339), p.AtualizadoEm.Format(time.RFC3339),
				strings.Join(params, " | "), strings.Join(faltam, " | "), pergunta, confirmacao, resultado, protRec, p.Erro, p.Origem.ProtocoloAtende})
		}
		cw.Flush()
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+nome+".json\"")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(map[string]any{"exportado_em": time.Now(), "carteira": cart, "slots": slots})
}
