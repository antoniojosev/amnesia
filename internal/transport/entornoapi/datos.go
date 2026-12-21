package entornoapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/datos"
	"github.com/antoniojosev/amnesia/internal/entorno/inspector"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// maxCuerpoSQL acota el cuerpo de una petición con una sentencia (hasta 64 KB de
// SQL; el JSON puede inflarlo al escapar).
const maxCuerpoSQL = 512 << 10

// maxCuerpoFotos acota el cuerpo de POST …/fotos y …/alrededor: hasta
// MaxConsultasFoto sentencias (cada una con el tope de maxCuerpoSQL) más lo demás
// del cuerpo (ruta, cabeceras).
const maxCuerpoFotos = datos.MaxConsultasFoto*maxCuerpoSQL + 64<<10

// plazoFoto es lo más que dura tomar o comparar una foto: cada tabla y cada
// consulta tienen su plazo, pero hasta 100 tablas lo sumarían.
const plazoFoto = 90 * time.Second

// plazoAlrededor es lo más que dura una petición de «antes y después»: dos fotos
// y, entre ellas, una repetición y su espera.
const plazoAlrededor = 90 * time.Second

// PeticionEscritura es el cuerpo de PUT …/entorno/datos.
type PeticionEscritura struct {
	// Escritura activa (true) o apaga (false) la escritura del entorno.
	Escritura *bool `json:"escritura"`
}

// PeticionConexion es el cuerpo de PUT …/entorno/datos/conexiones/{nombre}.
type PeticionConexion struct {
	// Driver es sqlite, postgres o mysql.
	Driver string `json:"driver"`
	// DSN de postgres o mysql. Lleva la contraseña: no se guarda, no se devuelve ni se registra.
	DSN string `json:"dsn,omitempty"`
	// Ruta del archivo SQLite, relativa al worktree de la tarjeta.
	Ruta string `json:"ruta,omitempty"`
	// Remoto permite una base que no está en este equipo (por defecto solo loopback o socket).
	Remoto bool `json:"remoto,omitempty"`
}

// PeticionSQL es el cuerpo de POST …/consultar y POST …/escribir.
type PeticionSQL struct {
	SQL string `json:"sql"`
	// Limite (filas, solo consultar) y PlazoMS (solo consultar): ceros, los de por defecto.
	Limite  int `json:"limite,omitempty"`
	PlazoMS int `json:"plazo_ms,omitempty"`
	// Confirmacion es el código que dio la primera llamada de escribir para esta misma sentencia.
	Confirmacion string `json:"confirmacion,omitempty"`
}

// PeticionFoto es el cuerpo, opcional, de POST …/fotos.
type PeticionFoto struct {
	// Consultas propias a comparar, además de las filas de cada tabla.
	Consultas []string `json:"consultas,omitempty"`
}

// PeticionAlrededor es el cuerpo, opcional, de POST …/alrededor.
type PeticionAlrededor struct {
	Consultas []string `json:"consultas,omitempty"`
	// EsperaMS es lo que se deja pasar tras la petición antes de la foto de después.
	EsperaMS int `json:"espera_ms,omitempty"`
	// Repetir es el número de una petición guardada del inspector, que se repite entre las dos fotos.
	Repetir int64 `json:"repetir,omitempty"`
	// Ruta y Cabeceras son los de PeticionRepetir del inspector.
	Ruta      string            `json:"ruta,omitempty"`
	Cabeceras map[string]string `json:"cabeceras,omitempty"`
}

