import { screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { digitarNoFim } from '@/test/editorRico';
import { json, responderCom } from '@/test/fetchFalso';
import { renderComProvedores } from '@/test/render';
import { RegrasGeraisCard } from './RegrasGeraisCard';

const caminho = 'rules/memoria-do-morador.md';
function rotas(corpos: unknown[]) {
  return {
    'GET /api/eu': () =>
      json({
        id: 'u1',
        nome: 'Ana',
        papel: 'construtor',
        permissoes: ['skills.ler', 'skills.editar_textos'],
        administradoraId: null,
        dev: false,
      }),
    'GET /api/agente': () =>
      json({
        agente: {
          caminho: 'concierge',
          nome: 'concierge',
          descricao: '',
          persona: '',
          tipo: 'orquestrador',
          tipo_declarado: true,
          arquivos: { rules: [{ caminho, resumo: 'Política' }] },
          herdados: {},
          problemas: [],
        },
        recursos: [],
      }),
    'GET /api/arquivo': () => json({ caminho, conteudo: 'Guardar fatos duráveis.', versao: 'v1' }),
    'PUT /api/arquivo': async (req: Request) => {
      corpos.push(await req.json());
      return json({ salvo: caminho, versao: 'v2' });
    },
  };
}

describe('Memória do morador', () => {
  it('edita e salva a política no catálogo', async () => {
    const corpos: unknown[] = [];
    responderCom(rotas(corpos));
    const { user } = renderComProvedores(<RegrasGeraisCard assistente="concierge" />);
    const campo = await screen.findByRole('textbox', { name: 'Memória do morador' });
    await waitFor(() => expect(campo).toHaveAttribute('aria-readonly', 'false'));
    await digitarNoFim(user, campo, ' Apenas confirmados.');
    await waitFor(() => expect(corpos).toHaveLength(1), { timeout: 3000 });
    expect(corpos[0]).toEqual({
      agente: 'concierge',
      caminho,
      conteudo: 'Guardar fatos duráveis. Apenas confirmados.',
      versao: 'v1',
    });
    expect(
      screen.queryByRole('button', { name: 'Excluir Memoria do morador' }),
    ).not.toBeInTheDocument();
  });

  it('mantém a política somente para leitura sem permissão de edição', async () => {
    const corpos: unknown[] = [];
    responderCom({
      ...rotas(corpos),
      'GET /api/eu': () =>
        json({
          id: 'u2',
          nome: 'Gestor',
          papel: 'gestor',
          permissoes: ['skills.ler'],
          administradoraId: 'adm-1',
          dev: false,
        }),
    });
    renderComProvedores(<RegrasGeraisCard assistente="concierge" />);
    const campo = await screen.findByRole('textbox', { name: 'Memória do morador' });
    expect(campo).toHaveAttribute('aria-readonly', 'true');
    expect(corpos).toHaveLength(0);
  });

  it('pede escolha após edição concorrente e salva com a nova versão', async () => {
    const corpos: Array<{ versao: string; conteudo: string }> = [];
    let versao = 'v1';
    let conteudo = 'Guardar fatos duráveis.';
    responderCom({
      ...rotas([]),
      'GET /api/arquivo': () => json({ caminho, conteudo, versao }),
      'PUT /api/arquivo': async (req: Request) => {
        const corpo = (await req.json()) as { versao: string; conteudo: string };
        corpos.push(corpo);
        if (corpo.versao !== versao)
          return json({ codigo: 'VERSAO_DESATUALIZADA', mensagem: 'Arquivo alterado.' }, 409);
        conteudo = corpo.conteudo;
        versao = 'v3';
        return json({ salvo: caminho, versao });
      },
    });
    const { user } = renderComProvedores(<RegrasGeraisCard assistente="concierge" />);
    const campo = await screen.findByRole('textbox', { name: 'Memória do morador' });
    await waitFor(() => expect(campo).toHaveAttribute('aria-readonly', 'false'));
    versao = 'v2';
    conteudo = 'Edição de outra pessoa.';
    await digitarNoFim(user, campo, ' Minha edição.');
    await user.click(
      await screen.findByRole('button', { name: 'Manter o meu' }, { timeout: 4000 }),
    );
    await waitFor(() => expect(corpos).toHaveLength(2), { timeout: 4000 });
    expect(corpos.map((c) => c.versao)).toEqual(['v1', 'v2']);
    expect(conteudo).toBe('Guardar fatos duráveis. Minha edição.');
  });
});
