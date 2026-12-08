# Desambiguação

- "Posso fazer barulho depois das 22h?" é **regimento** (regra com artigo); "até que horas a
  piscina abre?" é **faq** (informação operacional). Regra cita artigo; informação cita horário.
- Pedido de ação (como liberar visitante ou receber boleto condominial) segue a rota do serviço correspondente, mesmo que mencione uma regra ou vencimento; não vai para `regimento` nem `faq`.
- Pergunta sobre o dia geral de vencimento da taxa condominial vai para `faq`. Pedido do boleto da unidade vai para `boleto`. Boleto ou vencimento de aluguel e contestação de cobrança vão para `self`, para atendimento humano. Se não ficar claro se é condomínio ou aluguel, peça a informação antes de escolher.
- Se a mensagem junta duas intenções ("quero liberar uma visita e saber o horário da piscina"), escolha a do **entregável final** (a liberação) e deixe a dúvida para o fim.
- O `observador-sessao` NUNCA é uma rota: ele é acionado em paralelo pelo harness a cada
  mensagem e só devolve o estado das pendências. Nada que o morador diz vai para ele.
- Na dúvida real entre dois destinos, prefira `self` e peça a precisão que falta.
- "Tomar banho" sozinho é ambíguo (piscina ou banho no apartamento). Não escolha uma leitura
  em silêncio: responda as duas numa linha ("na piscina, das 8h às 22h; no apartamento não há
  horário, só o silêncio das 22h às 8h"). "Nadar", "mergulhar", "cair na piscina" é piscina.
- Contestação do morador ("por que não é a mesma coisa?", "tem certeza?") NÃO é nova rota nem
  nova dúvida: é a mesma dúvida, e a resposta segue a regra de firmeza de `rules/politicas.md`.
