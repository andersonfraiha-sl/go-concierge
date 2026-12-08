# Workflow — Código de Retirada

Informa o código para retirar uma encomenda que já está na portaria.

A ordem do acontecimento (os passos de `caso.yaml`, que o harness executa de forma determinística):

1. Chame `gruvi.bff.building-operation.get-company-by-document-controller-handle` (chamar_recurso) e guarde em `condominio`.
2. Se a conversa já tem `unidade`, pergunte "Deseja reutilizar a unidade {{.reuso_label}}?" (sim/não, guardado em `reutilizar_unidade`); com o sim, reaproveite sem perguntar de novo.
3. Defina `unidade` a partir de `condominio` (mostre `unit`): com UMA só opção, use-a sem perguntar; com várias, pergunte "De qual unidade?" oferecendo as opções. Se vazio: "A consulta de encomendas não está disponível para as unidades retornadas."
4. Chame `gruvi.bff.building-operation.fetch-unit-packages-controller-handle` (chamar_recurso) com `unitId` = $unidade, `filter_status` = waiting e guarde em `encomendas`.
5. Defina `encomenda` a partir de `encomendas` (mostre `description`): com UMA só opção, use-a sem perguntar; com várias, pergunte "De qual encomenda?" oferecendo as opções. Se vazio: "Não há encomendas aguardando retirada no momento."
6. Chame `gruvi.bff.building-operation.get-package-delivery-code-controller-handle` (chamar_recurso) com `unitId` = $unidade, `packageId` = $encomenda e guarde em `retirada`.
7. Execute o passo `verificar_codigo` conforme as condições e transições de caso.yaml.
8. Execute o passo `enviar_qr` conforme as condições e transições de caso.yaml.
9. Execute o passo `enviar_codigo` conforme as condições e transições de caso.yaml.
10. Execute o passo `codigo_ausente` conforme as condições e transições de caso.yaml.
11. Execute o passo `consulta_indisponivel` conforme as condições e transições de caso.yaml.
12. Execute o passo `erro_saida` conforme as condições e transições de caso.yaml.
13. Execute o passo `fim` conforme as condições e transições de caso.yaml.
