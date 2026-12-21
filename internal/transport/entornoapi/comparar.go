package entornoapi

import (
	"net/http"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/entorno/comparar"
)

// PeticionBaseAPI es el cuerpo opcional de POST …/entorno/base/up.
type PeticionBaseAPI struct {
	// Repo es el repo de la tarjeta cuyo entorno se compara (vacío = el único).
	Repo string `json:"repo,omitempty"`
	// Base es la rama o el commit con el que se compara. Vacío: la rama de la que
	// partió la tarjeta, la base del workspace, o main o master.
	Base string `json:"base,omitempty"`
	// Esperar bloquea la respuesta hasta que la base sale de «arrancando».
	Esperar bool `json:"esperar,omitempty"`
}

// PeticionComparar es el cuerpo de POST …/entorno/comparar: la petición que se
// hace a los dos entornos, igual, y cómo se compara.
type PeticionComparar struct {
	// Ruta de la app con su consulta, absoluta y sin host: «/api/items?x=1».
	Ruta string `json:"ruta"`
	// Metodo: GET, POST, PUT, PATCH, DELETE, HEAD u OPTIONS (vacío = GET).
	Metodo    string            `json:"metodo,omitempty"`
	Cabeceras map[string]string `json:"cabeceras,omitempty"`
	Cuerpo    string            `json:"cuerpo,omitempty"`
	// Ignorar son claves JSON (o rutas «$.a.b») que no se comparan: los valores
	// que cambian en cada petición.
	Ignorar []string `json:"ignorar,omitempty"`
	// MaxDiferencias limita las diferencias de JSON que se listan (0 = 100).
	MaxDiferencias int `json:"max_diferencias,omitempty"`
	// Repo y Base: ver PeticionBaseAPI.
	Repo string `json:"repo,omitempty"`
	Base string `json:"base,omitempty"`
	// NoArrancar: si la base no está en marcha, responde 409 en vez de levantarla.
	NoArrancar bool `json:"no_arrancar,omitempty"`
}

// maxCuerpoComparar es el tope del cuerpo de POST …/entorno/comparar: el cuerpo
// de la petición a la app (hasta app.MaxCuerpoSolicitud) más sus demás campos.
const maxCuerpoComparar = app.MaxCuerpoSolicitud + 64<<10

// registrarComparar monta la comparación contra la base (E3.6), con la forma de
// ruta de /api/tarjetas/… y la de /api/tableros/…/tarjetas/…:
//   - GET  …/entorno/base          estado de la base de comparación (app.BaseEntorno)
//   - POST …/entorno/base/up       la levanta: un worktree de main (o de la rama de la que partió la tarjeta) con el mismo manifiesto (cuerpo opcional: PeticionBaseAPI)
//   - POST …/entorno/base/down     la apaga; el worktree se conserva
//   - POST …/entorno/base/destroy  la apaga y borra su worktree y sus datos
//   - POST …/entorno/comparar      hace la misma petición al entorno de la tarjeta y a la base y devuelve el diff (app.Comparacion); levanta la base si hace falta
//
// Como toda la API, viven detrás de proteger (Host local o permitido y, en los
// POST, Origin propio). La petición a comparar solo aporta método, ruta (que
// debe ser absoluta y sin host), cabeceras y cuerpo: el destino sale siempre del
// daemon, y el proxy solo enruta a puertos de loopback de entornos. Lo que se
// ejecuta para levantar la base sale del manifiesto del workspace.
func registrarComparar(mux *http.ServeMux, en *app.Entornos) {
	for _, base := range []struct {
		prefijo, tablero string
	}{
		{"/api/tarjetas/{tablero}/{id}/entorno", "tablero"},
		{"/api/tableros/{t}/tarjetas/{id}/entorno", "t"},
	} {
		campo := base.tablero
		ids := func(r *http.Request) (string, string) { return r.PathValue(campo), r.PathValue("id") }

		mux.HandleFunc("GET "+base.prefijo+"/base", func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			res, err := en.EstadoBase(r.Context(), tab, id)
			respuestaBase(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/base/up", func(w http.ResponseWriter, r *http.Request) {
			var p PeticionBaseAPI
			if !leerCuerpo(w, r, &p, true) {
				return
			}
			tab, id := ids(r)
			res, err := en.UpBase(r.Context(), app.PeticionBase{Tablero: tab, Tarjeta: id, Repo: p.Repo, Base: p.Base, Esperar: p.Esperar})
			respuestaBase(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/base/down", func(w http.ResponseWriter, r *http.Request) {
			if !leerCuerpo(w, r, &struct{}{}, true) {
				return
			}
			tab, id := ids(r)
			res, err := en.DownBase(r.Context(), tab, id)
			respuestaBase(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/base/destroy", func(w http.ResponseWriter, r *http.Request) {
			if !leerCuerpo(w, r, &struct{}{}, true) {
				return
			}
			tab, id := ids(r)
			res, err := en.DestroyBase(r.Context(), tab, id)
			respuestaBase(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/comparar", func(w http.ResponseWriter, r *http.Request) {
			var p PeticionComparar
			if !leerCuerpoMax(w, r, &p, false, maxCuerpoComparar) {
				return
			}
			tab, id := ids(r)
			res, err := en.Comparar(r.Context(), app.PeticionComparar{
				Tablero: tab, Tarjeta: id, Repo: p.Repo, Base: p.Base, NoArrancar: p.NoArrancar,
				Solicitud: app.SolicitudEntorno{Metodo: p.Metodo, Ruta: p.Ruta, Cabeceras: p.Cabeceras, Cuerpo: p.Cuerpo},
				Opciones:  comparar.Opciones{Ignorar: p.Ignorar, MaxDiferencias: p.MaxDiferencias},
			})
			if err != nil {
				responder(w, codigoCiclo(err), map[string]string{"error": err.Error()})
				return
			}
			responder(w, http.StatusOK, res)
		})
	}
}

func respuestaBase(w http.ResponseWriter, res app.BaseEntorno, err error) {
	if err != nil {
		responder(w, codigoCiclo(err), map[string]string{"error": err.Error()})
		return
	}
	responder(w, http.StatusOK, res)
}
