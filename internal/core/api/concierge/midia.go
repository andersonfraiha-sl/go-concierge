package conciergeapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/skip2/go-qrcode"
	"go-concierge/internal/entrada"
	atende "go-concierge/internal/harness/atendimento"
)

type imagemQR struct {
	png    []byte
	expira time.Time
}
type midias struct {
	mu      sync.Mutex
	base    string
	imagens map[string]imagemQR
}

func novasMidias(base string) *midias {
	return &midias{base: strings.TrimRight(base, "/"), imagens: map[string]imagemQR{}}
}
func (m *midias) criar(valor string) (string, error) {
	u, err := url.Parse(m.base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("URL pública de mídia não configurada")
	}
	png, err := qrcode.Encode(valor, qrcode.Medium, 512)
	if err != nil {
		return "", errors.New("não foi possível gerar QR")
	}
	segredo := make([]byte, 24)
	if _, err := rand.Read(segredo); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(segredo)
	m.mu.Lock()
	defer m.mu.Unlock()
	agora := time.Now()
	for k, v := range m.imagens {
		if !agora.Before(v.expira) {
			delete(m.imagens, k)
		}
	}
	if len(m.imagens) >= 1000 {
		return "", errors.New("limite de imagens temporárias atingido")
	}
	m.imagens[token] = imagemQR{png: png, expira: agora.Add(15 * time.Minute)}
	time.AfterFunc(15*time.Minute, func() {
		m.mu.Lock()
		delete(m.imagens, token)
		m.mu.Unlock()
	})
	return m.base + "/midia/qr/" + token, nil
}
func (m *midias) servir(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	item, ok := m.imagens[r.PathValue("token")]
	if ok && !time.Now().Before(item.expira) {
		delete(m.imagens, r.PathValue("token"))
		ok = false
	}
	m.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(item.png)
}

type senderConteudo interface {
	EnviarConteudo(context.Context, entrada.Destino, entrada.ConteudoSaida) error
}

func despacharConteudo(ctx context.Context, sender atende.Sender, destino entrada.Destino, c entrada.ConteudoSaida) error {
	if out, ok := sender.(*atende.Outbox); ok {
		var alvo atende.Sender
		switch destino.Conector {
		case "atende":
			alvo = out.ATENDE
		case "atende-emulado":
			alvo = out.Emulado
		}
		if alvo == nil {
			return errors.New("envio de mídia indisponível para este canal")
		}
		sender = alvo
	}
	s, ok := sender.(senderConteudo)
	if !ok {
		return errors.New("envio de mídia indisponível para este canal")
	}
	return s.EnviarConteudo(ctx, destino, c)
}
func validarConteudo(c entrada.ConteudoSaida) error {
	switch c.Tipo {
	case "texto":
		if strings.TrimSpace(c.Texto) == "" || c.QR != "" || c.URL != "" || c.NomeArquivo != "" || c.Legenda != "" {
			return errors.New("conteúdo de texto inválido")
		}
	case "imagem":
		if strings.TrimSpace(c.QR) == "" || c.URL != "" || c.Texto != "" || c.NomeArquivo != "" {
			return errors.New("conteúdo de imagem inválido")
		}
	case "documento":
		u, err := url.Parse(c.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || strings.TrimSpace(c.URL) != c.URL || c.QR != "" || c.Texto != "" {
			return errors.New("conteúdo de documento inválido")
		}
	default:
		return errors.New("tipo de conteúdo inválido")
	}
	return nil
}

type registroSaida struct {
	pool  *pgxpool.Pool
	mu    sync.Mutex
	itens map[[32]byte]registroItem
}
type registroItem struct {
	digest    [32]byte
	resultado *entrada.ResultadoSaida
}

func novoRegistroSaida(pool *pgxpool.Pool) *registroSaida {
	return &registroSaida{pool: pool, itens: map[[32]byte]registroItem{}}
}
func (r *registroSaida) iniciar(ctx context.Context, cmd entrada.ComandoSaida) (bool, entrada.ResultadoSaida, error) {
	escopo, _ := json.Marshal([]any{cmd.Destino.CompanyID, cmd.Destino.ChannelID, cmd.Destino.Conector, cmd.Chave})
	chave := sha256.Sum256(escopo)
	raw, _ := json.Marshal(cmd)
	digest := sha256.Sum256(raw)
	if r.pool == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		item, ok := r.itens[chave]
		if !ok {
			r.itens[chave] = registroItem{digest: digest}
			return true, entrada.ResultadoSaida{}, nil
		}
		if item.digest != digest {
			return false, entrada.ResultadoSaida{}, errors.New("chave reutilizada para outro comando")
		}
		if item.resultado == nil {
			return false, entrada.ResultadoSaida{Resultado: "incerta", Erro: "comando já despachado sem resultado confirmado"}, nil
		}
		return false, *item.resultado, nil
	}
	tag, err := r.pool.Exec(ctx, `INSERT INTO comandos_saida (chave, digest) VALUES ($1,$2) ON CONFLICT DO NOTHING`, chave[:], digest[:])
	if err != nil {
		return false, entrada.ResultadoSaida{}, err
	}
	if tag.RowsAffected() == 1 {
		return true, entrada.ResultadoSaida{}, nil
	}
	var d []byte
	var resultado []byte
	err = r.pool.QueryRow(ctx, `SELECT digest, resultado FROM comandos_saida WHERE chave=$1`, chave[:]).Scan(&d, &resultado)
	if err != nil {
		return false, entrada.ResultadoSaida{}, err
	}
	if string(d) != string(digest[:]) {
		return false, entrada.ResultadoSaida{}, errors.New("chave reutilizada para outro comando")
	}
	if resultado == nil {
		return false, entrada.ResultadoSaida{Resultado: "incerta", Erro: "comando já despachado sem resultado confirmado"}, nil
	}
	var res entrada.ResultadoSaida
	if err = json.Unmarshal(resultado, &res); err != nil {
		return false, entrada.ResultadoSaida{}, err
	}
	return false, res, nil
}
func (r *registroSaida) concluir(ctx context.Context, cmd entrada.ComandoSaida, res entrada.ResultadoSaida) error {
	escopo, _ := json.Marshal([]any{cmd.Destino.CompanyID, cmd.Destino.ChannelID, cmd.Destino.Conector, cmd.Chave})
	chave := sha256.Sum256(escopo)
	if r.pool == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		item := r.itens[chave]
		item.resultado = &res
		r.itens[chave] = item
		return nil
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return err
	}
	tag, err := r.pool.Exec(ctx, `UPDATE comandos_saida SET resultado=$2 WHERE chave=$1`, chave[:], raw)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	return nil
}
func erroRegistro(err error) entrada.ResultadoSaida {
	return entrada.ResultadoSaida{Resultado: "incerta", Erro: fmt.Sprintf("não foi possível registrar resultado: %v", err)}
}
