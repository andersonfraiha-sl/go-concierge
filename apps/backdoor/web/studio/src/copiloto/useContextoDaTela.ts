import { useEffect } from 'react';
import { CONTEXTO_NEUTRO, useCopiloto } from './CopilotoProvider';
import type { ContextoDoCopiloto } from './contratos';

export function useContextoDaTela(contexto: ContextoDoCopiloto | null): void {
  const { definirContexto } = useCopiloto();
  // Sem lista de dependências de propósito: `definirContexto` ignora o mesmo contexto, então o
  // efeito só muda algo quando o que a tela mostra muda.
  useEffect(() => {
    definirContexto(contexto ?? CONTEXTO_NEUTRO);
  });
}
