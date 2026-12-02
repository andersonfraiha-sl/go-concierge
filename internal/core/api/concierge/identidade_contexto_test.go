package conciergeapi

import (
	"testing"

	"go-concierge/internal/identidade"
)

func TestProvaDeIntegracaoNaoEhProvaDeUsuario(t *testing.T) {
	autoridade, err := identidade.NovaAutoridade()
	if err != nil {
		t.Fatal(err)
	}
	prova, err := autoridade.EmitirIntegracao()
	if err != nil {
		t.Fatal(err)
	}
	if !autoridade.Verificador().VerificarIntegracao(prova) {
		t.Fatal("prova de integração recusada")
	}
}
