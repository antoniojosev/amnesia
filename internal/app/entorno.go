package app

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

func urlLocal(puerto int) string { return fmt.Sprintf("http://localhost:%d", puerto) }

// busquedaDe dice qué procesos, carpetas, puertos y contenedores son de la tarjeta.
func (t *Trabajo) busquedaDe(tablero string, tj domain.Tarjeta) contratos.Busqueda {
	b := contratos.Busqueda{Excluir: []int{os.Getpid()}, Etiqueta: tj.ID, Entorno: tj.Entorno.Slug}
	if t.Terminales != nil {
		id := IDTerminal(tablero, tj.ID)
		for _, i := range t.Terminales.Listar() {
			if i.Viva && (i.ID == id || strings.HasPrefix(i.ID, id+"-")) {
				b.Raices = append(b.Raices, i.PID)
			}
		}
	}
	t.mu.Lock()
	ws, ok := t.workspaces[tablero]
	t.mu.Unlock()
	if ok {
		b.Workspace = ws.Nombre
		b.Dueño = puertosentorno.Dueño(ws.Nombre, tj.ID)
		for _, r := range tj.Repos {
			if wt, ok := strings.CutPrefix(r.Worktree, ws.Host+":"); ok && wt != "" {
				b.Worktrees = append(b.Worktrees, wt)
			}
		}
	}
	if t.PuertoDe != nil {
		if p := t.PuertoDe(tj.ID); p > 0 {
			b.Puertos = append(b.Puertos, p)
		}
	}
	return b
}

// observar pregunta al descubrimiento qué tiene la tarjeta corriendo. Sin
// descubrimiento configurado (nil) o con un fallo, la tarjeta se queda sin
// miembros observados y, si se sabe, con el motivo en los avisos.
func (t *Trabajo) observar(ctx context.Context, tablero string, tj domain.Tarjeta) ([]domain.Miembro, []string) {
	if t.Descubrir == nil {
		return nil, []string{"Este daemon no tiene descubrimiento de procesos configurado."}
	}
	b := t.busquedaDe(tablero, tj)
	if o, ok := t.Descubrir.(contratos.Observador); ok {
		r, err := o.Observar(ctx, b)
		if err != nil {
			return nil, []string{avisoObservacionFallida + err.Error()}
		}
		return r.Miembros, r.Avisos
	}
	ms, err := t.Descubrir.Miembros(ctx, b)
	if err != nil {
		return nil, []string{avisoObservacionFallida + err.Error()}
	}
	return ms, nil
}

// avisoObservacionFallida abre el aviso que deja observar cuando el descubrimiento
// falla: quien decide con lo observado (el barrido de exposiciones) lo distingue
// de «no hay nada».
const avisoObservacionFallida = "No se pudo observar el entorno: "

// observacionFallida dice si los avisos de EntornoTarjeta traen el de una
// observación que no pudo hacerse.
func observacionFallida(avisos []string) bool {
	for _, a := range avisos {
		if strings.HasPrefix(a, avisoObservacionFallida) {
			return true
		}
	}
	return false
}

// EntornoTarjeta devuelve el entorno de la tarjeta: lo que el log de eventos tiene
// registrado de él, el estado vivo de lo que amnesia lanzó y lo que ahora mismo
// hay corriendo (observados). Toda tarjeta tiene uno; si no hay nada, su estado
// es «vacio».
func (t *Trabajo) EntornoTarjeta(ctx context.Context, tablero, tarjeta string) (domain.Entorno, error) {
	tj, err := t.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return domain.Entorno{}, err
	}
	en := tj.Entorno
	if t.Entornos != nil { // el estado vivo de lo que este daemon lanzó es más reciente que el último evento
		en = t.Entornos.superponer(tablero, tj.ID, en)
	}
	t.mu.Lock()
	ws, ok := t.workspaces[tablero]
	t.mu.Unlock()
	if ok && en.Workspace == "" {
		en.Workspace = ws.Nombre
	}
	if en.Repo == "" && len(tj.Repos) == 1 {
		en.Repo = tj.Repos[0].Repo
	}
	obs, avisos := t.observar(ctx, tablero, tj)
	en = en.ConObservados(obs, t.ahora())
	en.Avisos = avisos
	if t.ErroresDe != nil { // el proyecto de errores ya conocido; no llama a la herramienta
		if l := t.ErroresDe(tablero, tj.ID); l != nil {
			en.Errores = l
		}
	}
	if t.RedDe != nil { // si está expuesto en la red local; sin token
		en.Red = t.RedDe(tablero, tj.ID)
	}
	if t.CorreoDe != nil { // el atrapa-correos que se sabe en marcha; no llama a Docker
		en.Correo = t.CorreoDe(tablero, tj.ID)
	}
	return en, nil
}
