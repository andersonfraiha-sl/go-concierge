package agentes

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"go-concierge/internal/harness/memoria"
	semente "go-concierge/seeds/catalogo"
)

func extratorQueResponde(texto string) *ExtratorLLM {
	return &ExtratorLLM{gerar: func(context.Context, []*schema.Message) (*schema.Message, error) {
		return schema.AssistantMessage(texto, nil), nil
	}}
}

func TestExtratorUsaPoliticaDoTurnoEConservaMemoria(t *testing.T) {
	var recebidas []*schema.Message
	e := &ExtratorLLM{gerar: func(_ context.Context, msgs []*schema.Message) (*schema.Message, error) {
		recebidas = msgs
		return schema.AssistantMessage(`{"fatos":[]}`, nil), nil
	}}
	atual := memoria.Memoria{Fatos: []memoria.Fato{{Chave: "pets", Texto: "tem cachorro"}}}
	ctx := memoria.ComPolitica(t.Context(), "política personalizada")
	if _, err := e.Extrair(ctx, "mensagem", "resposta", atual); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(recebidas[0].Content, "política personalizada\n\n") || !strings.Contains(recebidas[0].Content, `{"fatos":[{"chave":"...","texto":"...","confianca":0.0}]}`) || !strings.Contains(recebidas[1].Content, "tem cachorro") {
		t.Fatalf("mensagens = %+v", recebidas)
	}
	if _, err := e.Extrair(t.Context(), "mensagem", "resposta", atual); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(recebidas[0].Content, strings.TrimSpace(semente.PoliticaMemoriaPadrao)+"\n\n") {
		t.Fatal("política padrão não utilizada")
	}
}

func TestExtratorLLMRespostaForaDoFormato(t *testing.T) {
	fatos, err := extratorQueResponde("não sei").Extrair(t.Context(), "oi", "olá", memoria.Memoria{})

	if !errors.Is(err, memoria.ErrRespostaForaDoFormato) || fatos != nil {
		t.Fatalf("Extrair = %v %v, want nil e ErrRespostaForaDoFormato", fatos, err)
	}
}

func TestExtratorLLMFiltraConfiancaBaixa(t *testing.T) {
	resposta := "```json\n{\"fatos\":[{\"chave\":\"pets\",\"texto\":\"tem um cachorro\",\"confianca\":0.9},{\"chave\":\"veiculo\",\"texto\":\"talvez um carro\",\"confianca\":0.3}]}\n```"

	fatos, err := extratorQueResponde(resposta).Extrair(t.Context(), "tenho um cachorro", "anotado", memoria.Memoria{})

	if err != nil || len(fatos) != 1 || fatos[0].Chave != "pets" {
		t.Fatalf("Extrair = %+v %v", fatos, err)
	}
}
