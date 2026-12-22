// Package diagnostico junta lo que «amnesia doctor» revisa: cada comprobación da
// un estado, lo que vio y, si algo falla, cómo arreglarlo. Lo que solo sabe el
// daemon (qué herramientas encuentra en su propio PATH, que con systemd no es el
// de la terminal) lo responde GET /api/diagnostico con Herramientas.
package diagnostico

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Estado de una comprobación.
type Estado string

const (
	OK      Estado = "ok"
	Aviso   Estado = "aviso"   // funciona, pero conviene mirarlo
	Fallo   Estado = "fallo"   // algo de amnesia no va a funcionar
	Omitido Estado = "omitido" // no aplica en este sistema
)

// Chequeo es una comprobación con su resultado.
type Chequeo struct {
	ID      string `json:"id"`
	Nombre  string `json:"nombre"`
	Estado  Estado `json:"estado"`
	Detalle string `json:"detalle"`
	Arreglo string `json:"arreglo,omitempty"`
}

// Herramienta es un programa que amnesia usa, tal como lo ve un proceso.
type Herramienta struct {
	Nombre  string `json:"nombre"`
	Ruta    string `json:"ruta,omitempty"`
	Version string `json:"version,omitempty"`
}

// HerramientasDeAmnesia son las que el daemon usa: git siempre; al menos un agente; gh para PRs.
var HerramientasDeAmnesia = []string{"git", "claude", "opencode", "gh"}

// Herramientas busca cada nombre en el PATH de este proceso y pide su versión
// (primera línea de «--version», con un plazo), en paralelo.
func Herramientas(ctx context.Context, nombres []string) []Herramienta {
	out := make([]Herramienta, len(nombres))
	var wg sync.WaitGroup
	for i, n := range nombres {
		out[i].Nombre = n
		ruta, err := exec.LookPath(n)
		if err != nil {
			continue
		}
		out[i].Ruta = ruta
		wg.Add(1)
		go func(h *Herramienta) {
			defer wg.Done()
			h.Version = versionDe(ctx, h.Ruta)
		}(&out[i])
	}
	wg.Wait()
	return out
}

func versionDe(ctx context.Context, ruta string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, ruta, "--version").Output()
	if err != nil {
		return ""
	}
	linea, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	if len(linea) > 80 {
		linea = linea[:80]
	}
	return strings.TrimSpace(linea)
}
