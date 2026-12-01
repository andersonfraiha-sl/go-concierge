package semente

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func Copiar(t testing.TB) string {
	t.Helper()
	_, arquivo, _, _ := runtime.Caller(0)
	repo := filepath.Join(filepath.Dir(arquivo), "..", "..", "..")
	raiz := t.TempDir()
	for _, pasta := range []string{"agentes", "nexus"} {
		if err := os.CopyFS(filepath.Join(raiz, pasta), os.DirFS(filepath.Join(repo, "seeds", "catalogo", pasta))); err != nil {
			t.Fatal(err)
		}
	}
	return raiz
}
