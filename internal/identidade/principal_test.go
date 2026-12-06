package identidade

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"
)

func TestProvaDeIntegracaoVerificaOrigemPropositoEValidade(t *testing.T) {
	a, err := NovaAutoridade()
	if err != nil {
		t.Fatal(err)
	}
	prova, err := a.EmitirIntegracao()
	if err != nil || !a.Verificador().VerificarIntegracao(prova) {
		t.Fatalf("prova válida: %v", err)
	}
	assinar := func(p principal) string {
		bruto, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		valor := base64.RawURLEncoding.EncodeToString(bruto)
		mac := hmac.New(sha256.New, a.segredo[:])
		_, _ = mac.Write([]byte(valor))
		return valor + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	}
	for nome, invalida := range map[string]string{
		"assinatura adulterada": prova + "x",
		"propósito incorreto":   assinar(principal{Usuario: "integracao", Proposito: "outra-api", Expira: time.Now().Add(time.Minute).Unix()}),
		"expirada":              assinar(principal{Usuario: "integracao", Proposito: "concierge-integracao-dados-v1", Expira: time.Now().Add(-time.Second).Unix()}),
		"sujeito incorreto":     assinar(principal{Usuario: "outro", Proposito: "concierge-integracao-dados-v1", Expira: time.Now().Add(time.Minute).Unix()}),
	} {
		t.Run(nome, func(t *testing.T) {
			if a.Verificador().VerificarIntegracao(invalida) {
				t.Fatal("prova inválida aceita")
			}
		})
	}
	outro, err := NovaAutoridade()
	if err != nil {
		t.Fatal(err)
	}
	if outro.Verificador().VerificarIntegracao(prova) {
		t.Fatal("prova de outro processo aceita")
	}
	if _, ok := Prova(ComoRuntime(ComProva(context.Background(), prova))); ok {
		t.Fatal("prova de integração vazou para runtime")
	}
}
