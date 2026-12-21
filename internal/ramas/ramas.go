// Package ramas sugiere el tipo (feature, fix…) y el slug de la rama de una
// tarjeta a partir de su título y spec: con Claude si responde y, si no, con
// una heurística de palabras clave.
package ramas

import (
	"context"
	"crypto/sha256"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Orígenes de una sugerencia.
const (
	OrigenIA         = "ia"
	OrigenHeuristica = "heuristica"
)

const (
	// MaxSpec son los caracteres de la spec que se mandan al modelo.
	MaxSpec = 800
	// MaxPalabras acota el slug.
	MaxPalabras = 5
	// TTLCache es cuánto se recuerda una sugerencia.
	TTLCache = 10 * time.Minute
)

// Entrada es lo que recibe el clasificador.
type Entrada struct {
	Titulo string
	Spec   string   // ya recortada a MaxSpec
	Env    []string // entorno del workspace (CLAUDE_CONFIG_DIR, etc.)
}

// Sugerencia es el tipo y el slug (sin id) propuestos.
type Sugerencia struct {
	Tipo   string `json:"tipo"`
	Slug   string `json:"slug"`
	Origen string `json:"origen"`
}

// Clasificador pregunta al modelo. El real es Claude; en tests, uno falso.
type Clasificador interface {
	Clasificar(ctx context.Context, e Entrada) (tipo, slug string, err error)
}

// Servicio sugiere con el clasificador y cae a la heurística si falla; recuerda
// las respuestas TTLCache.
type Servicio struct {
	Clasificador Clasificador
	Ahora        func() time.Time // nil: time.Now

	mu    sync.Mutex
	cache map[[sha256.Size]byte]entradaCache
}

type entradaCache struct {
	s   Sugerencia
	vto time.Time
}

func (s *Servicio) ahora() time.Time {
	if s.Ahora != nil {
		return s.Ahora()
	}
	return time.Now()
}

// Sugerir nunca falla: sin IA devuelve la heurística.
func (s *Servicio) Sugerir(ctx context.Context, titulo, spec string, env []string) Sugerencia {
	titulo, spec = strings.TrimSpace(titulo), recortarRunas(strings.TrimSpace(spec), MaxSpec)
	clave := sha256.Sum256([]byte(titulo + "\x00" + spec))
	s.mu.Lock()
	if c, ok := s.cache[clave]; ok && s.ahora().Before(c.vto) {
		s.mu.Unlock()
		return c.s
	}
	s.mu.Unlock()

	res := Heuristica(titulo)
	if s.Clasificador != nil && titulo != "" {
		if tipo, slug, err := s.Clasificador.Clasificar(ctx, Entrada{Titulo: titulo, Spec: spec, Env: env}); err == nil && workspace.TipoValido(tipo) {
			sl := SlugCorto(slug)
			if sl == "" {
				sl = res.Slug
			}
			res = Sugerencia{Tipo: tipo, Slug: sl, Origen: OrigenIA}
		}
	}
	s.mu.Lock()
	if s.cache == nil {
		s.cache = map[[sha256.Size]byte]entradaCache{}
	}
	for k, c := range s.cache { // poda de vencidas
		if !s.ahora().Before(c.vto) {
			delete(s.cache, k)
		}
	}
	s.cache[clave] = entradaCache{s: res, vto: s.ahora().Add(TTLCache)}
	s.mu.Unlock()
	return res
}

// SlugCorto normaliza a kebab-case ascii con como mucho MaxPalabras palabras.
func SlugCorto(texto string) string {
	sl := workspace.Slug("", texto)
	p := strings.Split(sl, "-")
	if len(p) > MaxPalabras {
		p = p[:MaxPalabras]
	}
	return strings.Join(p, "-")
}

func recortarRunas(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

var (
	palabrasPorTipo = []struct {
		tipo   string
		claves []string // prefijos de palabra
	}{
		{"fix", []string{"fix", "bug", "error", "arregl", "corrig", "crash"}},
		{"chore", []string{"chore", "bump", "limpiar", "limpieza"}},
		{"refactor", []string{"refactor"}},
		{"docs", []string{"docs", "documentar", "documentacion", "readme"}},
		{"test", []string{"test", "e2e"}},
	}
	frasesChore = []string{"actualizar dependencias", "actualizar deps"}
)

// Heuristica clasifica por palabras clave del título y saca el slug de él.
func Heuristica(titulo string) Sugerencia {
	norm := strings.ReplaceAll(workspace.Slug("", titulo), "-", " ")
	tipo := workspace.TipoPorDefecto
	palabras := strings.Fields(norm)
busca:
	for _, g := range palabrasPorTipo {
		for _, p := range palabras {
			for _, c := range g.claves {
				if strings.HasPrefix(p, c) {
					tipo = g.tipo
					break busca
				}
			}
		}
		if g.tipo == "chore" {
			for _, f := range frasesChore {
				if strings.Contains(norm, f) {
					tipo = g.tipo
					break busca
				}
			}
		}
	}
	return Sugerencia{Tipo: tipo, Slug: SlugCorto(titulo), Origen: OrigenHeuristica}
}
