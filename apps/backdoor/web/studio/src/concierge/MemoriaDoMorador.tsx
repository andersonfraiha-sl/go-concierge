import { Box, Paper, Typography } from '@mui/material';
import { useQueryClient } from '@tanstack/react-query';
import { type ReactNode, useEffect, useState } from 'react';
import { useForm, useWatch } from 'react-hook-form';
import { usePodeEditar } from '@/acesso/eu';
import { chaveDoArquivo, salvarArquivoVersionado, useArquivo } from '@/catalogo/contratos';
import { AvisoDeConflito } from '@/copiloto/AvisoDeConflito';
import { useEdicaoSobOServidor } from '@/copiloto/useEdicaoSobOServidor';
import { ApiError } from '@/shared/api/http';
import { SaveIndicator } from '@/shared/autosave/SaveIndicator';
import { useAutosave } from '@/shared/autosave/useAutosave';
import { CampoRico } from '@/shared/editor/CampoRico';
import { ErroComRetry } from '@/shared/ui/ErroComRetry';

type Props = { agente: string; caminho: string };

export function MemoriaDoMorador(props: Props): ReactNode {
  const arquivo = useArquivo(props.agente, props.caminho);
  if (arquivo.isPending)
    return <Typography variant="caption">Carregando Memória do morador…</Typography>;
  if (arquivo.isError || !arquivo.data.versao) {
    return (
      <ErroComRetry
        mensagem="Não foi possível abrir Memória do morador."
        onTentarDeNovo={() => void arquivo.refetch()}
      />
    );
  }
  return <Editor {...props} conteudo={arquivo.data.conteudo} versao={arquivo.data.versao} />;
}

function Editor({
  agente,
  caminho,
  conteudo,
  versao,
}: Props & { conteudo: string; versao: string }): ReactNode {
  const editavel = usePodeEditar('skills.editar_textos');
  const cliente = useQueryClient();
  const [retomar, setRetomar] = useState(false);
  const { control, reset } = useForm({ defaultValues: { texto: conteudo } });
  const sincronia = useEdicaoSobOServidor({
    servidor: conteudo,
    versao,
    alvos: [`arquivo:${agente}:${caminho}`, `arquivo::${caminho}`],
    local: useWatch({ control, name: 'texto' }),
    resetar: (texto) => reset({ texto }),
    salvar: async (texto, versaoAtual) => {
      try {
        const novaVersao = await salvarArquivoVersionado({
          agente,
          caminho,
          conteudo: texto,
          versao: versaoAtual,
        });
        cliente.setQueryData(chaveDoArquivo(agente, caminho), {
          caminho,
          conteudo: texto,
          versao: novaVersao,
        });
        return novaVersao;
      } catch (erro) {
        if (erro instanceof ApiError && erro.status === 409) {
          await cliente.invalidateQueries({ queryKey: chaveDoArquivo(agente, caminho) });
        }
        throw erro;
      }
    },
  });
  const { estado, tentarDeNovo } = useAutosave({
    valor: useWatch({ control, name: 'texto' }),
    salvar: sincronia.salvar,
    bloqueio: sincronia.bloqueio,
  });
  useEffect(() => {
    if (retomar && sincronia.conflito === null) {
      setRetomar(false);
      void tentarDeNovo();
    }
  }, [retomar, sincronia.conflito, tentarDeNovo]);
  return (
    <Paper variant="outlined" sx={{ p: 1.5, display: 'flex', flexDirection: 'column', gap: 1 }}>
      <Box sx={{ display: 'flex', alignItems: 'center', gap: 1 }}>
        <Typography variant="subtitle2" sx={{ flex: 1 }}>
          Memória do morador
        </Typography>
        {editavel && <SaveIndicator estado={estado} onTentarDeNovo={() => void tentarDeNovo()} />}
      </Box>
      <AvisoDeConflito
        conflito={sincronia.conflito}
        onManterOMeu={() => {
          sincronia.manterOMeu();
          setRetomar(true);
        }}
        onUsarONovo={() => {
          sincronia.usarONovo();
          setRetomar(true);
        }}
      />
      <CampoRico control={control} name="texto" rotulo="Memória do morador" editavel={editavel} />
    </Paper>
  );
}
