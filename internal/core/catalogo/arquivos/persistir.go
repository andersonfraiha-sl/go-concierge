package arquivos

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// ErrPersistir marca uma falha ao preparar ou persistir uma escrita.
var ErrPersistir = errors.New("persistir catálogo")

func (c *Catalogo) iniciarEscrita() (func(), error) {
	if c.PrepararEscrita == nil {
		return func() {}, nil
	}
	fim, err := c.PrepararEscrita()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPersistir, err)
	}
	return fim, nil
}

// Os métodos públicos de escrita mantêm a trava durante preparação, alteração e persistência.

// persistir roda o gancho, se houver. O erro volta para quem chamou a escrita.
func (c *Catalogo) persistir(remover ...string) error {
	c.remocoesPendentes = append(c.remocoesPendentes, remover...)
	if c.Persistir == nil {
		c.remocoesPendentes = nil
		return nil
	}
	if err := c.Persistir(); err != nil {
		return fmt.Errorf("%w: %w", ErrPersistir, err)
	}
	c.remocoesPendentes = nil
	return nil
}

func (c *Catalogo) RemocoesDaEscrita() []string { return slices.Clone(c.remocoesPendentes) }

func (c *Catalogo) arquivosDoAlvo(rel string) ([]string, error) {
	dir, err := c.ResolveAgente(rel)
	if err != nil {
		return nil, err
	}
	var out []string
	err = c.walkDir(dir, func(caminho string, d fs.DirEntry, err error) error {
		if os.IsNotExist(err) && caminho == dir {
			return nil
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		relativo, err := filepath.Rel(c.Root, caminho)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(relativo))
		return nil
	})
	return out, err
}

// Escrever roda fn, uma escrita no catálogo feita fora do Catalogo (o instantâneo de
// recursos em nexus/), sob a trava, e persiste se ela deu certo. fn não pode chamar métodos
// do Catalogo que travam.
func (c *Catalogo) Escrever(fn func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	fim, err := c.iniciarEscrita()
	if err != nil {
		return err
	}
	defer fim()
	if err := fn(); err != nil {
		return err
	}
	return c.persistir()
}

// CriarAgente monta a pasta com os arquivos-modelo e registra a rota no pai.
func (c *Catalogo) CriarAgente(n NovoAgente) (string, []string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fim, err := c.iniciarEscrita()
	if err != nil {
		return "", nil, err
	}
	defer fim()
	rel, mudancas, err := c.criarAgente(n)
	if err != nil {
		return "", nil, err
	}
	if err := c.persistir(); err != nil {
		return "", nil, err
	}
	return rel, mudancas, nil
}

// SalvarArquivo grava (cria ou substitui). agent.yaml e caso.yaml precisam ser válidos.
func (c *Catalogo) SalvarArquivo(agenteRel, rel string, conteudo []byte) error {
	return c.Escrever(func() error { return c.salvarArquivo(agenteRel, rel, conteudo) })
}

func (c *Catalogo) SalvarArquivoVersionado(agenteRel, rel string, conteudo []byte, versao string) (string, error) {
	err := c.Escrever(func() error {
		atual, err := c.LerArquivo(agenteRel, rel)
		if err != nil {
			return err
		}
		if Versao(string(atual)) != versao {
			return ErrVersaoDesatualizada
		}
		return c.salvarArquivo(agenteRel, rel, conteudo)
	})
	if err != nil {
		return "", err
	}
	return Versao(string(conteudo)), nil
}

// ExcluirArquivo remove um arquivo (nunca o agent.yaml).
func (c *Catalogo) ExcluirArquivo(agenteRel, rel string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	fim, err := c.iniciarEscrita()
	if err != nil {
		return err
	}
	defer fim()
	if err := c.excluirArquivo(agenteRel, rel); err != nil {
		return err
	}
	limpo, err := caminhoSeguro(rel)
	if err != nil {
		return err
	}
	return c.persistir(filepath.ToSlash(filepath.Join(agenteRel, limpo)))
}

// SalvarConfig atualiza os campos principais do agent.yaml preservando o resto.
func (c *Catalogo) SalvarConfig(agenteRel string, campos map[string]any) error {
	return c.Escrever(func() error { return c.salvarConfig(agenteRel, campos) })
}

// VincularRecurso liga ou desliga um recurso do Nexus em agent.yaml → recursos.
func (c *Catalogo) VincularRecurso(agenteRel, nome string, ligar bool) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fim, err := c.iniciarEscrita()
	if err != nil {
		return nil, err
	}
	defer fim()
	mudancas, err := c.vincularRecurso(agenteRel, nome, ligar)
	if err != nil {
		return nil, err
	}
	if err := c.persistir(); err != nil {
		return nil, err
	}
	return mudancas, nil
}

// ImportarZip instala (ou substitui) um agente a partir do zip da pasta.
func (c *Catalogo) ImportarZip(agenteRel string, dados []byte) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fim, err := c.iniciarEscrita()
	if err != nil {
		return nil, err
	}
	defer fim()
	remover, err := c.arquivosDoAlvo(agenteRel)
	if err != nil {
		return nil, err
	}
	arquivos, err := c.importarZip(agenteRel, dados)
	if err != nil {
		return nil, err
	}
	if err := c.persistir(remover...); err != nil {
		return nil, err
	}
	return arquivos, nil
}
