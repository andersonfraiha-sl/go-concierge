package pedidos

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var mencaoMes = regexp.MustCompile(`\b(?:[0-9]{4}-[0-9]{2}(?:-[0-9]{2})?|[0-9]{1,2}/[0-9]{4}|(?:janeiro|fevereiro|marco|abril|maio|junho|julho|agosto|setembro|outubro|novembro|dezembro)(?:\s+(?:de\s+)?[0-9]{4})?|(?:mes\s+(?:passado|anterior|atual|que vem|seguinte)|proximo\s+mes|este\s+mes))\b`)

func mesDaMensagem(texto string, agora time.Time) (string, bool) {
	mencoes := mencaoMes.FindAllString(normalizar(texto), -1)
	if len(mencoes) != 1 {
		return "", false
	}
	m := mencoes[0]
	agora = NoFusoSaoPaulo(agora)
	primeiroDia := time.Date(agora.Year(), agora.Month(), 1, 0, 0, 0, 0, agora.Location())
	switch m {
	case "mes passado", "mes anterior":
		return primeiroDia.AddDate(0, -1, 0).Format("2006-01"), true
	case "mes atual", "este mes":
		return agora.Format("2006-01"), true
	case "mes que vem", "mes seguinte", "proximo mes":
		return primeiroDia.AddDate(0, 1, 0).Format("2006-01"), true
	}
	if len(m) == 7 && m[4] == '-' {
		t, err := time.Parse("2006-01", m)
		if err == nil && t.Year() > 0 {
			return m, true
		}
		return "", false
	}
	if strings.Contains(m, "/") {
		partes := strings.Split(m, "/")
		mes, errMes := strconv.Atoi(partes[0])
		ano, errAno := strconv.Atoi(partes[1])
		if errMes == nil && errAno == nil && ano > 0 && mes >= 1 && mes <= 12 {
			return fmt.Sprintf("%04d-%02d", ano, mes), true
		}
		return "", false
	}
	partes := strings.Fields(m)
	if len(partes) < 2 {
		return "", false
	}
	ano, err := strconv.Atoi(partes[len(partes)-1])
	if err != nil || ano == 0 {
		return "", false
	}
	for i := 1; i < len(meses); i++ {
		if normalizar(meses[i]) == partes[0] {
			return fmt.Sprintf("%04d-%02d", ano, i), true
		}
	}
	return "", false
}
