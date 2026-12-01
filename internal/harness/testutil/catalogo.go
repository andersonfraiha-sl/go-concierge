package testutil

import (
	"os"
	"path/filepath"
	"testing"

	"go-concierge/internal/testutil/semente"
)

const Caso = `id: solicitacao_teste
name: Solicitação de teste
summary: Solicitação sintética para testar o motor.
visibility: private
description: Solicitação sintética.
keywords: [solicitar, solicitação]
params:
  - name: data
    title: Data solicitada
    ask: Para qual data? (dd/mm)
    validate: date
steps:
  - resource: unidades.listar
    save_as: unidades
  - choose:
      param: unidade
      reuse: always
      title: Unidade
      from: unidades
      label: label
      value: id
      ask: Qual unidade?
  - resource: opcoes.listar
    save_as: opcoes
  - choose:
      param: opcao
      title: Opção
      from: opcoes
      label: nome
      value: id
      ask: Qual opção você quer solicitar?
  - collect: [data]
  - confirm: "Confirma a solicitação de {{.opcao_label}} em {{.data_label}} para {{.unidade_label}}? (sim/não)"
  - resource: solicitacoes.executar
    with:
      unidade_id: "{{.unidade}}"
      opcao_id: "{{.opcao}}"
      data: "{{.data}}"
    save_as: resultado
output: "Solicitação confirmada: {{.opcao_label}} em {{.data_label}} ({{.unidade_label}}). Protocolo: {{.resultado.protocolo}}."
`

const segundoCaso = `id: segundo_teste
name: Segundo pedido de teste
summary: Segundo pedido sintético.
visibility: private
description: Segundo pedido sintético.
keywords: [segundo pedido]
params:
  - name: data_segundo
    title: Data do segundo pedido
    ask: Qual data para o segundo pedido?
    validate: date
  - name: periodo
    title: Período
    ask: Qual período?
    options:
      - value: manha
        label: Manhã
      - value: tarde
        label: Tarde
steps:
  - resource: unidades.listar
    save_as: unidades
  - choose:
      param: unidade
      reuse: always
      title: Unidade
      from: unidades
      label: label
      value: id
      ask: Qual unidade?
  - collect: [data_segundo, periodo]
  - confirm: "Confirma o segundo pedido? (sim/não)"
  - resource: solicitacoes.executar
    with:
      unidade_id: "{{.unidade}}"
      data: "{{.data_segundo}}"
      periodo: "{{.periodo}}"
    save_as: resultado
output: "Pedido recebido: {{.resultado.protocolo}}"
`

func CasoArquivo(t testing.TB) string {
	t.Helper()
	caminho := filepath.Join(t.TempDir(), "caso.yaml")
	if err := os.WriteFile(caminho, []byte(Caso), 0o600); err != nil {
		t.Fatal(err)
	}
	return caminho
}

func Catalogo(t testing.TB) string {
	t.Helper()
	raiz := semente.Copiar(t)
	for _, agente := range []struct{ nome, caso, recursos string }{
		{"solicitacao-teste", Caso, "- unidades.listar\n- opcoes.listar\n"},
		{"segundo-teste", segundoCaso, "- unidades.listar\n"},
	} {
		dir := filepath.Join(raiz, "agentes", "concierge", "agentes", agente.nome)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		arquivos := map[string]string{
			"agent.yaml": "nome: " + agente.nome + "\ntipo: operador\ndescricao: Agente sintético de teste.\nrecursos:\n" + agente.recursos,
			"caso.yaml":  agente.caso,
		}
		for nome, conteudo := range arquivos {
			if err := os.WriteFile(filepath.Join(dir, nome), []byte(conteudo), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	arquivo := filepath.Join(raiz, "nexus", "cond-001.yaml")
	f, err := os.OpenFile(arquivo, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\n- name: opcoes.listar\n  kind: api\n  write: false\n  amostra:\n  - id: azul\n    nome: Opção azul\n  - id: verde\n    nome: Opção verde\n- name: solicitacoes.executar\n  kind: api\n  write: true\n")
	if err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return raiz
}
