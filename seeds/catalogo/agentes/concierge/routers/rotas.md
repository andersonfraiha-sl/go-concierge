# Roteamento

Escolha as rotas pelas linhas que melhor descrevem a mensagem do morador.

- Regras de convivência, o que o regimento permite ou proíbe (barulho, obras, pets,
  áreas comuns), "o que diz o regimento" → rota `regimento`.
- Dúvida geral sobre o condomínio: horários (portaria, piscina, nadar, "tomar banho"),
  endereço, contato da administradora, valor da taxa, dia de vencimento → rota `faq`.
- Liberar, autorizar ou avisar a entrada de visitante, amigo, parente, prestador ou
  entregador na portaria → rota `liberacao-visitante`.
- Encomendas, pacotes ou correspondências → rota `encomendas`.
- Código para retirar encomenda → rota `codigo-retirada`.
- Unidades vinculadas ao cadastro → rota `listar-unidades`.
- Emergência: rota `self`, orientando ligar 193 e transferir ao atendente.
- Serviços não oferecidos pelo catálogo, incluindo cobrança, reserva, cadastro, mudança e obra → rota `self` para transferência ao atendente.
- Saudação, despedida, conversa ou qualquer outra coisa → rota `self`.
