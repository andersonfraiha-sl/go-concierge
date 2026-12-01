package catalogo

import (
	"errors"

	"io/fs"

	"strings"
	"testing"
	"testing/fstest"
)

type fsComFalha struct {
	fstest.MapFS
	alvo     string
	operacao string
	erro     error
}

func (f fsComFalha) Stat(nome string) (fs.FileInfo, error) {
	if nome == f.alvo && f.operacao == "stat" {
		return nil, f.erro
	}
	return f.MapFS.Stat(nome)
}

func (f fsComFalha) ReadDir(nome string) ([]fs.DirEntry, error) {
	if nome == f.alvo && f.operacao == "readdir" {
		return nil, f.erro
	}
	entradas, err := f.MapFS.ReadDir(nome)
	if err == nil && nome == f.alvo && f.operacao == "info" {
		entradas[0] = entradaComErro{entradas[0], f.erro}
	}
	return entradas, err
}

type entradaComErro struct {
	fs.DirEntry
	err error
}

func (e entradaComErro) Info() (fs.FileInfo, error) { return nil, e.err }

func TestLoadTrataFalhasNaListagem(t *testing.T) {
	const pai = "agentes/raiz"
	const filho = pai + "/agentes/filho"
	mapa := fstest.MapFS{
		pai + "/agent.yaml":           {},
		filho + "/agent.yaml":         {},
		pai + "/knowledge/texto.md":   {},
		filho + "/knowledge/texto.md": {},
	}
	for _, alvo := range []string{pai + "/knowledge", filho + "/knowledge"} {
		for _, operacao := range []string{"stat", "readdir", "info"} {
			for _, causa := range []error{fs.ErrPermission, fs.ErrNotExist} {
				t.Run(alvo+"/"+operacao+"/"+causa.Error(), func(t *testing.T) {
					c := Catalogo{Root: "/catalogo", arquivos: fsComFalha{mapa, alvo, operacao, causa}}
					agente, err := c.Load(c.Root + "/" + filho)
					if errors.Is(causa, fs.ErrNotExist) {
						if err != nil || agente == nil {
							t.Fatalf("caminho ausente impediu a carga: %v", err)
						}
						return
					}
					if agente != nil || !errors.Is(err, causa) || !strings.Contains(err.Error(), alvo) {
						t.Fatalf("erro de listagem sem causa ou caminho: %v", err)
					}
				})
			}
		}
	}
}

func TestLoadPreservaAusenciasOrdemEHeranca(t *testing.T) {
	c, err := Novo(map[string][]byte{
		"agentes/raiz/agent.yaml":                   []byte("nome: Raiz"),
		"agentes/raiz/rules":                        []byte("não é diretório"),
		"agentes/raiz/knowledge/z.md":               []byte("z"),
		"agentes/raiz/knowledge/a.md":               []byte("a"),
		"agentes/raiz/knowledge/.oculto.md":         []byte("oculto"),
		"agentes/raiz/knowledge/ignorado.exe":       []byte("ignorado"),
		"agentes/raiz/agentes/filho/agent.yaml":     []byte("nome: Filho"),
		"agentes/raiz/agentes/filho/knowledge/b.md": []byte("b"),
	}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	raiz, err := c.Load("/catalogo/agentes/raiz")
	if err != nil {
		t.Fatal(err)
	}
	if len(raiz.Arquivos["rules"]) != 0 || len(raiz.Arquivos["assets"]) != 0 || len(raiz.Subagentes) != 1 {
		t.Fatalf("ausências ou subagentes inesperados: %+v", raiz)
	}
	herdados := raiz.Subagentes[0].Herdados["knowledge"]
	if len(herdados) != 2 || herdados[0].Caminho != "knowledge/a.md" || herdados[1].Caminho != "knowledge/z.md" || herdados[0].HerdadoDe != "raiz" || herdados[1].HerdadoDe != "raiz" {
		t.Fatalf("herança ou ordem inesperada: %+v", herdados)
	}
}
