package pedidos

import "testing"

func TestAplicarSelectBinarioNaColeta(t *testing.T) {
	const campo = "reutilizar_motivo"
	slot := &Slot{Nome: campo, Tipo: "select", Opcoes: []Opcao{{Valor: "nao", Rotulo: "não"}, {Valor: "sim", Rotulo: "sim"}}}
	ct := &Contrato{Slots: map[string]*Slot{campo: slot}, Ordem: []string{campo}}
	for _, tc := range []struct {
		nome     string
		entrada  any
		esperado string
	}{
		{"booleano positivo", true, "sim"},
		{"booleano negativo", false, "nao"},
		{"opção textual", "sim", "sim"},
		{"rótulo textual", "não", "nao"},
	} {
		t.Run(tc.nome, func(t *testing.T) {
			p := &Pedido{Pendencia: &Pendencia{Slot: campo}}
			rejeitados := Aplicar(ct, p, map[string]any{campo: tc.entrada}, OrigemMorador)
			if len(rejeitados) != 0 || p.Valores[campo] != tc.esperado || p.Confirmacao != nil {
				t.Fatalf("rejeitados=%v valores=%v confirmação=%v", rejeitados, p.Valores, p.Confirmacao)
			}
		})
	}
	outro := Slot{Tipo: "select", Opcoes: []Opcao{{Valor: "GUEST"}, {Valor: "SERVICE_PROVIDER"}}}
	if _, _, motivo := outro.Validar(true, nil); motivo == "" {
		t.Fatal("booleano aceito como categoria de visita")
	}
}
