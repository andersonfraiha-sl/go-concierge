package pedidos

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"go-concierge/internal/entrada"
	"go-concierge/internal/harness/conteudo"
)

func validarFluxoDeclarativo(c *conteudo.Caso) (bool, string, error) {
	novo := false
	for _, s := range c.Steps {
		for _, k := range []string{"switch", "effect", "wait", "finish", "handoff", "on_error"} {
			if _, ok := s[k]; ok {
				novo = true
			}
		}
	}
	if !novo {
		return false, "", nil
	}
	falha := func(f string, a ...any) (bool, string, error) {
		return false, "", fmt.Errorf("pedidos: fluxo declarativo: "+f, a...)
	}
	if strings.TrimSpace(c.Output) != "" {
		return falha("output é incompatível com efeitos")
	}
	ids := map[string]int{}
	for i, s := range c.Steps {
		id, ok := s["id"].(string)
		if !ok || strings.TrimSpace(id) == "" || strings.TrimSpace(id) != id {
			return falha("passo %d sem id", i)
		}
		if _, existe := ids[id]; existe {
			return falha("id duplicado %s", id)
		}
		ids[id] = i
	}
	edges := make([][]int, len(c.Steps))
	terminal := make([]bool, len(c.Steps))
	for i, s := range c.Steps {
		id := s["id"].(string)
		tipo := ""
		permitidos := map[string]bool{"id": true}
		for _, k := range []string{"resource", "choose", "reuse", "collect", "confirm", "form", "compose", "switch", "effect", "wait", "finish", "handoff"} {
			if _, ok := s[k]; ok {
				if tipo != "" {
					return falha("%s possui múltiplos tipos", id)
				}
				tipo = k
				permitidos[k] = true
			}
		}
		if tipo == "" {
			return falha("%s sem tipo", id)
		}
		add := func(v any) error {
			destino, ok := v.(string)
			if !ok || destino == "" {
				return fmt.Errorf("destino inválido")
			}
			n, ok := ids[destino]
			if !ok {
				return fmt.Errorf("destino inexistente %s", destino)
			}
			edges[i] = append(edges[i], n)
			return nil
		}
		switch tipo {
		case "choose":
			m, ok := s[tipo].(map[string]any)
			if !ok || !somente(m, "param", "title", "from", "label", "value", "ask", "empty", "reuse", "filter", "auto_first_if", "ask_if_single_if", "strict") || !textoNaoVazio(m["param"]) {
				return falha("choose inválido em %s", id)
			}
		case "reuse":
			m, ok := s[tipo].(map[string]any)
			if !ok || !somente(m, "slot", "slots", "confirm", "from", "label", "value", "ask") {
				return falha("reuse inválido em %s", id)
			}
		case "resource":
			for _, k := range []string{"with", "save_as", "skip_if", "on_error"} {
				permitidos[k] = true
			}
			if _, ok := s["resource"].(string); !ok {
				return falha("recurso inválido em %s", id)
			}
			if v, ok := s["on_error"]; ok {
				if err := add(v); err != nil {
					return falha("%s: %v", id, err)
				}
			}
		case "switch":
			ramos, ok := s[tipo].([]any)
			if !ok || len(ramos) == 0 {
				return falha("switch inválido em %s", id)
			}
			for j, r := range ramos {
				m, ok := r.(map[string]any)
				if !ok || !somente(m, "when", "next") {
					return falha("ramo inválido em %s", id)
				}
				cond, tem := m["when"]
				if j == len(ramos)-1 {
					if tem {
						return falha("switch sem alternativa em %s", id)
					}
				} else if !tem || !predicadoValido(cond) {
					return falha("predicado inválido em %s", id)
				}
				if err := add(m["next"]); err != nil {
					return falha("%s: %v", id, err)
				}
			}
		case "effect":
			permitidos["routes"] = true
			e, ok := s[tipo].(map[string]any)
			if !ok || !somente(e, "type", "content") || !igualTexto(e["type"], "send") || !conteudoValido(e["content"]) {
				return falha("effect inválido em %s", id)
			}
			rotas, ok := s["routes"].(map[string]any)
			if !ok || !somente(rotas, "enviada", "falha", "incerta") || len(rotas) != 3 {
				return falha("rotas incompletas em %s", id)
			}
			for _, k := range []string{"enviada", "falha", "incerta"} {
				if err := add(rotas[k]); err != nil {
					return falha("%s: %v", id, err)
				}
			}
		case "wait":
			w, ok := s[tipo].(map[string]any)
			if !ok || !somente(w, "kind", "routes") || !igualTexto(w["kind"], "delivery_response") {
				return falha("wait inválido em %s", id)
			}
			rotas, ok := w["routes"].(map[string]any)
			if !ok || !somente(rotas, "recebido", "nao_recebido", "reenviar", "outro_assunto", "indefinido") || len(rotas) != 5 {
				return falha("rotas de espera incompletas em %s", id)
			}
			for _, k := range []string{"recebido", "nao_recebido", "reenviar", "outro_assunto", "indefinido"} {
				if igualTexto(rotas[k], "manter_e_continuar") && (k == "outro_assunto" || k == "indefinido") {
					continue
				}
				if err := add(rotas[k]); err != nil {
					return falha("%s: %v", id, err)
				}
			}
		case "finish":
			if !igualTexto(s[tipo], "concluido") && !igualTexto(s[tipo], "falhou") {
				return falha("finish inválido em %s", id)
			}
			terminal[i] = true
		case "handoff":
			h, ok := s[tipo].(map[string]any)
			if !ok || !somente(h, "reason", "text") || !textoNaoVazio(h["reason"]) || !textoNaoVazio(h["text"]) {
				return falha("handoff inválido em %s", id)
			}
			terminal[i] = true
		}
		for k := range s {
			if !permitidos[k] {
				return falha("campo desconhecido %s em %s", k, id)
			}
		}
		if tipo != "switch" && tipo != "effect" && tipo != "wait" && !terminal[i] {
			if i+1 >= len(c.Steps) {
				return falha("passo %s sem saída", id)
			}
			edges[i] = append(edges[i], i+1)
		}
	}
	estado := make([]int, len(edges))
	var visitar func(int) error
	visitar = func(i int) error {
		if estado[i] == 1 {
			return fmt.Errorf("ciclo sem término")
		}
		if estado[i] == 2 {
			return nil
		}
		estado[i] = 1
		if !terminal[i] && len(edges[i]) == 0 {
			return fmt.Errorf("passo sem saída")
		}
		for _, n := range edges[i] {
			if err := visitar(n); err != nil {
				return err
			}
		}
		estado[i] = 2
		return nil
	}
	for i := range edges {
		if err := visitar(i); err != nil {
			return falha("%v", err)
		}
	}
	b, err := json.Marshal(c)
	if err != nil {
		return falha("versão: %v", err)
	}
	return true, fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

func textoNaoVazio(v any) bool               { s, ok := v.(string); return ok && strings.TrimSpace(s) != "" }
func igualTexto(v any, esperado string) bool { s, ok := v.(string); return ok && s == esperado }

func somente(m map[string]any, chaves ...string) bool {
	for k := range m {
		achou := false
		for _, c := range chaves {
			if k == c {
				achou = true
				break
			}
		}
		if !achou {
			return false
		}
	}
	return true
}
func predicadoValido(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 1 {
		return false
	}
	for k, x := range m {
		switch k {
		case "missing", "is_null", "nonempty":
			return textoNaoVazio(x)
		case "equal":
			e, ok := x.(map[string]any)
			return ok && somente(e, "path", "value") && len(e) == 2 && textoNaoVazio(e["path"])
		}
	}
	return false
}
func textoOpcional(m map[string]any, chave string) bool {
	v, existe := m[chave]
	if !existe {
		return true
	}
	_, ok := v.(string)
	return ok
}
func referencia(v any) bool {
	m, ok := v.(map[string]any)
	return ok && len(m) == 1 && textoNaoVazio(m["from"])
}
func conteudoValido(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	kind, ok := m["kind"].(string)
	if !ok {
		return false
	}
	switch kind {
	case "text":
		_, ok := m["text"].(string)
		return ok && somente(m, "kind", "text")
	case "image":
		if !somente(m, "kind", "source", "caption") || !textoOpcional(m, "caption") {
			return false
		}
		src, ok := m["source"].(map[string]any)
		if !ok || !somente(src, "qr") {
			return false
		}
		qr, ok := src["qr"].(map[string]any)
		return ok && somente(qr, "value", "format") && igualTexto(qr["format"], "png") && referencia(qr["value"])
	case "document":
		if !somente(m, "kind", "source", "filename") || !textoOpcional(m, "filename") {
			return false
		}
		src, ok := m["source"].(map[string]any)
		return ok && somente(src, "url") && referencia(src["url"])
	}
	return false
}
func caminho(vars map[string]any, path string) (any, bool) {
	var v any = vars
	for _, k := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		v, ok = m[k]
		if !ok {
			return nil, false
		}
	}
	return v, true
}
func avaliar(v any, vars map[string]any) bool {
	m := v.(map[string]any)
	for k, x := range m {
		if k == "equal" {
			e := x.(map[string]any)
			valor, ok := caminho(vars, str(e["path"]))
			return ok && reflect.DeepEqual(valor, e["value"])
		}
		valor, ok := caminho(vars, str(x))
		switch k {
		case "missing":
			return !ok
		case "is_null":
			return ok && valor == nil
		case "nonempty":
			s, sim := valor.(string)
			return ok && sim && strings.TrimSpace(s) != ""
		}
	}
	return false
}
func montarConteudo(ct *Contrato, p *Pedido, v any) (entrada.ConteudoSaida, error) {
	m := v.(map[string]any)
	vars := ct.Vars(p)
	out := entrada.ConteudoSaida{}
	render := func(k string) (string, error) { return Render(str(m[k]), vars) }
	var err error
	switch m["kind"] {
	case "text":
		out.Tipo = "texto"
		out.Texto, err = render("text")
	case "image":
		out.Tipo = "imagem"
		src := m["source"].(map[string]any)
		qr := src["qr"].(map[string]any)
		ref := qr["value"].(map[string]any)
		v, ok := caminho(vars, str(ref["from"]))
		if !ok {
			return out, fmt.Errorf("valor QR ausente")
		}
		out.QR, ok = v.(string)
		if !ok || strings.TrimSpace(out.QR) == "" {
			return out, fmt.Errorf("valor QR inválido")
		}
		out.Legenda, err = render("caption")
	case "document":
		out.Tipo = "documento"
		ref := m["source"].(map[string]any)["url"].(map[string]any)
		v, ok := caminho(vars, str(ref["from"]))
		if !ok {
			return out, fmt.Errorf("URL ausente")
		}
		out.URL, ok = v.(string)
		if !ok || strings.TrimSpace(out.URL) == "" {
			return out, fmt.Errorf("URL inválida")
		}
		out.NomeArquivo, err = render("filename")
	}
	return out, err
}

