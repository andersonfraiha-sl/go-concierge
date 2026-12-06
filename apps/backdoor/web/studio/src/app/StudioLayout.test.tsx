import { screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { json, responderCom } from '@/test/fetchFalso';
import { renderComProvedores } from '@/test/render';
import { StudioLayout } from './StudioLayout';

describe('StudioLayout', () => {
  it('mostraStudioNoTopoECincoItensDeNavegacao', async () => {
    renderComProvedores(<StudioLayout />);

    expect(screen.getByText('Studio')).toBeInTheDocument();
    await screen.findByRole('link', { name: 'Casos de uso' });
    const rotulos = ['Concierge', 'Casos de uso', 'Recursos', 'Conteúdo', 'Avançado'];
    for (const rotulo of rotulos) {
      expect(screen.getByRole('link', { name: rotulo })).toBeInTheDocument();
    }
    expect(screen.queryByRole('link', { name: 'Atendente' })).not.toBeInTheDocument();
  });

  it('iniciaRecolhidoQuandoHaPreferenciaGravada', () => {
    localStorage.setItem('studio.menuRecolhido', 'true');

    renderComProvedores(<StudioLayout />);

    expect(screen.getByRole('button', { name: 'Expandir menu' })).toBeInTheDocument();
  });

  it('recolheOMenuELembraAPreferencia', async () => {
    const { user } = renderComProvedores(<StudioLayout />);

    await user.click(screen.getByRole('button', { name: 'Recolher menu' }));

    expect(screen.getByRole('button', { name: 'Expandir menu' })).toBeInTheDocument();
    expect(localStorage.getItem('studio.menuRecolhido')).toBe('true');
  });

  it('placesCopilotLeftOfContent', async () => {
    localStorage.setItem('studio.copilotoAberto', 'true');
    responderCom({
      'GET /api/copiloto/estado': () => json({ disponivel: true }),
    });

    renderComProvedores(<StudioLayout />);

    const painel = await screen.findByRole('complementary', { name: 'Copiloto' });
    const conteudo = screen.getByRole('main');
    const menu = screen.getByRole('navigation', { name: 'Menu principal' });
    expect(menu.compareDocumentPosition(painel)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(painel.compareDocumentPosition(conteudo)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  });
});
