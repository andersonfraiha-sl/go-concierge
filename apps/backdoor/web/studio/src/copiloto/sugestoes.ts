import type { ContextoDoCopiloto, Tela, TipoDeOperacao } from './contratos';

type Sugestao = {
  readonly texto: string;
  /** Ausente = pergunta, nunca uma mudança: sempre visível. Presente = a operação que o servidor validaria. */
  readonly operacao?: TipoDeOperacao;
};

const LIMITE_DE_SUGESTOES = 3;

const SUGESTOES_POR_TELA: Readonly<Record<Tela, readonly Sugestao[]>> = {
  skills: [
    { texto: 'Crie uma skill para reservar a quadra', operacao: 'criar_skill' },
    { texto: 'Quais skills gravam no sistema?' },
    { texto: 'Escreva o resumo das skills que estão sem', operacao: 'preencher_textos' },
  ],
  skill: [
    { texto: 'Melhore o resumo desta skill', operacao: 'preencher_textos' },
    { texto: 'Sugira frases de exemplo', operacao: 'preencher_textos' },
    { texto: 'Explique quando esta skill é usada' },
  ],
  fluxo: [
    { texto: 'Explique este fluxo passo a passo' },
    { texto: 'Adicione um Confirmar antes de gravar', operacao: 'trocar_fluxo' },
    { texto: 'Pergunte o horário antes de reservar', operacao: 'trocar_fluxo' },
  ],
  condominios: [{ texto: 'Explique os níveis de conteúdo global, da empresa e do condomínio' }],
  condominio: [
    { texto: 'O que muda deste condomínio para o Padrão?' },
    { texto: 'Escreva uma orientação sobre mudanças aos domingos', operacao: 'orientar' },
    { texto: 'Ajuste a antecedência da reserva para 3 dias', operacao: 'ajustar' },
  ],
  concierge: [
    { texto: 'Deixe a persona mais acolhedora', operacao: 'editar_persona' },
    { texto: 'Revise a persona para respostas curtas', operacao: 'editar_persona' },
  ],
  ferramentas: [
    { texto: 'Explique o que esta ferramenta faz' },
    { texto: 'Quais skills usam esta ferramenta?' },
  ],
  avancado: [
    { texto: 'Explique este arquivo' },
    { texto: 'Revise este arquivo e proponha melhorias', operacao: 'editar_arquivo' },
  ],
};

export function sugestoesPara(contexto: ContextoDoCopiloto): string[] {
  return SUGESTOES_POR_TELA[contexto.tela]
    .slice(0, LIMITE_DE_SUGESTOES)
    .map((sugestao) => sugestao.texto);
}

// Textos do estado vazio do hub (SkillsVazio.dc.html): pedidos de criar, nunca perguntas.
const SUGESTOES_DO_HUB_VAZIO = [
  'Crie uma skill de 2ª via de boleto',
  'Crie uma skill de agendamento de mudança',
  'Crie uma skill para reservar o salão',
] as const;

export function sugestoesDoHubVazio(): readonly string[] {
  return SUGESTOES_DO_HUB_VAZIO;
}
