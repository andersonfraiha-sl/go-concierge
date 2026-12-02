import { screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { digitarNoFim } from '@/test/editorRico';
import { json, responderCom } from '@/test/fetchFalso';
import { renderComProvedores } from '@/test/render';
import { ConciergePage } from './ConciergePage';
import { ROTULOS_DE_TOM, TONS } from './PersonaAba';

function rotas(
  persona = 'Você é gentil.',
  aoSalvar: (corpo: unknown) => void = () => {},
  extra: Record<string, () => Response | Promise<Response>> = {},
) {
  return {
    'GET /api/skills': () => json({ assistente: 'concierge', skills: [] }),
    'GET /api/agente': () =>
      json({
        agente: {
          caminho: 'concierge',
          nome: 'concierge',
          descricao: '',
          persona,
          tipo: 'orquestrador',
          tipo_declarado: true,
          arquivos: {},
          herdados: {},
          problemas: [],
        },
        recursos: [],
      }),
    // Boas-vindas e Transbordo leem seus arquivos ao montar; sem dado, nascem vazios.
    'GET /api/arquivo': () => json({ codigo: 'NAO_ENCONTRADO', mensagem: 'sem arquivo' }, 404),
    'PUT /api/arquivo': async (req: Request) => {
      aoSalvar(await req.json());
      return json({ salvo: 'persona.md' });
    },
    ...extra,
  };
}

/** A caixa da persona, depois que ela mostra `texto`. */
async function personaCom(texto: string): Promise<HTMLElement> {
  const caixa = await screen.findByRole('textbox', { name: 'Texto da persona' });
  await waitFor(() => expect(caixa).toHaveTextContent(texto));
  return caixa;
}

describe('ConciergePage', () => {
  it('savesPersonaOneSecondAfterTyping', async () => {
    const corpos: unknown[] = [];
    responderCom(rotas('Você é gentil.', (c) => corpos.push(c)));
    const { user } = renderComProvedores(<ConciergePage />);
    const campo = await personaCom('Você é gentil.');
    await digitarNoFim(user, campo, ' Sempre.');
    expect(corpos).toHaveLength(0);
    await waitFor(() => expect(corpos).toHaveLength(1), { timeout: 3000 });
    expect(corpos[0]).toEqual({
      agente: 'concierge',
      caminho: 'persona.md',
      conteudo: 'Você é gentil. Sempre.',
    });
  });

  it('warnsWhenPersonaIsEmpty', async () => {
    responderCom(rotas(''));
    renderComProvedores(<ConciergePage />);
    expect(
      await screen.findByText('Sem persona, o concierge responde sem um jeito próprio de falar.'),
    ).toBeInTheDocument();
  });

  it('fillsPersonaFromTemplate', async () => {
    const corpos: unknown[] = [];
    const modelo = 'Fale como um vizinho prestativo e gentil, sempre pelo primeiro nome.';
    responderCom(
      rotas('', (c) => corpos.push(c), {
        'GET /api/arquivo/modelo': () => json({ caminho: 'persona.md', conteudo: modelo }),
      }),
    );
    const { user } = renderComProvedores(<ConciergePage />);
    await user.click(await screen.findByRole('button', { name: 'Usar o modelo' }));
    await personaCom(modelo);
    await waitFor(() => expect(corpos).toHaveLength(1), { timeout: 3000 });
    expect(corpos[0]).toEqual({ agente: 'concierge', caminho: 'persona.md', conteudo: modelo });
  });

  it.each(Object.entries(TONS) as Array<[keyof typeof TONS, string]>)(
    'pickingToneReplacesToneSentenceOnly(%s)',
    async (tom, frase) => {
      const outraFrase = tom === 'acolhedor' ? TONS.direto : TONS.acolhedor;
      const personaInicial = `Saudação gentil ao morador. ${outraFrase} Encerre desejando um bom dia.`;
      const corpos: unknown[] = [];
      responderCom(rotas(personaInicial, (c) => corpos.push(c)));
      const { user } = renderComProvedores(<ConciergePage />);
      await personaCom(personaInicial);

      await user.click(await screen.findByRole('button', { name: ROTULOS_DE_TOM[tom] }));

      const esperado = `Saudação gentil ao morador. ${frase} Encerre desejando um bom dia.`;
      await personaCom(esperado);
      await waitFor(() => expect(corpos).toHaveLength(1), { timeout: 3000 });
      expect(corpos[0]).toEqual({
        agente: 'concierge',
        caminho: 'persona.md',
        conteudo: esperado,
      });
    },
  );

  it('marksTheToneDetectedInTheCurrentPersonaAsPressed', async () => {
    const personaInicial = `Saudação gentil ao morador. ${TONS.direto} Encerre desejando um bom dia.`;
    responderCom(rotas(personaInicial));
    renderComProvedores(<ConciergePage />);
    await personaCom(personaInicial);
    expect(await screen.findByRole('button', { name: 'Direto' })).toHaveAttribute(
      'aria-pressed',
      'true',
    );
    expect(screen.getByRole('button', { name: 'Acolhedor' })).toHaveAttribute(
      'aria-pressed',
      'false',
    );
  });

  it('showsAllSixConciergeCardsAtOnce', async () => {
    responderCom(rotas());
    renderComProvedores(<ConciergePage />);
    await personaCom('Você é gentil.');
    for (const titulo of [
      'Identidade',
      'Persona e tom de voz',
      'Boas-vindas',
      'Regras gerais',
      'Base de conhecimento comum',
      'Transbordo para atendente',
    ]) {
      expect(screen.getByRole('heading', { name: titulo })).toBeInTheDocument();
    }
    expect(screen.queryByRole('tab')).not.toBeInTheDocument();
  });

  it('showsTheRealAgentNameInTheIdentityCard', async () => {
    responderCom(rotas());
    renderComProvedores(<ConciergePage />);
    expect(await screen.findByText('concierge')).toBeInTheDocument();
  });

  it('doesNotShowTestLinkToConsole', async () => {
    responderCom(rotas());
    renderComProvedores(<ConciergePage />);
    await personaCom('Você é gentil.');
    expect(screen.queryByRole('link', { name: 'Testar no Console' })).not.toBeInTheDocument();
  });
});