type EntregaPedido struct {
	Chave    string                `json:"chave"`
	Conteudo entrada.ConteudoSaida `json:"conteudo"`
}
type EstadoFluxo struct {
	Versao            string            `json:"versao"`
	Passo             string            `json:"passo"`
	Entregas          map[string]string `json:"entregas"`
	Esperando         bool              `json:"esperando,omitempty"`
	Resposta          string            `json:"resposta,omitempty"`
	EvidenciasTardias map[string]string `json:"evidencias_tardias,omitempty"`
}

func (ct *Contrato) indicePasso(id string) (int, bool) {
	for i, p := range ct.Passos {
		if p.ID == id {
			return i, true
		}
	}
	return 0, false
}
func RegistrarEntrega(p *Pedido, chave, resultado string) error {
	if p == nil || p.Fluxo == nil || p.Fluxo.Entregas == nil {
		return fmt.Errorf("entrega não encontrada")
	}
	anterior, ok := p.Fluxo.Entregas[chave]
	if !ok {
		return fmt.Errorf("chave de entrega desconhecida")
	}
	if resultado != "enviada" && resultado != "falha" && resultado != "incerta" {
		return fmt.Errorf("resultado de entrega inválido")
	}
	if anterior != "pendente" {
		if anterior == resultado {
			return nil
		}
		if anterior == "incerta" && resultado == "enviada" {
			if p.Fluxo.EvidenciasTardias == nil {
				p.Fluxo.EvidenciasTardias = map[string]string{}
			}
			if p.Fluxo.EvidenciasTardias[chave] != resultado {
				p.Fluxo.EvidenciasTardias[chave] = resultado
				p.registrar("entrega_tardia", resultado, "")
			}
			return nil
		}
		return fmt.Errorf("resultado de entrega já registrado")
	}
	p.Fluxo.Entregas[chave] = resultado
	p.registrar("entrega", resultado, "")
	return nil
}
func ResponderEntrega(p *Pedido, texto string) bool {
	if p == nil || !p.Aberto() || p.Estado == ComAtendente || p.Fluxo == nil || !p.Fluxo.Esperando {
		return false
	}
	resposta := classificarRespostaEntrega(texto)
	if resposta == "" {
		return false
	}
	p.Fluxo.Resposta = resposta
	p.Fluxo.Esperando = false
	return true
}
func executarPassoDeclarativo(ct *Contrato, p *Pedido, passo Passo) (string, *Saida) {
	s := passo.Declaracao
	switch passo.Tipo {
	case "switch":
		for _, r := range s["switch"].([]any) {
			ramo := r.(map[string]any)
			if cond, ok := ramo["when"]; !ok || avaliar(cond, ct.Vars(p)) {
				return str(ramo["next"]), nil
			}
		}
	case "effect":
		chave := p.Protocolo + ":" + passo.ID
		if p.Fluxo.Entregas == nil {
			p.Fluxo.Entregas = map[string]string{}
		}
		resultado, ok := p.Fluxo.Entregas[chave]
		if !ok {
			p.Fluxo.Entregas[chave] = "pendente"
			resultado = "pendente"
		}
		if resultado != "pendente" {
			return str(s["routes"].(map[string]any)[resultado]), nil
		}
		e := s["effect"].(map[string]any)
		conteudo, err := montarConteudo(ct, p, e["content"])
		if err != nil {
			out := Falha(p, err.Error())
			return "", &out
		}
		return "", &Saida{Tipo: "entrega", Entrega: &EntregaPedido{Chave: chave, Conteudo: conteudo}}
	case "wait":
		w := s["wait"].(map[string]any)
		if p.Fluxo.Resposta != "" {
			resposta := p.Fluxo.Resposta
			p.Fluxo.Resposta = ""
			p.Fluxo.Esperando = false
			return str(w["routes"].(map[string]any)[resposta]), nil
		}
		p.Fluxo.Esperando = true
		return "", &Saida{Tipo: "espera_entrega"}
	case "handoff":
		h := s["handoff"].(map[string]any)
		texto, err := Render(str(h["text"]), ct.Vars(p))
		if err != nil {
			out := Falha(p, err.Error())
			return "", &out
		}
		motivo, err := Render(str(h["reason"]), ct.Vars(p))
		if err != nil {
			out := Falha(p, err.Error())
			return "", &out
		}
		return "", &Saida{Tipo: "transbordo", Texto: texto, Motivo: motivo}
	case "finish":
		if s["finish"] == "falhou" {
			out := Falha(p, "falha ou incerteza na saída")
			return "", &out
		}
		p.Pendencia = nil
		p.mudar(Concluido, "")
		return "", &Saida{Tipo: "concluido"}
	}
	out := Falha(p, "passo declarativo inválido")
	return "", &out
}
