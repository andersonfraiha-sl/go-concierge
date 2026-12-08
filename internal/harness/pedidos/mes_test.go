package pedidos

import (
	"context"
	"testing"
	"time"
)

func TestMesDaMensagem(t *testing.T) {
	agora := time.Date(2027, 1, 1, 1, 30, 0, 0, time.UTC)
	for _, tc := range []struct{ texto, esperado string }{
		{"boleto de 2026-10", "2026-10"},
		{"mês passado", "2026-11"},
		{"este mês", "2026-12"},
		{"próximo mês", "2027-01"},
		{"outubro de 2026", "2026-10"},
		{"10/2026", "2026-10"},
		{"outubro", ""},
		{"2026-13", ""},
		{"2026-10-12", ""},
		{"2026-10 ou 2026-11", ""},
		{"outubro ou 2026-11", ""},
	} {
		t.Run(tc.texto, func(t *testing.T) {
			got, ok := mesDaMensagem(tc.texto, agora)
			if got != tc.esperado || ok != (tc.esperado != "") {
				t.Fatalf("mes=%q ok=%v; esperado %q", got, ok, tc.esperado)
			}
		})
	}
}

func TestRegrasAproveitaMesInformado(t *testing.T) {
	caso := CasoResumo{ID: "boleto", Keywords: []string{"boleto"}, Slots: []*Slot{{Nome: "mes", Tipo: "month"}}}
	out, err := (Regras{}).Extrair(context.Background(), Entrada{Mensagem: "quero boleto do mês passado", Casos: []CasoResumo{caso}, Agora: time.Date(2027, 1, 1, 1, 30, 0, 0, time.UTC)})
	if err != nil || len(out.Pedidos) != 1 || out.Pedidos[0].Valores["mes"] != "2026-11" {
		t.Fatalf("extração=%+v erro=%v", out, err)
	}
}

func TestSlotMonthValida(t *testing.T) {
	slot := Slot{Tipo: "month"}
	if valor, _, motivo := slot.Validar("10/2026", nil); valor != "2026-10" || motivo != "" {
		t.Fatalf("valor=%v motivo=%q", valor, motivo)
	}
	if _, _, motivo := slot.Validar("outubro", nil); motivo == "" {
		t.Fatal("mês sem ano aceito")
	}
}
