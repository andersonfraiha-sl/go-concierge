package conciergeapi

import (
	"math"
	"sync"
	"time"
)

// Guarda de custo do Copiloto: cada chamada ao modelo é paga e pode levar quase um minuto.

const (
	chamadasSimultaneasCopiloto = 4
	chamadasPorMinutoCopiloto   = 10
	esperaSemVagaCopiloto       = 5 * time.Second
)

type limiteDoCopiloto struct {
	vagas chan struct{}
	agora func() time.Time
	mu    sync.Mutex
	balde balde
}

// balde de fichas: enche chamadasPorMinutoCopiloto por minuto, até esse teto.
type balde struct {
	fichas float64
	em     time.Time
}

func novoLimiteDoCopiloto(agora func() time.Time) *limiteDoCopiloto {
	return &limiteDoCopiloto{vagas: make(chan struct{}, chamadasSimultaneasCopiloto), agora: agora}
}

// ocuparVaga tenta uma das vagas simultâneas; ok=false quando todas estão em uso. liberar
// devolve a vaga.
func (l *limiteDoCopiloto) ocuparVaga() (liberar func(), ok bool) {
	select {
	case l.vagas <- struct{}{}:
		return func() { <-l.vagas }, true
	default:
		return nil, false
	}
}

func (l *limiteDoCopiloto) tirarFicha() (espera time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := encher(l.balde, l.agora())
	if b.fichas < 1 {
		l.balde = b
		return esperaPorFicha(b.fichas), false
	}
	b.fichas--
	l.balde = b
	return 0, true
}

func encher(b balde, agora time.Time) balde {
	if b.em.IsZero() {
		return balde{fichas: chamadasPorMinutoCopiloto, em: agora}
	}
	porSegundo := float64(chamadasPorMinutoCopiloto) / 60
	fichas := math.Min(chamadasPorMinutoCopiloto, b.fichas+agora.Sub(b.em).Seconds()*porSegundo)
	return balde{fichas: fichas, em: agora}
}

func esperaPorFicha(fichas float64) time.Duration {
	segundos := (1 - fichas) * 60 / chamadasPorMinutoCopiloto
	return time.Duration(math.Ceil(segundos)) * time.Second
}
