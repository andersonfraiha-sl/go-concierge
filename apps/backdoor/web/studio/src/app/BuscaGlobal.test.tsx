import { screen } from '@testing-library/react';
import { useLocation } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import { rotasBase } from '@/condominios/estadoFalso';
import { responderCom } from '@/test/fetchFalso';
import { renderComProvedores } from '@/test/render';
import { BuscaGlobal } from './BuscaGlobal';

function Caminho() {
  const { pathname, search } = useLocation();
  return (
    <output aria-label="Caminho">
      {pathname}
      {search}
    </output>
  );
}

const montar = () =>
  renderComProvedores(
    <>
      <BuscaGlobal />
      <Caminho />
    </>,
  );

describe('BuscaGlobal', () => {
  it.each([
    { termo: 'mudanca', opcao: 'Agendar mudança', destino: '/skills/agendar-mudanca' },
    {
      termo: 'vila',
      opcao: 'Vila Verde',
      destino: '/condominios/vila-verde?company_id=adm-exemplo',
    },
  ])('abre $opcao ao escolher', async ({ termo, opcao, destino }) => {
    responderCom(rotasBase());
    const { user } = montar();

    await user.type(screen.getByRole('combobox', { name: 'Buscar no Studio' }), termo);
    await user.click(await screen.findByRole('option', { name: opcao }));

    expect(screen.getByRole('status', { name: 'Caminho' })).toHaveTextContent(destino);
    expect(screen.getByRole('combobox', { name: 'Buscar no Studio' })).toHaveValue('');
  });

  it('naoBuscaListasAntesDeUsar', async () => {
    const falso = responderCom(rotasBase());
    montar();
    await vi.waitFor(() => expect(screen.getByRole('combobox')).toBeInTheDocument());
    expect(falso).not.toHaveBeenCalled();
  });
});
