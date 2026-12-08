package atendimento

import (
	"context"
	"sync"
	"testing"

	"go-concierge/internal/escopo"
	"go-concierge/internal/harness/pedidos"
)

type storeCASFluxoTeste struct {
	*pedidos.Fake
	mu      sync.Mutex
	revisao int64
}

func (s *storeCASFluxoTeste) Ler(ctx context.Context, c escopo.Contato) (pedidos.Carteira, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cart, err := s.Fake.Ler(ctx, c)
	revisao := s.revisao
	cart.Revisao = &revisao
	return cart, err
}
func (s *storeCASFluxoTeste) Gravar(ctx context.Context, c escopo.Contato, cart pedidos.Carteira) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cart.Revisao != nil && *cart.Revisao != s.revisao {
		return pedidos.ErrRevisaoConflitante
	}
	if err := s.Fake.Gravar(ctx, c, cart); err != nil {
		return err
	}
	s.revisao++
	if cart.Revisao != nil {
		*cart.Revisao = s.revisao
	}
	return nil
}

func (s *storeCASFluxoTeste) RegistrarResultadoEntrega(_ context.Context, _ escopo.Contato, _, _, _ string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revisao++
	return s.revisao, nil
}

func TestTurnoComRevisaoDoResultadoConclui(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, _ := servicoComMCPFluxo(t)
	store := &storeCASFluxoTeste{Fake: svc.Pedidos.(*pedidos.Fake)}
	svc.Pedidos = store
	sender := &senderEntregaCASTeste{aoEnviar: func() error { return nil }}
	svc.Sender = sender
	falar(t, svc, "resultado-1", "qual o código de retirada da minha encomenda?")
	cart, err := store.Ler(context.Background(), contatoDeTeste(t, "adm-a"))
	if err != nil || sender.chamadas != 1 || sender.textos != 0 || len(cart.Pedidos) != 1 || cart.Pedidos[0].Estado != pedidos.Concluido {
		t.Fatalf("resultado não concluiu: carteira=%+v envios=%d mensagens=%d erro=%v", cart, sender.chamadas, sender.textos, err)
	}
}

func TestTurnoReconciliadoNaoEnviaMensagemExtra(t *testing.T) {
	fixarAgoraDoFluxo(t)
	svc, _ := servicoComMCPFluxo(t)
	store := &storeCASFluxoTeste{Fake: svc.Pedidos.(*pedidos.Fake)}
	svc.Pedidos = store
	sender := &senderEntregaCASTeste{}
	sender.aoEnviar = func() error {
		c := contatoDeTeste(t, "adm-a")
		cart, err := store.Ler(context.Background(), c)
		if err != nil {
			return err
		}
		p := cart.Pedidos[0]
		for chave := range p.Fluxo.Entregas {
			if err = pedidos.RegistrarEntrega(p, chave, "incerta"); err != nil {
				return err
			}
			break
		}
		p.Fluxo.Esperando = true
		return store.Gravar(context.Background(), c, cart)
	}
	svc.Sender = sender
	sess := falar(t, svc, "reconciliacao-1", "qual o código de retirada da minha encomenda?")
	if sender.chamadas != 1 || sender.textos != 0 {
		t.Fatalf("despachos=%d mensagens=%d", sender.chamadas, sender.textos)
	}
	if ultimoConcierge(sess).Texto != "" {
		t.Fatalf("resposta adicional: %q", ultimoConcierge(sess).Texto)
	}
	cart, err := store.Ler(context.Background(), contatoDeTeste(t, "adm-a"))
	if err != nil {
		t.Fatal(err)
	}
	if !cart.Pedidos[0].Fluxo.Esperando || len(cart.Pedidos[0].Fluxo.EvidenciasTardias) != 1 {
		t.Fatalf("estado final: %+v", cart.Pedidos[0].Fluxo)
	}
}