// RegistrarDatos monta el explorador de datos del entorno de una tarjeta, con la
// forma de ruta de /api/tarjetas/… y la de /api/tableros/…/tarjetas/…:
//   - GET    …/entorno/datos                                          conexiones y si la escritura está activada
//   - PUT    …/entorno/datos                                          activa o apaga la escritura del entorno (PeticionEscritura)
//   - PUT    …/entorno/datos/conexiones/{nombre}                      registra (o reemplaza) una conexión (PeticionConexion)
//   - DELETE …/entorno/datos/conexiones/{nombre}                      la cierra y la olvida
//   - GET    …/datos/conexiones/{nombre}/tablas                       tablas y vistas
//   - GET    …/datos/conexiones/{nombre}/tablas/{tabla}/filas         primeras filas; parámetros: esquema, limite
//   - POST   …/datos/conexiones/{nombre}/consultar                    sentencia en SOLO LECTURA a nivel de base (PeticionSQL)
//   - POST   …/datos/conexiones/{nombre}/escribir                     sentencia que escribe: con la escritura activada y en dos pasos
//     (sin «confirmacion» responde 428 con el código; con él y la misma sentencia, ejecuta) (PeticionSQL)
//   - POST   …/datos/conexiones/{nombre}/fotos                        guarda una foto de la base (PeticionFoto)
//   - POST   …/datos/conexiones/{nombre}/fotos/{id}/comparar          la compara con la base de ahora
//   - GET    …/entorno/datos/fotos  y  …/fotos/{id}                   fotos guardadas
//   - POST   …/datos/conexiones/{nombre}/alrededor                    foto, repetir una petición del inspector, foto y diferencia (PeticionAlrededor)
//
// Como toda la API, viven detrás de proteger: Host local o permitido y, en PUT,
// POST y DELETE, Origin propio; no abren ninguna excepción. «consultar» no
// escribe ni con la escritura activada: la conexión de lectura es de solo
// lectura en la base. El DSN llega solo en el PUT de la conexión y no vuelve a
// salir de aquí: ni en respuestas, ni en errores, ni en logs.
func RegistrarDatos(mux *http.ServeMux, d *app.DatosEntorno) {
	for _, base := range []struct {
		prefijo, tablero string
	}{
		{"/api/tarjetas/{tablero}/{id}/entorno/datos", "tablero"},
		{"/api/tableros/{t}/tarjetas/{id}/entorno/datos", "t"},
	} {
		campo := base.tablero
		ids := func(r *http.Request) (string, string) { return r.PathValue(campo), r.PathValue("id") }
		con := base.prefijo + "/conexiones/{nombre}"

		mux.HandleFunc("GET "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			st, err := d.Estado(tab, id)
			respuestaDatos(w, st, err)
		})
		mux.HandleFunc("PUT "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			var p PeticionEscritura
			if !leerCuerpo(w, r, &p, false) {
				return
			}
			if p.Escritura == nil {
				responder(w, http.StatusBadRequest, map[string]string{"error": "falta «escritura» (true o false)"})
				return
			}
			tab, id := ids(r)
			st, err := d.ActivarEscritura(tab, id, *p.Escritura)
			respuestaDatos(w, st, err)
		})
		mux.HandleFunc("PUT "+con, func(w http.ResponseWriter, r *http.Request) {
			var p PeticionConexion
			if !leerCuerpo(w, r, &p, false) {
				return
			}
			tab, id := ids(r)
			info, err := d.Registrar(r.Context(), tab, id, r.PathValue("nombre"), app.PeticionConexion{Driver: p.Driver, DSN: p.DSN, Ruta: p.Ruta, Remoto: p.Remoto})
			respuestaDatos(w, info, err)
		})
		mux.HandleFunc("DELETE "+con, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			if err := d.Quitar(tab, id, r.PathValue("nombre")); err != nil {
				respuestaDatos(w, nil, err)
				return
			}
			st, err := d.Estado(tab, id)
			respuestaDatos(w, st, err)
		})
		mux.HandleFunc("GET "+con+"/tablas", func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			ts, err := d.Tablas(r.Context(), tab, id, r.PathValue("nombre"))
			if ts == nil {
				ts = []datos.Tabla{}
			}
			respuestaDatos(w, map[string]any{"tablas": ts}, err)
		})
		mux.HandleFunc("GET "+con+"/tablas/{tabla}/filas", func(w http.ResponseWriter, r *http.Request) {
			limite := 0
			if s := r.URL.Query().Get("limite"); s != "" {
				n, err := strconv.Atoi(s)
				if err != nil {
					responder(w, http.StatusBadRequest, map[string]string{"error": "limite inválido"})
					return
				}
				limite = n
			}
			tab, id := ids(r)
			res, err := d.Muestra(r.Context(), tab, id, r.PathValue("nombre"), r.URL.Query().Get("esquema"), r.PathValue("tabla"), limite)
			respuestaDatos(w, res, err)
		})
		mux.HandleFunc("POST "+con+"/consultar", func(w http.ResponseWriter, r *http.Request) {
			var p PeticionSQL
			if !leerCuerpoMax(w, r, &p, false, maxCuerpoSQL) {
				return
			}
			tab, id := ids(r)
			res, err := d.Consultar(r.Context(), tab, id, r.PathValue("nombre"), p.SQL,
				datos.OpcionesConsulta{Limite: p.Limite, Plazo: time.Duration(p.PlazoMS) * time.Millisecond})
			respuestaDatos(w, res, err)
		})
		mux.HandleFunc("POST "+con+"/escribir", func(w http.ResponseWriter, r *http.Request) {
			var p PeticionSQL
			if !leerCuerpoMax(w, r, &p, false, maxCuerpoSQL) {
				return
			}
			tab, id := ids(r)
			res, pend, err := d.Escribir(r.Context(), tab, id, r.PathValue("nombre"), p.SQL, p.Confirmacion)
			switch {
			case err != nil:
				respuestaDatos(w, nil, err)
			case pend != nil:
				responder(w, http.StatusPreconditionRequired, map[string]any{
					"requiere_confirmacion": true,
					"error":                 "confirma la sentencia: vuelve a enviarla con «confirmacion»",
					"confirmacion":          pend.Confirmacion,
					"conexion":              pend.Conexion,
					"sentencia":             pend.Sentencia,
					"caduca":                pend.Caduca,
				})
			default:
				responder(w, http.StatusOK, res)
			}
		})
		mux.HandleFunc("POST "+con+"/fotos", func(w http.ResponseWriter, r *http.Request) {
			var p PeticionFoto
			if !leerCuerpoMax(w, r, &p, true, maxCuerpoFotos) {
				return
			}
			ctx, cancelar := context.WithTimeout(r.Context(), plazoFoto)
			defer cancelar()
			tab, id := ids(r)
			f, err := d.Foto(ctx, tab, id, r.PathValue("nombre"), p.Consultas)
			respuestaDatos(w, f, err)
		})
		mux.HandleFunc("POST "+con+"/fotos/{foto}/comparar", func(w http.ResponseWriter, r *http.Request) {
			ctx, cancelar := context.WithTimeout(r.Context(), plazoFoto)
			defer cancelar()
			tab, id := ids(r)
			c, err := d.Comparar(ctx, tab, id, r.PathValue("nombre"), r.PathValue("foto"))
			respuestaDatos(w, c, err)
		})
		mux.HandleFunc("GET "+base.prefijo+"/fotos", func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			fs, err := d.Fotos(tab, id)
			respuestaDatos(w, map[string]any{"fotos": fs}, err)
		})
		mux.HandleFunc("GET "+base.prefijo+"/fotos/{foto}", func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			f, err := d.FotoGuardada(tab, id, r.PathValue("foto"))
			respuestaDatos(w, f, err)
		})
		mux.HandleFunc("POST "+con+"/alrededor", func(w http.ResponseWriter, r *http.Request) {
			var p PeticionAlrededor
			if !leerCuerpoMax(w, r, &p, true, maxCuerpoFotos) {
				return
			}
			if p.EsperaMS < 0 {
				responder(w, http.StatusBadRequest, map[string]string{"error": "espera_ms inválido"})
				return
			}
			ctx, cancelar := context.WithTimeout(r.Context(), plazoAlrededor)
			defer cancelar()
			tab, id := ids(r)
			res, err := d.Alrededor(ctx, tab, id, r.PathValue("nombre"), app.PeticionAlrededor{
				Consultas: p.Consultas, Espera: time.Duration(p.EsperaMS) * time.Millisecond,
				Repetir: p.Repetir, Ruta: p.Ruta, Cabeceras: p.Cabeceras,
			})
			respuestaDatos(w, res, err)
		})
	}
}

