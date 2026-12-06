import { screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { caminhoDeRegra } from '@/catalogo/contratos';
import { digitarNoFim } from '@/test/editorRico';
import { json, responderCom } from '@/test/fetchFalso';
import { renderComProvedores } from '@/test/render';
import { BoasVindasAba } from './BoasVindasAba';

const ASSISTENTE = 'concierge';
const CAMINHO_BOAS_VINDAS = caminhoDeRegra('boas-vindas.md');

const montar = () => renderComProvedores(<BoasVindasAba assistente={ASSISTENTE} />);

const rotasBase = () => ({
  'GET /api/arquivo': () => json({ caminho: CAMINHO_BOAS_VINDAS, conteudo: 'Oi, morador!' }),
});

describe('BoasVindasAba', () => {
  it('savesWelcomeTextOneSecondAfterTyping', async () => {
    const corpos: unknown[] = [];
    responderCom({
      ...rotasBase(),
      'PUT /api/arquivo': async (req: Request) => {
        corpos.push(await req.json());
        return json({ salvo: CAMINHO_BOAS_VINDAS });
      },
    });
    const { user } = montar();
    const campo = await screen.findByRole('textbox', { name: 'Mensagem de boas-vindas' });
    await waitFor(() => expect(campo).toHaveAttribute('aria-readonly', 'false'));
    await digitarNoFim(user, campo, ' Tudo bem?');
    expect(corpos).toEqual([]);
    await waitFor(() => expect(corpos).toHaveLength(1), { timeout: 3000 });
    expect(corpos).toEqual([
      { agente: ASSISTENTE, caminho: CAMINHO_BOAS_VINDAS, conteudo: 'Oi, morador! Tudo bem?' },
    ]);
  });

  it('createsWelcomeFileWhenMissing', async () => {
    const corpos: unknown[] = [];
    responderCom({
      ...rotasBase(),
      'GET /api/arquivo': () => json({ codigo: 'NAO_ENCONTRADO', mensagem: 'sem arquivo' }, 404),
      'PUT /api/arquivo': async (req: Request) => {
        corpos.push(await req.json());
        return json({ salvo: CAMINHO_BOAS_VINDAS });
      },
    });
    const { user } = montar();
    const campo = await screen.findByRole('textbox', { name: 'Mensagem de boas-vindas' });
    expect(campo.textContent).toBe('');
    await digitarNoFim(user, campo, 'Oi!');
    await waitFor(() => expect(corpos).toHaveLength(1), { timeout: 3000 });
    expect(corpos).toEqual([{ agente: ASSISTENTE, caminho: CAMINHO_BOAS_VINDAS, conteudo: 'Oi!' }]);
  });
});
