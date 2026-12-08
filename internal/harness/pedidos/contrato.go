package pedidos

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"
	_ "time/tzdata"

	okf "go-concierge/internal/harness/conteudo"
)

// Slot é um parâmetro que o pedido precisa: vem de `params:` (coleta) ou de um passo
// `choose` (escolha entre opções devolvidas por um recurso).
type Slot struct {
	Nome        string  `json:"nome"`
	Titulo      string  `json:"titulo"`
	Pergunta    string  `json:"pergunta"`
	Tipo        string  `json:"tipo"` // text | textarea | date | number | phone | select | checkbox | list | choose
	Obrigatorio bool    `json:"obrigatorio"`
	Opcoes      []Opcao `json:"opcoes,omitempty"` // select/checkbox com opções fixas
	// choose: de onde vêm as opções (save_as de um recurso) e quais campos são rótulo e valor
	De            string         `json:"de,omitempty"`
	Rotulo        string         `json:"rotulo,omitempty"`
	Valor         string         `json:"valor,omitempty"`
	Vazio         string         `json:"vazio,omitempty"`
	Reuse         string         `json:"reuse,omitempty"`
	Filtro        map[string]any `json:"filtro,omitempty"`
	AutoFirstIf   string         `json:"auto_first_if,omitempty"`
	AskIfSingleIf string         `json:"ask_if_single_if,omitempty"`
	Strict        bool           `json:"strict,omitempty"`
	PhoneLengths  []int          `json:"phone_lengths,omitempty"`
}

// Passo é um passo do caso.yaml já interpretado.
type Passo struct {
	ID         string
	OnError    string
	Declaracao map[string]any
	Tipo       string         // recurso | escolher | coletar | confirmar | formulario | redigir
	Recurso    string         // recurso
	SaveAs     string         // recurso
	With       map[string]any // recurso: parâmetros com templates
	Slot       string         // escolher
	Coleta     []string       // coletar
	Texto      string         // confirmar: template
	De         string
	Rotulo     string
	Valor      string
	SkipIf     string
}

// Contrato é o caso.yaml como máquina de passos: o que o pedido precisa e em que ordem.
type Contrato struct {
	Caso        *okf.Caso
	Passos      []Passo
	Slots       map[string]*Slot
	Ordem       []string // slots na ordem em que o fluxo os pede
	Output      string
	Declarativo bool
	VersaoFluxo string
}

