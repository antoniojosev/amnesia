package app

import (
	"context"
	"sort"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// Interfaz es una página que se puede mostrar en el navegador de la tarjeta.
// Es la forma de respuesta de GET …/interfaces, que la UI (web/src/lib/interfaces.ts)
// ya consume: no cambia aunque ahora salga del descubrimiento del entorno.
type Interfaz struct {
	URL     string `json:"url"`
	Puerto  int    `json:"puerto,omitempty"`
	Titulo  string `json:"titulo,omitempty"`
	Proceso string `json:"proceso,omitempty"` // nombre del programa que escucha
	Origen  string `json:"origen"`            // entorno | terminal | carpeta | puerto
}

// Interfaces da las páginas que la tarjeta tiene para mostrar en su navegador:
// la URL de su entorno, si la registró, y los miembros del entorno cuyo puerto
// responde HTML (de sus terminales, su worktree, su puerto reservado o sus
// contenedores).
func (t *Trabajo) Interfaces(ctx context.Context, tablero, tarjeta string) ([]Interfaz, error) {
	tj, err := t.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return nil, err
	}
	out := []Interfaz{}
	if u := tj.Entorno.URL; u != "" {
		out = append(out, Interfaz{URL: u, Titulo: tj.Entorno.Slug, Origen: "entorno"})
	}
	obs, _ := t.observar(ctx, tablero, tj)
	return append(out, interfacesDe(obs)...), nil
}

// interfacesDe aplana las páginas de los miembros: una por puerto, ordenadas
// por puerto. Si dos miembros comparten el puerto (un proceso y su hijo heredan
// el socket) gana el de origen más directo: terminal, carpeta y luego puerto.
func interfacesDe(ms []domain.Miembro) []Interfaz {
	prioridad := func(o string) int {
		switch o {
		case "terminal":
			return 0
		case "carpeta":
			return 1
		}
		return 2
	}
	porPuerto := map[int]Interfaz{}
	for _, m := range ms {
		origen := m.Origen
		switch origen {
		case domain.OrigenWorktree:
			origen = "carpeta"
		case domain.OrigenEtiqueta: // un contenedor etiquetado o un proceso marcado con AMNESIA_ENV: la UI solo distingue estos cuatro y lo muestra como «puerto»
			origen = "puerto"
		}
		for _, p := range m.Paginas {
			i := Interfaz{URL: urlLocal(p.Puerto), Puerto: p.Puerto, Titulo: p.Titulo, Proceso: m.Nombre, Origen: origen}
			if cur, ok := porPuerto[p.Puerto]; !ok || prioridad(origen) < prioridad(cur.Origen) {
				porPuerto[p.Puerto] = i
			}
		}
	}
	out := make([]Interfaz, 0, len(porPuerto))
	for _, i := range porPuerto {
		out = append(out, i)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Puerto < out[j].Puerto })
	return out
}
