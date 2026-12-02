import { Box, type SxProps, type Theme } from '@mui/material';
import type { ReactNode } from 'react';
import { Outlet } from 'react-router';
import { PainelDoCopiloto } from '@/copiloto/PainelDoCopiloto';

type Props = {
  /** Faixa do topo: barra global ou cabeçalho de detalhe. */
  topo: ReactNode;
  /** Menu à esquerda do Copiloto. */
  lateral?: ReactNode;
  estiloDoConteudo?: SxProps<Theme>;
};

// A tela ocupa a janela e só o conteúdo rola: topo e Copiloto ficam sempre à vista.
const ESTILO_DA_TELA: SxProps<Theme> = {
  height: '100vh',
  display: 'flex',
  flexDirection: 'column',
  overflow: 'hidden',
  bgcolor: 'background.default',
};

const ESTILO_DO_MIOLO: SxProps<Theme> = {
  flex: 1,
  minHeight: 0,
  display: 'flex',
  position: 'relative',
};

export function MolduraDoStudio({ topo, lateral, estiloDoConteudo }: Props): ReactNode {
  return (
    <Box sx={ESTILO_DA_TELA}>
      {topo}
      <Box sx={ESTILO_DO_MIOLO}>
        {lateral}
        <PainelDoCopiloto />
        <Box component="main" sx={{ flex: 1, minWidth: 0, overflowY: 'auto' }}>
          <Box sx={estiloDoConteudo}>
            <Outlet />
          </Box>
        </Box>
      </Box>
    </Box>
  );
}