// ContratoDe interpreta o caso.yaml. Um caso com passo `form` é marcado (o motor não
// executa formulários dinâmicos; a conversa segue pelo subagente).
func ContratoDe(c *okf.Caso) (*Contrato, error) {
	if c == nil {
		return nil, errors.New("pedidos: caso nulo")
	}
	ct := &Contrato{Caso: c, Slots: map[string]*Slot{}, Output: c.Output}
	params := map[string]okf.CasoParam{}
	for _, p := range c.Params {
		params[p.Name] = p
	}
	declarativo, versao, err := validarFluxoDeclarativo(c)
	if err != nil {
		return nil, err
	}
	ct.Declarativo, ct.VersaoFluxo = declarativo, versao
	for _, s := range c.Steps {
		inicio := len(ct.Passos)
		switch {
		case s["switch"] != nil || s["effect"] != nil || s["wait"] != nil || s["finish"] != nil || s["handoff"] != nil:
			for _, tipo := range []string{"switch", "effect", "wait", "finish", "handoff"} {
				if s[tipo] != nil {
					ct.Passos = append(ct.Passos, Passo{Tipo: tipo})
					break
				}
			}
		case s["resource"] != nil:
			p := Passo{Tipo: "recurso", Recurso: fmt.Sprint(s["resource"])}
			if sa, ok := s["save_as"].(string); ok {
				p.SaveAs = sa
			}
			if w, ok := s["with"].(map[string]any); ok {
				p.With = w
			}
			p.SkipIf = str(s["skip_if"])
			ct.Passos = append(ct.Passos, p)
		case s["choose"] != nil:
			m, ok := s["choose"].(map[string]any)
			if !ok {
				return nil, errors.New("pedidos: choose inválido")
			}
			nome := str(m["param"])
			if nome == "" {
				return nil, errors.New("pedidos: choose sem param")
			}
			sl := &Slot{Nome: nome, Titulo: str(m["title"]), Pergunta: str(m["ask"]), Tipo: "choose", Obrigatorio: true,
				De: str(m["from"]), Rotulo: str(m["label"]), Valor: str(m["value"]), Vazio: str(m["empty"]), Reuse: str(m["reuse"]),
				AutoFirstIf: str(m["auto_first_if"]), AskIfSingleIf: str(m["ask_if_single_if"]), Strict: m["strict"] == true}
			if f, ok := m["filter"].(map[string]any); ok {
				sl.Filtro = f
			}
			if sl.Titulo == "" {
				sl.Titulo = nome
			}
			if sl.Pergunta == "" {
				sl.Pergunta = "Qual " + strings.ToLower(sl.Titulo) + "?"
			}
			ct.addSlot(sl)
			ct.Passos = append(ct.Passos, Passo{Tipo: "escolher", Slot: nome})
		case s["reuse"] != nil:
			m, ok := s["reuse"].(map[string]any)
			if !ok {
				return nil, errors.New("pedidos: reuse inválido")
			}
			p := Passo{Tipo: "reutilizar", Slot: str(m["confirm"]), Texto: str(m["ask"]), De: str(m["from"]), Rotulo: str(m["label"]), Valor: str(m["value"])}
			if nome := str(m["slot"]); nome != "" {
				p.Coleta = append(p.Coleta, nome)
			}
			if valores, ok := m["slots"].([]any); ok {
				for _, valor := range valores {
					p.Coleta = append(p.Coleta, fmt.Sprint(valor))
				}
			}
			if p.Slot == "" || len(p.Coleta) == 0 {
				return nil, errors.New("pedidos: reuse exige confirm e slot(s)")
			}
			ct.Passos = append(ct.Passos, p)
		case s["collect"] != nil:
			var nomes []string
			switch v := s["collect"].(type) {
			case []any:
				for _, x := range v {
					nomes = append(nomes, fmt.Sprint(x))
				}
			case string:
				nomes = append(nomes, v)
			}
			for _, n := range nomes {
				p, ok := params[n]
				if !ok {
					p = okf.CasoParam{Name: n}
				}
				ct.addSlot(slotDeParam(p))
			}
			ct.Passos = append(ct.Passos, Passo{Tipo: "coletar", Coleta: nomes})
		case s["confirm"] != nil:
			ct.Passos = append(ct.Passos, Passo{Tipo: "confirmar", Texto: fmt.Sprint(s["confirm"])})
		case s["form"] != nil:
			ct.Passos = append(ct.Passos, Passo{Tipo: "formulario"})
		case s["compose"] != nil:
			ct.Passos = append(ct.Passos, Passo{Tipo: "redigir", Texto: str(s["compose"])})
		}
		if len(ct.Passos) > inicio {
			ct.Passos[len(ct.Passos)-1].ID = str(s["id"])
			ct.Passos[len(ct.Passos)-1].OnError = str(s["on_error"])
			ct.Passos[len(ct.Passos)-1].Declaracao = s
		}
	}
	// params declarados que nenhum collect cita ainda entram como opcionais extraíveis
	for _, p := range c.Params {
		if _, ok := ct.Slots[p.Name]; !ok {
			sl := slotDeParam(p)
			ct.addSlot(sl)
		}
	}
	return ct, nil
}

func (ct *Contrato) addSlot(s *Slot) {
	if _, ok := ct.Slots[s.Nome]; ok {
		return
	}
	ct.Slots[s.Nome] = s
	ct.Ordem = append(ct.Ordem, s.Nome)
}

