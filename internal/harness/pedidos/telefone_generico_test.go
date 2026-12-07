package pedidos

import (
	"context"
	"encoding/json"
	"testing"

	okf "go-concierge/internal/harness/conteudo"
)

func TestTelefoneGenericoValidaECanoniza(t *testing.T) {
	slot := &Slot{Nome: "contato_de_retorno", Tipo: "phone"}
	for _, teste := range []struct {
		nome, entrada, esperado string
		valido                  bool
	}{
		{"brasileiro com número local de oito dígitos iniciado em 9", "(19) 9876-5432", "5519998765432", true},
		{"brasileiro com número local de nove dígitos", "(19) 98765-4321", "5519987654321", true},
		{"ddi brasileiro já presente", "+55 (19) 98765-4321", "5519987654321", true},
		{"entrada de onze dígitos recebe ddi brasileiro", "+1 (212) 555-0123", "5512125550123", true},
		{"ddi estrangeiro de doze dígitos", "+44 1234 567890", "441234567890", true},
		{"sem ddd", "987654321", "", false},
	} {
		t.Run(teste.nome, func(t *testing.T) {
			valor, _, motivo := slot.Validar(teste.entrada, nil)
			if !teste.valido {
				if motivo == "" {
					t.Fatalf("telefone %q foi aceito como %v", teste.entrada, valor)
				}
				return
			}
			if motivo != "" || valor != teste.esperado {
				t.Fatalf("telefone %q: valor=%v, motivo=%q; esperado %q", teste.entrada, valor, motivo, teste.esperado)
			}
		})
	}
}

type ambienteTelefoneGenerico struct {
	recurso     string
	params      map[string]any
	confirmacao string
	chamadas    int
}

func (a *ambienteTelefoneGenerico) Chamar(_ context.Context, _, recurso string, params map[string]any, confirmacao string) (any, error) {
	a.recurso = recurso
	a.params = params
	a.confirmacao = confirmacao
	a.chamadas++
	return map[string]any{"protocolo": "CT-42"}, nil
}

func TestPhoneGenericoNoCasoYamlEAtendimento(t *testing.T) {
	caso, err := okf.ParseCaso([]byte(`id: contato_generico
name: Cadastro de contato
params:
  - name: contato_de_retorno
    title: Telefone para retorno
    ask: Qual telefone devo usar para retornar?
    type: phone
steps:
  - collect: contato_de_retorno
  - confirm: "Confirma o telefone {{.contato_de_retorno}}?"
  - resource: contatos.registrar
    with:
      telefone_escolhido: "{{.contato_de_retorno}}"
    save_as: cadastro
output: "Cadastro {{.cadastro.protocolo}} concluído."
`))
	if err != nil {
		t.Fatal(err)
	}
	ct, err := ContratoDe(caso)
	if err != nil {
		t.Fatal(err)
	}
	slot := ct.Slots["contato_de_retorno"]
	if slot == nil || slot.Tipo != "phone" {
		t.Fatalf("campo phone arbitrário não compilado: %+v", slot)
	}

	p := &Pedido{
		Caso: caso.ID, CasoNome: caso.Name, Estado: Coletando,
		Valores: map[string]any{}, Rotulos: map[string]string{}, Origens: map[string]string{},
	}
	amb := &ambienteTelefoneGenerico{}
	ctx := context.Background()

	saida := Avancar(ctx, ct, p, nil, amb)
	if saida.Tipo != "pergunta" || saida.Slot != slot.Nome || p.Estado != Coletando || p.Pendencia == nil {
		t.Fatalf("estado inicial de coleta: saída=%+v pedido=%+v", saida, p)
	}

	if rejeitados := Aplicar(ct, p, map[string]any{slot.Nome: "987654321"}, OrigemMorador); rejeitados[slot.Nome] == "" {
		t.Fatalf("telefone sem DDD não foi rejeitado: valores=%v", p.Valores)
	}
	saida = Avancar(ctx, ct, p, nil, amb)
	if saida.Tipo != "pergunta" || p.Pendencia.Motivo == "" || p.Pendencia.Slot != slot.Nome {
		t.Fatalf("correção não manteve pendência: saída=%+v pendência=%+v", saida, p.Pendencia)
	}

	if rejeitados := Aplicar(ct, p, map[string]any{slot.Nome: "(19) 98765-4321"}, OrigemMorador); len(rejeitados) != 0 {
		t.Fatalf("telefone válido rejeitado: %v", rejeitados)
	}
	if p.Valores[slot.Nome] != "5519987654321" {
		t.Fatalf("telefone brasileiro não foi normalizado na coleta: %v", p.Valores[slot.Nome])
	}
	p.Valores[slot.Nome] = "+55 (19) 98765-4321"
	serializado, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var relido Pedido
	if err := json.Unmarshal(serializado, &relido); err != nil {
		t.Fatal(err)
	}
	p = &relido

	saida = Avancar(ctx, ct, p, nil, amb)
	if saida.Tipo != "confirmar" || p.Estado != Confirmando || p.Valores[slot.Nome] != "5519987654321" {
		t.Fatalf("telefone relido ou confirmação incorretos: saída=%+v estado=%q valores=%v", saida, p.Estado, p.Valores)
	}
	if amb.chamadas != 0 {
		t.Fatalf("recurso foi executado antes da confirmação: %+v", amb)
	}

	Confirmar(p, "sim", OrigemMorador)
	saida = Avancar(ctx, ct, p, nil, amb)
	if saida.Tipo != "concluido" || p.Estado != Concluido {
		t.Fatalf("pedido não concluiu após confirmação: saída=%+v estado=%q", saida, p.Estado)
	}
	if amb.chamadas != 1 || amb.recurso != "contatos.registrar" || amb.confirmacao != "sim" || amb.params["telefone_escolhido"] != "5519987654321" {
		t.Fatalf("payload do recurso genérico: chamadas=%d recurso=%q confirmação=%q params=%v", amb.chamadas, amb.recurso, amb.confirmacao, amb.params)
	}
}
