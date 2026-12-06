package conciergeapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"go-concierge/internal/core/api/execucao"
	"go-concierge/internal/escopo"
	admin "go-concierge/internal/harness/configuracao"
)

func (s *servidor) rotear(mcp http.Handler) http.Handler {
	mux := http.NewServeMux()
	s.rotas(mux)
	s.rotasAtende(mux)
	s.rotasAdmin(mux)
	s.rotasGanchos(mux)
	s.rotasStudio(mux)
	s.rotasCopiloto(mux)
	s.rotasIntegracao(mux)
	if len(s.chaveExecucao) >= minimoDaChave {
		mux.HandleFunc("GET "+execucao.RotaConfiguracao, s.comChaveExecucao(s.configuracaoDeExecucao))
	}
	if mcp != nil && len(s.chaveMCPProxy) >= minimoDaChave {
		protegido := s.comChaveMCP(mcp)
		for _, m := range []string{"GET", "POST", "DELETE", "OPTIONS"} {
			mux.Handle(m+" /mcp/", protegido)
		}
	}
	return s.registrar(comCabecalhosDeSeguranca(mux))
}

func (s *servidor) recorteDeDados(r *http.Request) (string, error) {
	company, err := empresaDaConsulta(r)
	if err != nil {
		return "", err
	}
	if company == "" {
		company = s.implantacao.AdministradoraFixa
	}
	if company != "" && !escopo.EmpresaValida(company) {
		return "", erroDeAlvo{http.StatusBadRequest, "COMPANY_ID_INVALIDO", "company_id inválido"}
	}
	if !s.implantacao.Permite(company) {
		return "", erroDeAlvo{http.StatusForbidden, "FORA_DA_IMPLANTACAO", "administradora fora desta implantação"}
	}
	return company, nil
}

func (s *servidor) validarAlvoAdministrativo(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		company, err := s.recorteDeDados(r)
		if err == nil && company != "" && r.URL.Query().Get("company_id") == "" && r.URL.Query().Get("administradora") == "" {
			q := r.URL.Query()
			q.Set("company_id", company)
			r.URL.RawQuery = q.Encode()
		}
		if err == nil {
			err = validarCondominioDoCorpo(r)
		}
		if err == nil {
			_, err = s.recorteDeDados(r)
		}
		if err != nil {
			responderErroDeAlvo(w, r, err)
			return
		}
		h(w, r)
	}
}

type erroDeAlvo struct {
	status           int
	codigo, mensagem string
}

func (e erroDeAlvo) Error() string { return e.mensagem }

func responderErroDeAlvo(w http.ResponseWriter, r *http.Request, err error) {
	if e, ok := errors.AsType[erroDeAlvo](err); ok {
		writeJSON(w, e.status, map[string]string{"codigo": e.codigo, "error": e.mensagem})
		return
	}
	anotarFalha(r.Context(), w, fmt.Errorf("resolver alvo da requisição: %w", err), 1)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"codigo": "ERRO_INTERNO", "error": "erro interno; tente de novo"})
}

func empresaDaConsulta(r *http.Request) (string, error) {
	company := strings.TrimSpace(r.URL.Query().Get("company_id"))
	alias := strings.TrimSpace(r.URL.Query().Get("administradora"))
	if company != "" && alias != "" && company != alias {
		return "", erroDeAlvo{http.StatusBadRequest, "EMPRESA_AMBIGUA", "company_id e administradora indicam empresas diferentes"}
	}
	if company == "" {
		company = alias
	}
	return company, nil
}

func administradoraPedida(r *http.Request, imp escopo.Implantacao) (string, error) {
	adm, err := empresaDaConsulta(r)
	if err != nil {
		return "", err
	}
	if adm == "" {
		adm = imp.AdministradoraFixa
	}
	if adm == "" {
		return "", erroDeAlvo{http.StatusBadRequest, "COMPANY_ID_OBRIGATORIO", "informe company_id"}
	}
	if !escopo.EmpresaValida(adm) {
		return "", erroDeAlvo{http.StatusBadRequest, "COMPANY_ID_INVALIDO", "company_id inválido"}
	}
	if !imp.Permite(adm) {
		return "", erroDeAlvo{http.StatusForbidden, "FORA_DA_IMPLANTACAO", "administradora fora desta implantação"}
	}
	return adm, nil
}

func identificadorDaSessao(r *http.Request) string {
	if id := r.URL.Query().Get("id"); id != "" {
		return id
	}
	return r.URL.Query().Get("protocolo")
}

func validarCondominioDoCorpo(r *http.Request) error {
	var c struct {
		Condominio string `json:"condominio"`
		CondoID    *int   `json:"condo_id"`
		CompanyID  string `json:"company_id"`
	}
	if err := espiarCorpo(r, &c); err != nil {
		return err
	}
	id := strings.TrimSpace(c.Condominio)
	if c.CondoID != nil {
		canonical := strconv.Itoa(*c.CondoID)
		if id != "" && id != canonical {
			return erroDeAlvo{http.StatusBadRequest, "CONDOMINIO_AMBIGUO", "identificadores de condomínio diferentes"}
		}
		id = canonical
	}
	company, err := empresaDaConsulta(r)
	if err != nil {
		return err
	}
	if bodyCompany := strings.TrimSpace(c.CompanyID); bodyCompany != "" {
		if company != "" && company != bodyCompany {
			return erroDeAlvo{http.StatusBadRequest, "EMPRESA_AMBIGUA", "empresa do corpo difere da consulta"}
		}
		company = bodyCompany
		q := r.URL.Query()
		q.Set("company_id", company)
		r.URL.RawQuery = q.Encode()
	}
	if id != "" && id != admin.Padrao {
		if company == "" {
			return erroDeAlvo{http.StatusBadRequest, "COMPANY_ID_OBRIGATORIO", "informe company_id"}
		}
		n, err := strconv.Atoi(id)
		if err != nil || strconv.Itoa(n) != id {
			return erroDeAlvo{http.StatusBadRequest, "CONDO_ID_INVALIDO", "condo_id deve ser inteiro do ERP"}
		}
	}
	return nil
}

func espiarCorpo(r *http.Request, v any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, limiteCorpoJSON+1))
	if err != nil {
		return erroDeAlvo{http.StatusBadRequest, "CORPO_INVALIDO", "corpo ilegível"}
	}
	if len(raw) > limiteCorpoJSON {
		return erroDeAlvo{http.StatusRequestEntityTooLarge, "CORPO_GRANDE_DEMAIS", "corpo grande demais"}
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return erroDeAlvo{http.StatusBadRequest, "CORPO_INVALIDO", "corpo JSON inválido"}
	}
	return nil
}

func alvoDaEscrita(r *http.Request, condoID string) admin.Alvo {
	company, _ := empresaDaConsulta(r)
	return admin.Alvo{Condominio: condoID, Dona: company}
}
