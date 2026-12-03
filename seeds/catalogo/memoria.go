package catalogo

import _ "embed"

const CaminhoPoliticaMemoria = "rules/memoria-do-morador.md"
const AgenteConcierge = "agentes/concierge"

//go:embed agentes/concierge/rules/memoria-do-morador.md
var PoliticaMemoriaPadrao string