func respuestaDatos(w http.ResponseWriter, v any, err error) {
	if err != nil {
		responder(w, codigoDatos(err), map[string]string{"error": err.Error()})
		return
	}
	responder(w, http.StatusOK, v)
}

// codigoDatos traduce los errores del explorador a códigos HTTP. Lo que pide mal
// quien llama es 4xx, lo que rechaza la base es 422, lo que no se alcanza es 502.
func codigoDatos(err error) int {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, hub.ErrTableroNoExiste), errors.Is(err, app.ErrSinWorkspace),
		errors.Is(err, datos.ErrNoExiste), errors.Is(err, inspector.ErrNoExiste):
		return http.StatusNotFound
	case errors.Is(err, datos.ErrSpec), errors.Is(err, datos.ErrRemoto), errors.Is(err, datos.ErrSentencia),
		errors.Is(err, archivos.ErrRutaInvalida), errors.Is(err, app.ErrEntornoPeticion), errors.Is(err, inspector.ErrPeticion):
		return http.StatusBadRequest
	case errors.Is(err, datos.ErrEscrituraInactiva), errors.Is(err, datos.ErrSoloLectura), errors.Is(err, datos.ErrConfirmacion),
		errors.Is(err, datos.ErrMuchas), errors.Is(err, inspector.ErrNoRepetible), errors.Is(err, inspector.ErrSinEntorno):
		return http.StatusConflict
	case errors.Is(err, app.ErrSinRepo):
		return http.StatusUnprocessableEntity
	case errors.Is(err, datos.ErrSQL):
		return http.StatusUnprocessableEntity
	case errors.Is(err, datos.ErrConexion):
		return http.StatusBadGateway
	case errors.Is(err, datos.ErrCerrado), errors.Is(err, app.ErrEntornosNoDisponibles), errors.Is(err, inspector.ErrNoDisponible):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}
