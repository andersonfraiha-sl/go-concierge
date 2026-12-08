package entrada

type ComandoSaida struct {
	Operacao string         `json:"operacao"`
	Destino  Destino        `json:"destino"`
	Texto    string         `json:"texto,omitempty"`
	Motivo   string         `json:"motivo,omitempty"`
	Chave    string         `json:"chave,omitempty"`
	Conteudo *ConteudoSaida `json:"conteudo,omitempty"`
}

type ConteudoSaida struct {
	Tipo        string `json:"tipo"`
	Texto       string `json:"texto,omitempty"`
	QR          string `json:"qr,omitempty"`
	Legenda     string `json:"legenda,omitempty"`
	URL         string `json:"url,omitempty"`
	NomeArquivo string `json:"nome_arquivo,omitempty"`
}

type ResultadoSaida struct {
	Resultado string   `json:"resultado"`
	Partes    []string `json:"partes,omitempty"`
	Erro      string   `json:"erro,omitempty"`
}

type EntregaIncerta struct{ Erro error }

func (e *EntregaIncerta) Error() string { return "resultado da entrega incerto: " + e.Erro.Error() }
func (e *EntregaIncerta) Unwrap() error { return e.Erro }
