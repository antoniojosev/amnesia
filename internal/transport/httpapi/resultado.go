package httpapi

import (
	"net/http"
	"sort"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// ResultadoTarjeta es lo que necesita quien delegó trabajo en una tarjeta para
// saber cómo va y qué salió, sin leer su código: estado, casillas, grupo, PR, las
// últimas sesiones con su resultado y lo último de la bitácora. Es la ruta que
// general_access deja usar con «delegate».
type ResultadoTarjeta struct {
	ID                 string                 `json:"id"`
	Titulo             string                 `json:"titulo"`
	Estado             string                 `json:"estado"`
	Bloqueada          bool                   `json:"bloqueada"`
	CasillasPendientes int                    `json:"casillas_pendientes"`
	CasillasTotal      int                    `json:"casillas_total"`
	Grupo              *domain.Grupo          `json:"grupo,omitempty"`
	PREstado           *app.EstadoPR          `json:"pr_estado,omitempty"`
	Cierre             domain.EstadoCierre    `json:"cierre,omitempty"`
	Sesiones           []domain.SesionTarjeta `json:"sesiones"`
	Ultimo             []LineaResultado       `json:"ultimo"`
}

// LineaResultado es una entrada de la bitácora, una decisión o un problema.
type LineaResultado struct {
	Ts    time.Time `json:"ts"`
	Tipo  string    `json:"tipo"` // nota | decision | problema
	Autor string    `json:"autor,omitempty"`
	Texto string    `json:"texto"`
}

func (a *api) resultado(w http.ResponseWriter, r *http.Request) {
	t, err := a.Servicio.Tarjeta(r.PathValue("t"), r.PathValue("id"))
	if err != nil {
		fallo(w, err)
		return
	}
	out := ResultadoTarjeta{
		ID: t.ID, Titulo: t.Titulo, Estado: t.Estado, Bloqueada: t.Bloqueada,
		CasillasPendientes: t.CasillasPendientes(), Grupo: t.Grupo, Cierre: t.Cierre,
	}
	if s, ok := t.SpecVigente(); ok {
		out.CasillasTotal = len(s.HechoCuando)
	}
	if a.EstadoPR != nil {
		out.PREstado = a.EstadoPR(r.PathValue("t"), t.ID)
	}
	ses := t.Sesiones
	if len(ses) > 3 {
		ses = ses[len(ses)-3:]
	}
	out.Sesiones = append([]domain.SesionTarjeta{}, ses...)
	var lineas []LineaResultado
	for _, e := range t.Bitacora {
		lineas = append(lineas, LineaResultado{Ts: e.Ts, Tipo: "nota", Autor: e.Autor.ID, Texto: e.Texto})
	}
	for _, d := range t.Decisiones {
		txt := d.Que
		if d.PorQue != "" {
			txt += " — " + d.PorQue
		}
		lineas = append(lineas, LineaResultado{Ts: d.Ts, Tipo: "decision", Autor: d.Autor.ID, Texto: txt})
	}
	for _, p := range t.Problemas {
		lineas = append(lineas, LineaResultado{Ts: p.Ts, Tipo: "problema", Autor: p.Autor.ID, Texto: p.Texto})
	}
	sort.SliceStable(lineas, func(i, j int) bool { return lineas[i].Ts.Before(lineas[j].Ts) })
	if len(lineas) > 10 {
		lineas = lineas[len(lineas)-10:]
	}
	out.Ultimo = append([]LineaResultado{}, lineas...)
	escribir(w, http.StatusOK, out)
}
