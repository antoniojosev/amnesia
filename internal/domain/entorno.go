package domain

import (
	"fmt"
	"sort"
	"time"
)

// Estados del entorno de una tarjeta. «creando» es el valor que escribía la
// versión anterior de Entorno; se sigue aceptando al leer, pero no se produce.
const (
	EntornoVacio      = "vacio"      // la tarjeta no tiene nada corriendo
	EntornoObservado  = "observado"  // hay procesos o contenedores suyos, que amnesia no lanzó
	EntornoArrancando = "arrancando" // amnesia lo está levantando
	EntornoListo      = "listo"
	EntornoCaido      = "caido"
	EntornoApagado    = "apagado"
	// EntornoNoDisponible: el nivel pedido necesita algo que este host no tiene
	// (Docker, por ejemplo). El motivo va aparte, en una frase para la persona.
	EntornoNoDisponible = "no_disponible"
)

// Tipos de miembro observado.
const (
	MiembroProceso    = "proceso"
	MiembroContenedor = "contenedor"
)

// Por qué un proceso o contenedor cuenta como parte del entorno. La
// pertenencia se calcula, no se declara.
const (
	OrigenTerminal = "terminal" // desciende de una terminal de la tarjeta
	OrigenWorktree = "worktree" // su cwd está dentro del worktree de la tarjeta
	OrigenEtiqueta = "etiqueta" // contenedor con la etiqueta amnesia.tarjeta, o proceso marcado con AMNESIA_ENV=<entorno> en su entorno
	OrigenPuerto   = "puerto"   // escucha en un puerto reservado para la tarjeta
	OrigenDueno    = "dueno"    // un gestor de procesos (pm) lo atribuye al dueño de la tarjeta
)

// Pagina es un puerto de un miembro que responde HTML: lo que el navegador de
// la tarjeta puede mostrar.
type Pagina struct {
	Puerto int    `json:"puerto"`
	Titulo string `json:"titulo,omitempty"`
}

