# Workflow — Boleto

Consulta o boleto da taxa condominial da unidade e mês de vencimento informados. Perguntas sobre vencimento geral, aluguel e contestações de valores seguem por outros atendimentos.

A ordem do acontecimento (os passos de `caso.yaml`, que o harness executa de forma determinística):

1. Chame `gruvi.bff.building-operation.get-company-by-document-controller-handle` (chamar_recurso) e guarde em `condominio`.
2. Defina `unidade` a partir de `condominio` (mostre `unit`): com UMA só opção, use-a sem perguntar; com várias, pergunte "De qual unidade?" oferecendo as opções. Se vazio: "Não encontrei unidades vinculadas."
3. Colete, um a um e só o que ainda falta: `mes_vencimento`.
4. Chame `gruvi.bff.building-operation.get-unit-fee-by-unit-id-controller-handle` (chamar_recurso) com `unitId` = $unidade, `filter_due_month` = $mes_vencimento e guarde em `boleto`.
5. Execute o passo `verificar_cobranca` conforme as condições e transições de caso.yaml.
6. Execute o passo `verificar_pdf` conforme as condições e transições de caso.yaml.
7. Execute o passo `primeira_entrega` conforme as condições e transições de caso.yaml.
8. Execute o passo `oferecer_reenvio` conforme as condições e transições de caso.yaml.
9. Execute o passo `esperar_resposta` conforme as condições e transições de caso.yaml.
10. Execute o passo `segunda_entrega` conforme as condições e transições de caso.yaml.
11. Execute o passo `cobranca_indisponivel` conforme as condições e transições de caso.yaml.
12. Execute o passo `transbordo_consulta` conforme as condições e transições de caso.yaml.
13. Execute o passo `transbordo_entrega` conforme as condições e transições de caso.yaml.
14. Execute o passo `erro_saida` conforme as condições e transições de caso.yaml.
15. Execute o passo `fim` conforme as condições e transições de caso.yaml.
