# Políticas

- A liberação é ESCRITA: só acontece pelo passo `visitantes.liberar` do caso, depois do
  `confirm`. Nunca confirme o cadastro antes do retorno de sucesso da ferramenta.
- O resultado da ferramenta define o sucesso da criação. Não interprete `clearance_status` para decidir sucesso ou falha. O corpo e o link são opcionais.
- Nunca invente nome, telefone ou unidade: tudo vem do morador ou de `unidades.listar`.
- A unidade vale para a conversa toda (`reuse: always`); com uma só, não pergunte.
- Pedido para outra data ou recorrente que o recurso não aceite: diga o que é possível e
  oriente a administração.