// Miembro es algo que la tarjeta tiene corriendo y que amnesia observó, lo haya
// lanzado ella o la persona en su terminal.
type Miembro struct {
	Tipo       string   `json:"tipo"` // proceso | contenedor
	PID        int      `json:"pid,omitempty"`
	Contenedor string   `json:"contenedor,omitempty"` // id corto
	Nombre     string   `json:"nombre,omitempty"`     // programa o contenedor
	Comando    string   `json:"comando,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	Puertos    []int    `json:"puertos,omitempty"`
	HTML       bool     `json:"html"`
	Paginas    []Pagina `json:"paginas,omitempty"`
	CPU        float64  `json:"cpu,omitempty"`     // % de CPU desde que arrancó el proceso
	Memoria    uint64   `json:"memoria,omitempty"` // bytes residentes
	Origen     string   `json:"origen"`
	// Dueño y Unidad los pone un gestor de procesos que sabe de quién es el
	// proceso (el adaptador de pm): el dueño tal como lo guarda el gestor y el
	// nombre de la unidad que lo lanzó. Vacíos si nadie lo atribuyó.
	Dueño  string `json:"dueno,omitempty"`
	Unidad string `json:"unidad,omitempty"`
}

// Limites de recursos de un miembro lanzado por amnesia (0 = sin límite).
type Limites struct {
	CPUs      float64 `json:"cpus,omitempty"`
	MemoriaMB int     `json:"memoria_mb,omitempty"`
}

// Lanzado es un miembro que amnesia arrancó y supervisa.
type Lanzado struct {
	Nombre  string  `json:"nombre"`
	Tipo    string  `json:"tipo"` // proceso | compose | receta
	Unidad  string  `json:"unidad,omitempty"`
	PIDs    []int   `json:"pids,omitempty"`
	Puertos []int   `json:"puertos,omitempty"`
	Log     string  `json:"log,omitempty"`
	Limites Limites `json:"limites,omitzero"`
}

// App es el puerto principal del entorno: el declarado o el primer HTML observado.
type App struct {
	Puerto int    `json:"puerto,omitempty"`
	URL    string `json:"url"`
}

// Manifiesto dice de dónde sale cómo se arranca el entorno.
type Manifiesto struct {
	Origen string `json:"origen"` // devcontainer | compose | propio | ninguno
	Nivel  int    `json:"nivel"`  // 0 observar · 1 proceso · 2 compose · 3 receta
}

// PuertosEntorno son los puertos que amnesia reservó para el entorno.
type PuertosEntorno struct {
	Asignados []int  `json:"asignados,omitempty"`
	Proveedor string `json:"proveedor,omitempty"` // propio | pm
}

// ErroresEntorno enlaza el entorno con la herramienta de errores que use.
type ErroresEntorno struct {
	Proveedor  string `json:"proveedor"`
	ProyectoID string `json:"proyecto_id,omitempty"`
	DSN        string `json:"dsn,omitempty"`
	Panel      string `json:"panel,omitempty"`
}

// RedEntorno dice si la app del entorno está expuesta en la red local (E3.4).
// No lleva el token ni la URL con él: eso solo lo da GET …/entorno/red.
type RedEntorno struct {
	Activa bool `json:"activa"`
	// Direccion es donde escucha, sin token: http://<ip>:<puerto>.
	Direccion string `json:"direccion,omitempty"`
}

// CorreoEntorno dice si el entorno tiene atrapa-correos (E3.5) y dónde envía su
// correo la app. Lleva lo mismo que las variables SMTP_HOST y SMTP_PORT que
// recibe el entorno: nada secreto.
type CorreoEntorno struct {
	Activo bool `json:"activo"`
	// SMTPHost y SMTPPuerto son adonde la app envía el correo (loopback).
	SMTPHost   string `json:"smtp_host,omitempty"`
	SMTPPuerto int    `json:"smtp_puerto,omitempty"`
}

// Tipos de fuente de un snapshot.
const (
	SnapshotCarpeta = "carpeta" // una carpeta del worktree de la tarjeta
	SnapshotArchivo = "archivo" // un archivo del worktree (una base SQLite, por ejemplo)
	SnapshotVolumen = "volumen" // un volumen de Docker del proyecto Compose del entorno
)

// Snapshot es una copia de los datos del entorno a la que se puede volver.
type Snapshot struct {
	ID     string    `json:"id"`
	Nombre string    `json:"nombre,omitempty"`
	Creado time.Time `json:"creado"`
	// Bytes es lo que ocupa la copia en disco (comprimida).
	Bytes int64 `json:"bytes,omitempty"`
	// Tipo es carpeta, archivo o volumen; Fuente, la ruta relativa al worktree o
	// el nombre del volumen que se copió.
	Tipo   string `json:"tipo,omitempty"`
	Fuente string `json:"fuente,omitempty"`
	// EnMarcha dice que la copia se tomó con el entorno en marcha: una base de
	// datos que estaba escribiendo puede haber quedado a medias.
	EnMarcha bool `json:"en_marcha,omitempty"`
}

// Entorno es lo que una tarjeta tiene corriendo. Toda tarjeta tiene uno, aunque
// esté vacío. Los campos Tipo, Slug, URL y Estado son los que ya guardaba el
// evento entorno.cambiado; el resto es la proyección ampliada y es opcional
// (un evento viejo, o un daemon viejo, no los trae).
//
// Observados y Avisos solo los llena la consulta en vivo del daemon: son
// efímeros y no se guardan en el log de eventos.
type Entorno struct {
	Tipo   string `json:"tipo,omitempty"`
	Slug   string `json:"slug,omitempty"`
	URL    string `json:"url,omitempty"`
	Estado string `json:"estado,omitempty"` // ver las constantes Entorno*
	// Motivo explica el estado en una frase para la persona («caido: falta la
	// base de datos», «no_disponible: Docker no responde»). Nunca cita el log
	// ni lleva secretos. Vacío si el estado no necesita explicación.
	Motivo string `json:"motivo,omitempty"`

	Workspace  string    `json:"workspace,omitempty"`
	Repo       string    `json:"repo,omitempty"`
	Observados []Miembro `json:"observados,omitempty"`
	Lanzados   []Lanzado `json:"lanzados,omitempty"`
	// Acciones son los nombres de las acciones del manifiesto que se pueden
	// pedir con POST …/entorno/accion (solo las declara una receta).
	Acciones    []string        `json:"acciones,omitempty"`
	App         *App            `json:"app,omitempty"`
	Manifiesto  *Manifiesto     `json:"manifiesto,omitempty"`
	Puertos     *PuertosEntorno `json:"puertos,omitempty"`
	Errores     *ErroresEntorno `json:"errores,omitempty"`
	Red         *RedEntorno     `json:"red,omitempty"`
	Correo      *CorreoEntorno  `json:"correo,omitempty"`
	Snapshots   []Snapshot      `json:"snapshots,omitempty"`
	Creado      time.Time       `json:"creado,omitzero"`
	UltimaActiv time.Time       `json:"ultima_actividad,omitzero"`
	ApagadoEn   time.Time       `json:"apagado_en,omitzero"`

	// Avisos dice qué no se pudo observar en este host (sin /proc, sin Docker,
	// sin permiso para ver los sockets…), para que la UI lo declare.
	Avisos []string `json:"avisos,omitempty"`
}

// EstadoDeAmnesia dice si el estado es de un entorno que amnesia lanzó y
// gobierna (arrancando, listo, caído, apagado o no disponible), a diferencia de
// los que solo se observan: ConObservados no los pisa con lo que ve.
func EstadoDeAmnesia(estado string) bool {
	switch estado {
	case EntornoArrancando, EntornoListo, EntornoCaido, EntornoApagado, EntornoNoDisponible:
		return true
	}
	return false
}

// EstadoEnMarcha dice si el estado es el de un entorno que amnesia lanzó y
// debería estar corriendo (arrancando, listo o caído): lo que un daemon recién
// reiniciado ya no supervisa.
func EstadoEnMarcha(estado string) bool {
	switch estado {
	case EntornoArrancando, EntornoListo, EntornoCaido:
		return true
	}
	return false
}

// PuertosAsignados son los puertos que amnesia reservó para el entorno (nil si no hay).
func (e Entorno) PuertosAsignados() []int {
	if e.Puertos == nil {
		return nil
	}
	return e.Puertos.Asignados
}

// ConObservados devuelve una copia con los miembros observados ahora y lo que
// de ellos se deriva: el estado (si aún no lo gobierna amnesia), la app
// principal y la última actividad.
func (e Entorno) ConObservados(obs []Miembro, ahora time.Time) Entorno {
	e.Observados = obs
	if len(obs) > 0 {
		e.UltimaActiv = ahora
	}
	switch e.Estado {
	case "", "creando", EntornoVacio, EntornoObservado:
		if len(obs) == 0 {
			e.Estado, e.Motivo = EntornoVacio, ""
		} else {
			e.Estado = EntornoObservado
		}
	}
	if e.App == nil {
		if p := PrimeraPagina(obs); p != nil {
			e.App = &App{Puerto: p.Puerto, URL: fmt.Sprintf("http://localhost:%d", p.Puerto)}
		}
	}
	return e
}

// PrimeraPagina es la página HTML de menor puerto entre los miembros, o nil.
func PrimeraPagina(obs []Miembro) *Pagina {
	var mejor *Pagina
	for _, m := range obs {
		for _, p := range m.Paginas {
			if mejor == nil || p.Puerto < mejor.Puerto {
				p := p
				mejor = &p
			}
		}
	}
	return mejor
}

// OrdenarMiembros deja los miembros en un orden estable: por origen (terminal,
// worktree, etiqueta, puerto), luego por pid o contenedor.
func OrdenarMiembros(ms []Miembro) {
	rango := map[string]int{OrigenTerminal: 0, OrigenWorktree: 1, OrigenEtiqueta: 2, OrigenPuerto: 3, OrigenDueno: 4}
	sort.SliceStable(ms, func(i, j int) bool {
		a, b := ms[i], ms[j]
		if rango[a.Origen] != rango[b.Origen] {
			return rango[a.Origen] < rango[b.Origen]
		}
		if a.PID != b.PID {
			return a.PID < b.PID
		}
		return a.Contenedor < b.Contenedor
	})
}
