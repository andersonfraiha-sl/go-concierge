package conciergeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"go-concierge/internal/entrada"
)

type senderMidiaTeste struct {
	chamadas atomic.Int32
	conteudo entrada.ConteudoSaida
	err      error
}

func (s *senderMidiaTeste) Enviar(context.Context, entrada.Destino, string) error {
	s.chamadas.Add(1)
	return s.err
}
func (s *senderMidiaTeste) EnviarConteudo(_ context.Context, _ entrada.Destino, c entrada.ConteudoSaida) error {
	s.conteudo = c
	s.chamadas.Add(1)
	return s.err
}
func enviarComandoTeste(t *testing.T, endpoint, token string, cmd entrada.ComandoSaida) (int, entrada.ResultadoSaida) {
	t.Helper()
	raw, _ := json.Marshal(cmd)
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var resultado entrada.ResultadoSaida
	if res.StatusCode == 200 {
		if err := json.NewDecoder(res.Body).Decode(&resultado); err != nil {
			t.Fatal(err)
		}
	}
	return res.StatusCode, resultado
}
func TestMidiaQRComandoIdempotente(t *testing.T) {
	m := novasMidias("")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /midia/qr/{token}", m.servir)
	publico := httptest.NewServer(mux)
	defer publico.Close()
	m.base = publico.URL
	sender := &senderMidiaTeste{}
	serv, cliente, err := iniciarSaidaHTTP(sender, &transferidorSaidaTeste{}, configSaida{midias: m})
	if err != nil {
		t.Fatal(err)
	}
	defer serv.Fechar(context.Background())
	cmd := entrada.ComandoSaida{Operacao: "enviar", Destino: destinoSaidaTeste(), Chave: "pedido-passo-1", Conteudo: &entrada.ConteudoSaida{Tipo: "imagem", QR: "  AB-123/ç  ", Legenda: "Retirada"}}
	status, res := enviarComandoTeste(t, cliente.URL, cliente.Token, cmd)
	if status != 200 || res.Resultado != "enviada" || sender.chamadas.Load() != 1 || sender.conteudo.Legenda != "Retirada" || sender.conteudo.QR != "" {
		t.Fatalf("resultado=%+v status=%d conteúdo=%+v", res, status, sender.conteudo)
	}
	imgResp, err := http.Get(sender.conteudo.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer imgResp.Body.Close()
	if imgResp.StatusCode != 200 || imgResp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("resposta de imagem: %s", imgResp.Status)
	}
	img, err := png.Decode(imgResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := qrcode.NewQRCodeReader().Decode(bitmap, nil)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.GetText() != cmd.Conteudo.QR {
		t.Fatalf("QR diferente: %q", decoded.GetText())
	}
	_, res = enviarComandoTeste(t, cliente.URL, cliente.Token, cmd)
	if res.Resultado != "enviada" || sender.chamadas.Load() != 1 {
		t.Fatalf("repetição=%+v chamadas=%d", res, sender.chamadas.Load())
	}
	cmd.Conteudo.Legenda = "outra"
	status, _ = enviarComandoTeste(t, cliente.URL, cliente.Token, cmd)
	if status != http.StatusConflict || sender.chamadas.Load() != 1 {
		t.Fatalf("reuso indevido: %d", status)
	}
}
func TestMidiaFalhasEIncerteza(t *testing.T) {
	for _, tc := range []struct {
		nome      string
		conteudo  entrada.ConteudoSaida
		erro      error
		resultado string
		chamadas  int32
	}{
		{"qr vazio", entrada.ConteudoSaida{Tipo: "imagem", QR: "  "}, nil, "invalido", 0},
		{"qr sem URL pública", entrada.ConteudoSaida{Tipo: "imagem", QR: "123"}, nil, "falha", 0},
		{"documento rejeitado", entrada.ConteudoSaida{Tipo: "documento", URL: "https://example.test/boleto.pdf", NomeArquivo: "boleto.pdf"}, errors.New("recusado"), "falha", 1},
		{"documento incerto", entrada.ConteudoSaida{Tipo: "documento", URL: "https://example.test/boleto.pdf"}, &entrada.EntregaIncerta{Erro: errors.New("resposta perdida")}, "incerta", 1},
	} {
		t.Run(tc.nome, func(t *testing.T) {
			sender := &senderMidiaTeste{err: tc.erro}
			serv, cli, err := iniciarSaidaHTTP(sender, &transferidorSaidaTeste{})
			if err != nil {
				t.Fatal(err)
			}
			defer serv.Fechar(context.Background())
			cmd := entrada.ComandoSaida{Operacao: "enviar", Destino: destinoSaidaTeste(), Chave: "um", Conteudo: &tc.conteudo}
			status, res := enviarComandoTeste(t, cli.URL, cli.Token, cmd)
			if tc.resultado == "invalido" {
				if status != 400 {
					t.Fatal(status)
				}
				return
			}
			if status != 200 || res.Resultado != tc.resultado || sender.chamadas.Load() != tc.chamadas {
				t.Fatalf("status=%d resultado=%+v chamadas=%d", status, res, sender.chamadas.Load())
			}
		})
	}
}
func TestMidiaExpira(t *testing.T) {
	m := novasMidias("https://example.test")
	url, err := m.criar("123")
	if err != nil {
		t.Fatal(err)
	}
	token := url[strings.LastIndex(url, "/")+1:]
	m.mu.Lock()
	item := m.imagens[token]
	item.expira = time.Now().Add(-time.Second)
	m.imagens[token] = item
	m.mu.Unlock()
	req := httptest.NewRequest("GET", url, nil)
	req.SetPathValue("token", token)
	w := httptest.NewRecorder()
	m.servir(w, req)
	if w.Code != 404 {
		b, _ := io.ReadAll(w.Result().Body)
		t.Fatalf("%d %s", w.Code, b)
	}
}

func TestRegistroSaidaPendenteNaoRepete(t *testing.T) {
	r := novoRegistroSaida(nil)
	cmd := entrada.ComandoSaida{Operacao: "enviar", Destino: destinoSaidaTeste(), Chave: "efeito", Conteudo: &entrada.ConteudoSaida{Tipo: "documento", URL: "https://example.test/boleto.pdf"}}
	iniciado, _, err := r.iniciar(t.Context(), cmd)
	if err != nil || !iniciado {
		t.Fatalf("primeira reserva: %v %v", iniciado, err)
	}
	iniciado, res, err := r.iniciar(t.Context(), cmd)
	if err != nil || iniciado || res.Resultado != "incerta" {
		t.Fatalf("reserva pendente: %v %+v %v", iniciado, res, err)
	}
	if err := r.concluir(t.Context(), cmd, entrada.ResultadoSaida{Resultado: "enviada"}); err != nil {
		t.Fatal(err)
	}
	iniciado, res, err = r.iniciar(t.Context(), cmd)
	if err != nil || iniciado || res.Resultado != "enviada" {
		t.Fatalf("reserva concluída: %v %+v %v", iniciado, res, err)
	}
}