// TemFormulario: o caso tem um passo `form`, que o motor não executa.
func (ct *Contrato) TemFormulario() bool {
	for _, p := range ct.Passos {
		if p.Tipo == "formulario" {
			return true
		}
	}
	return false
}

func slotDeParam(p okf.CasoParam) *Slot {
	s := &Slot{Nome: p.Name, Titulo: p.Title, Pergunta: p.Ask, Tipo: strings.ToLower(strings.TrimSpace(p.Type)), Obrigatorio: p.Required == nil || *p.Required, Reuse: p.Reuse, PhoneLengths: p.PhoneLengths}
	if s.Tipo == "" {
		s.Tipo = "text"
		if strings.EqualFold(strings.TrimSpace(p.Validate), "phone") {
			s.Tipo = "phone"
		}
	}
	if strings.EqualFold(p.Validate, "date") {
		s.Tipo = "date"
	}
	if s.Titulo == "" {
		s.Titulo = p.Name
	}
	if s.Pergunta == "" {
		s.Pergunta = "Qual " + strings.ToLower(s.Titulo) + "?"
	}
	s.Opcoes = opcoesDe(p.Options)
	return s
}

func opcoesDe(v any) []Opcao {
	lista, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []Opcao
	for _, it := range lista {
		switch o := it.(type) {
		case map[string]any:
			val, rot := str(o["value"]), str(o["label"])
			if val == "" {
				val = rot
			}
			if rot == "" {
				rot = val
			}
			if val != "" {
				out = append(out, Opcao{Valor: val, Rotulo: rot})
			}
		default:
			t := fmt.Sprint(o)
			out = append(out, Opcao{Valor: t, Rotulo: t})
		}
	}
	return out
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

// ---- validação e normalização ---------------------------------------------------------

// Validar normaliza um valor para o slot; devolve o valor, o rótulo humano e, se não
// serviu, a razão (para perguntar de novo com a correção).
func (s *Slot) Validar(v any, opcoes []Opcao) (valor any, rotulo string, motivo string) {
	if v == nil {
		return nil, "", "vazio"
	}
	texto := strings.TrimSpace(fmt.Sprint(v))
	switch s.Tipo {
	case "choose", "select":
		ops := opcoes
		if len(ops) == 0 {
			ops = s.Opcoes
		}
		if b, ok := v.(bool); ok && s.Tipo == "select" && len(ops) == 2 {
			primeira, segunda := ops[0].Valor, ops[1].Valor
			if (primeira == "sim" && segunda == "nao") || (primeira == "nao" && segunda == "sim") {
				texto = "nao"
				if b {
					texto = "sim"
				}
			}
		}
		if o, ok := casarOpcao(texto, ops); ok {
			return o.Valor, o.Rotulo, ""
		}
		if len(ops) == 0 {
			return texto, texto, ""
		}
		return nil, "", "não é uma das opções: " + rotulos(ops)
	case "date":
		t, err := ParseData(texto)
		if err != nil {
			return nil, "", "data inválida (use dd/mm ou dd/mm/aaaa)"
		}
		return t.Format("2006-01-02"), dataPorExtenso(t), ""
	case "month":
		mes, ok := mesDaMensagem(texto, Agora())
		if !ok {
			return nil, "", "mês inválido ou ambíguo (informe AAAA-MM)"
		}
		return mes, mes, ""
	case "number":
		n, err := strconv.ParseFloat(strings.ReplaceAll(texto, ",", "."), 64)
		if err != nil {
			n2, ok := numeroPorExtenso(texto)
			if !ok {
				return nil, "", "precisa ser um número"
			}
			n = n2
		}
		if n == float64(int64(n)) {
			return int64(n), strconv.FormatInt(int64(n), 10), ""
		}
		return n, texto, ""
	case "phone":
		d := naoDigitos.ReplaceAllString(texto, "")
		if len(d) < 10 || len(d) > 13 {
			return nil, "", "telefone com DDD (10 a 13 dígitos)"
		}
		d = NormalizarTelefone(d)
		if len(s.PhoneLengths) > 0 && !slices.Contains(s.PhoneLengths, len(d)) {
			return nil, "", "telefone com DDD válido"
		}
		return d, texto, ""
	case "checkbox":
		if len(s.Opcoes) > 0 {
			itens := listaDe(v)
			var vals []string
			var rots []string
			for _, it := range itens {
				if o, ok := casarOpcao(it, s.Opcoes); ok {
					vals = append(vals, o.Valor)
					rots = append(rots, o.Rotulo)
				}
			}
			if len(vals) == 0 {
				return nil, "", "nenhuma das opções: " + rotulos(s.Opcoes)
			}
			return vals, strings.Join(rots, ", "), ""
		}
		b, ok := booleano(v)
		if !ok {
			return nil, "", "responda sim ou não"
		}
		if b {
			return true, "sim", ""
		}
		return false, "não", ""
	case "list":
		itens := listaDe(v)
		if len(itens) == 0 {
			return nil, "", "informe ao menos um"
		}
		return itens, strings.Join(itens, ", "), ""
	}
	if texto == "" {
		return nil, "", "vazio"
	}
	return texto, texto, ""
}

func rotulos(ops []Opcao) string {
	var r []string
	for _, o := range ops {
		r = append(r, o.Rotulo)
	}
	return strings.Join(r, ", ")
}

func casarOpcao(texto string, ops []Opcao) (Opcao, bool) {
	t := normalizar(texto)
	if t == "" {
		return Opcao{}, false
	}
	for _, o := range ops {
		if normalizar(o.Valor) == t || normalizar(o.Rotulo) == t {
			return o, true
		}
	}
	// número da opção ("2") ou rótulo contido ("salao" em "Salão de festas")
	if n, err := strconv.Atoi(t); err == nil && n >= 1 && n <= len(ops) {
		return ops[n-1], true
	}
	var achada *Opcao
	for i := range ops {
		r := normalizar(ops[i].Rotulo)
		if strings.Contains(r, t) || strings.Contains(t, r) {
			if achada != nil {
				return Opcao{}, false // ambíguo
			}
			achada = &ops[i]
		}
	}
	if achada != nil {
		return *achada, true
	}
	return Opcao{}, false
}

var acentos = strings.NewReplacer("á", "a", "à", "a", "â", "a", "ã", "a", "é", "e", "ê", "e", "í", "i", "ó", "o", "ô", "o", "õ", "o", "ú", "u", "ü", "u", "ç", "c")

func normalizar(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = acentos.Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

func listaDe(v any) []string {
	switch x := v.(type) {
	case []any:
		var out []string
		for _, it := range x {
			if t := strings.TrimSpace(fmt.Sprint(it)); t != "" {
				out = append(out, t)
			}
		}
		return out
	case []string:
		return x
	}
	t := strings.TrimSpace(fmt.Sprint(v))
	if t == "" {
		return nil
	}
	t = regexp.MustCompile(`(?i)\s+e\s+`).ReplaceAllString(t, ",")
	var out []string
	for _, p := range strings.Split(t, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func booleano(v any) (bool, bool) {
	switch b := v.(type) {
	case bool:
		return b, true
	}
	switch normalizar(fmt.Sprint(v)) {
	case "sim", "s", "true", "yes", "vai", "vou", "tem", "com", "claro", "1":
		return true, true
	case "nao", "n", "false", "no", "sem", "nenhum", "nenhuma", "0":
		return false, true
	}
	return false, false
}

var numerais = map[string]float64{"um": 1, "uma": 1, "dois": 2, "duas": 2, "tres": 3, "quatro": 4, "cinco": 5, "seis": 6, "sete": 7, "oito": 8, "nove": 9, "dez": 10, "quinze": 15, "vinte": 20, "trinta": 30}

func numeroPorExtenso(t string) (float64, bool) {
	for _, p := range strings.Fields(normalizar(t)) {
		if n, ok := numerais[p]; ok {
			return n, true
		}
		if n, err := strconv.ParseFloat(p, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}

var meses = []string{"", "janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto", "setembro", "outubro", "novembro", "dezembro"}

// Agora é injetável nos testes.
var Agora = time.Now

var LocalidadeSaoPaulo = func() *time.Location {
	localidade, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		return time.FixedZone("BRT", -3*60*60)
	}
	return localidade
}()

func NoFusoSaoPaulo(t time.Time) time.Time {
	return t.In(LocalidadeSaoPaulo)
}

func agoraSaoPaulo() time.Time {
	return NoFusoSaoPaulo(Agora())
}

func ParseData(t string) (time.Time, error) {
	t = strings.TrimSpace(t)
	for _, f := range []string{"2006-01-02", "02/01/2006", "02/01/06", "2006-01-02T15:04:05Z07:00"} {
		if d, err := time.Parse(f, t); err == nil {
			return d, nil
		}
	}
	hoje := agoraSaoPaulo()
	if m := regexp.MustCompile(`^(\d{1,2})/(\d{1,2})$`).FindStringSubmatch(t); m != nil {
		d, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		return proximaData(hoje, d, mo)
	}
	n := normalizar(t)
	if m := regexp.MustCompile(`^(?:dia )?(\d{1,2}) de ([a-z]+)(?: de (\d{4}))?$`).FindStringSubmatch(n); m != nil {
		d, _ := strconv.Atoi(m[1])
		for i, nome := range meses {
			if i > 0 && normalizar(nome) == m[2] {
				if m[3] != "" {
					y, _ := strconv.Atoi(m[3])
					return time.Date(y, time.Month(i), d, 0, 0, 0, 0, hoje.Location()), nil
				}
				return proximaData(hoje, d, i)
			}
		}
	}
	switch n {
	case "hoje":
		return hoje, nil
	case "amanha":
		return hoje.AddDate(0, 0, 1), nil
	}
	return time.Time{}, errors.New("data inválida")
}

// proximaData: dia/mês sem ano é a próxima ocorrência (este ano, ou o próximo se já passou).
func proximaData(hoje time.Time, dia, mes int) (time.Time, error) {
	if mes < 1 || mes > 12 || dia < 1 || dia > 31 {
		return time.Time{}, errors.New("data inválida")
	}
	d := time.Date(hoje.Year(), time.Month(mes), dia, 0, 0, 0, 0, hoje.Location())
	if d.Day() != dia || int(d.Month()) != mes { // 31/02 "normaliza" para março: não vale
		return time.Time{}, errors.New("data inválida")
	}
	if d.Before(hoje.Truncate(24 * time.Hour)) {
		d = d.AddDate(1, 0, 0)
	}
	return d, nil
}

func dataPorExtenso(t time.Time) string {
	return fmt.Sprintf("%d de %s de %d", t.Day(), meses[t.Month()], t.Year())
}

// ---- templates -------------------------------------------------------------------------

// Vars monta o contexto dos templates: valores, rótulos (<slot>_label) e dados.
func (ct *Contrato) Vars(p *Pedido) map[string]any {
	vars := map[string]any{}
	for nome := range ct.Slots {
		vars[nome] = ""
		vars[nome+"_label"] = ""
	}
	for k, v := range p.Valores {
		vars[k] = v
		vars[k+"_label"] = p.Rotulos[k]
	}
	for k, v := range p.Dados {
		vars[k] = v
	}
	return vars
}

// Render aplica um template do caso.yaml ({{.area_label}}, {{.reserva.protocolo}}).
func Render(texto string, vars map[string]any) (string, error) {
	tpl, err := template.New("t").Option("missingkey=zero").Funcs(template.FuncMap{"dateTime": DataHoraRelativa, "dateLabel": rotuloDataVisita, "campo": campoDoResultado}).Parse(texto)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := tpl.Execute(&b, vars); err != nil {
		return "", err
	}
	return strings.TrimSpace(strings.ReplaceAll(b.String(), "<no value>", "")), nil
}

func campoDoResultado(valor any, caminho ...string) any {
	for _, nome := range caminho {
		objeto, ok := valor.(map[string]any)
		if !ok {
			return nil
		}
		valor = objeto[nome]
	}
	return valor
}

// ParamsDe monta os parâmetros de um recurso a partir de `with`: "{{.x}}" renderiza,
// "$lista" passa o valor inteiro, o resto vai como está.
func (ct *Contrato) ParamsDe(with map[string]any, p *Pedido) (map[string]any, error) {
	vars := ct.Vars(p)
	out := map[string]any{}
	for k, v := range with {
		valor, incluir, err := parametroRenderizado(v, vars, p)
		if err != nil {
			return nil, fmt.Errorf("param %s: %w", k, err)
		}
		if incluir {
			out[k] = valor
		}
	}
	return out, nil
}

func parametroRenderizado(value any, vars map[string]any, p *Pedido) (any, bool, error) {
	switch v := value.(type) {
	case string:
		if strings.HasPrefix(v, "$") {
			valor, ok := p.Valores[strings.TrimPrefix(v, "$")]
			return valor, ok, nil
		}
		r, err := Render(v, vars)
		return r, r != "", err
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			valor, incluir, err := parametroRenderizado(item, vars, p)
			if err != nil {
				return nil, false, err
			}
			if incluir {
				out[key] = valor
			}
		}
		return out, true, nil
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			valor, incluir, err := parametroRenderizado(item, vars, p)
			if err != nil {
				return nil, false, err
			}
			if incluir {
				out = append(out, valor)
			}
		}
		return out, true, nil
	default:
		return value, true, nil
	}
}

func DataHoraRelativa(data, limite string) (string, error) {
	data = normalizar(data)
	hoje := agoraSaoPaulo()
	dia := time.Date(hoje.Year(), hoje.Month(), hoje.Day(), 0, 0, 0, 0, hoje.Location())
	if data == "amanha" {
		dia = dia.AddDate(0, 0, 1)
	} else if t, err := time.ParseInLocation("2006-01-02", data, hoje.Location()); err == nil {
		dia = t
	}
	base := time.Date(hoje.Year(), hoje.Month(), hoje.Day(), 0, 0, 0, 0, hoje.Location())
	distancia := int(dia.Sub(base).Hours() / 24)
	if distancia < 0 || distancia > 1 {
		return "", errors.New("liberações para depois de amanhã ou datas futuras devem ser feitas pelo app Gruvi: https://gruvi.link/guest")
	}
	var horario time.Time
	if limite == "inicio" && distancia == 0 {
		horario = hoje
	} else if limite == "inicio" {
		horario = dia
	} else {
		horario = time.Date(dia.Year(), dia.Month(), dia.Day(), 23, 59, 0, 0, dia.Location())
	}
	return horario.UTC().Format("2006-01-02 15:04"), nil
}

func rotuloDataVisita(value any) string {
	local := agoraSaoPaulo()
	dia, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(fmt.Sprint(value)), local.Location())
	if err != nil {
		return fmt.Sprint(value)
	}
	hoje := local
	base := time.Date(hoje.Year(), hoje.Month(), hoje.Day(), 0, 0, 0, 0, hoje.Location())
	data := time.Date(dia.Year(), dia.Month(), dia.Day(), 0, 0, 0, 0, hoje.Location())
	switch int(data.Sub(base).Hours() / 24) {
	case 0:
		return "hoje"
	case 1:
		return "amanhã"
	default:
		return dataPorExtenso(dia)
	}
}
