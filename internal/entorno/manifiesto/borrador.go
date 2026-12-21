package manifiesto

import (
	"fmt"
	"strings"
)

// Fuentes son los archivos del repo que ya describen cómo arrancarlo, tal como
// se leyeron.
type Fuentes struct {
	Devcontainer *Devcontainer `json:"devcontainer,omitempty"`
	Compose      *Compose      `json:"compose,omitempty"`
}

// Analisis es lo que se sabe de un repo mirando sus archivos.
type Analisis struct {
	// Borrador es el manifiesto que se propone sin que nadie escriba nada.
	Borrador Manifiesto
	Fuentes  Fuentes
	// Stacks son los que se reconocieron: «compose» y «devcontainer» si el repo
	// los trae y luego los de lenguaje (node/next, go, php/laravel…).
	Stacks []string
	// Avisos dicen qué no se pudo leer o qué conviene saber.
	Avisos []string
}

// Analizar lee las fuentes del repo en dir y arma el borrador. Nunca falla: lo
// que no se pudo leer queda como aviso y el borrador se hace con lo demás.
//
// Qué manda, por prioridad:
//  1. un devcontainer.json que usa compose (dockerComposeFile): describe el
//     entorno completo;
//  2. el compose.yaml de la raíz;
//  3. un devcontainer.json con imagen o Dockerfile;
//  4. el stack detectado por sus archivos, nivel 1 si hay comando;
//  5. nada: nivel 0, solo observar.
func Analizar(dir string) Analisis {
	return analizar(nuevoRepo(dir))
}

func analizar(r repo) Analisis {
	var a Analisis
	aviso := func(f string, args ...any) { a.Avisos = append(a.Avisos, fmt.Sprintf(f, args...)) }

	dc, avs, err := r.leerDevcontainer()
	a.Avisos = append(a.Avisos, avs...)
	if err != nil {
		aviso("%v", err)
		dc = nil
	}
	if dc != nil && dc.Imagen == "" && dc.Dockerfile == "" && len(dc.Compose) == 0 {
		aviso("%s no declara image, dockerFile ni dockerComposeFile: no dice cómo arrancar nada.", dc.Ruta)
		dc = nil
	}
	a.Fuentes.Devcontainer = dc
	composeRepo := r.archivosComposeDelRepo()

	// Qué compose se lee: el del devcontainer si lo trae; si no, el de la raíz.
	archivos := composeRepo
	usaDevcontainer := dc != nil && len(dc.Compose) > 0
	if usaDevcontainer {
		archivos = dc.Compose
	}
	if len(archivos) > 0 {
		c, err := r.leerCompose(archivos, nil)
		if err != nil {
			aviso("%v", err)
			if !usaDevcontainer {
				archivos = nil
			}
		} else {
			a.Fuentes.Compose = c
		}
	}

	det := detectarStack(r)
	a.Avisos = append(a.Avisos, det.Avisos...)
	if len(composeRepo) > 0 || usaDevcontainer {
		a.Stacks = append(a.Stacks, "compose")
	}
	if dc != nil {
		a.Stacks = append(a.Stacks, "devcontainer")
	}
	a.Stacks = append(a.Stacks, det.Stacks...)

	b := Manifiesto{Origen: OrigenNinguno}
	switch {
	case usaDevcontainer:
		b.Origen, b.Stack, b.Nivel = OrigenDevcontainer, "devcontainer", NivelCompose
		b.Compose = Lista(dc.Compose)
		a.aplicarDevcontainer(&b, dc)
		a.aplicarCompose(&b, a.Fuentes.Compose, dc.Servicio, dc.Puertos)
		a.avisarTestsEnContenedor(det)
	case len(archivos) > 0:
		b.Origen, b.Stack, b.Nivel = OrigenCompose, "compose", NivelCompose
		b.Compose = Lista(archivos)
		a.aplicarCompose(&b, a.Fuentes.Compose, "", nil)
		a.avisarTestsEnContenedor(det)
	case dc != nil:
		b.Origen, b.Stack, b.Nivel = OrigenDevcontainer, "devcontainer", NivelCompose
		a.aplicarDevcontainer(&b, dc)
		a.avisarTestsEnContenedor(det)
	case det.Principal != nil:
		p := det.Principal
		b.Stack, b.Nivel, b.Comando, b.Tests = p.Stack, NivelProceso, p.Comando, det.Tests
		if p.Puerto > 0 {
			b.App = &App{Puerto: p.Puerto}
		}
	default:
		b.Nivel = NivelObservar
		b.Tests = det.Tests
		if len(det.Stacks) > 0 {
			b.Stack = det.Stacks[0]
		} else {
			aviso("No se reconoció ningún stack en la raíz del repo: se puede declarar a mano o dejar que amnesia solo observe.")
		}
	}
	a.Borrador = b
	return a
}

// avisarTestsEnContenedor decide qué pasa con los tests cuando el entorno corre
// en contenedores: el comando que se detecta por los archivos del repo
// (npm run test, go test…) correría en el host, no en el contenedor, y no se
// sabe en cuál servicio ni con qué runtime. El borrador lo deja vacío y lo dice.
func (a *Analisis) avisarTestsEnContenedor(det Deteccion) {
	if det.Tests != "" {
		a.Avisos = append(a.Avisos, fmt.Sprintf("Se detectó %q como comando de pruebas, pero el entorno corre en contenedores y el borrador no sabe dónde correrlo: decláralo en tests si quieres usarlo.", det.Tests))
	}
}

// aplicarDevcontainer vuelca lo que dice el devcontainer.json al borrador.
func (a *Analisis) aplicarDevcontainer(b *Manifiesto, dc *Devcontainer) {
	b.Devcontainer = dc.Ruta
	b.Preparar = dc.Preparar
	for _, p := range dc.Puertos {
		b.Puertos = append(b.Puertos, p.Puerto)
	}
	// La app es el primer puerto sin servicio (el del contenedor de desarrollo) o
	// el que se refiere explícitamente a ese servicio.
	for _, p := range dc.Puertos {
		if p.Servicio == "" || (dc.Servicio != "" && p.Servicio == dc.Servicio) {
			b.App = &App{Puerto: p.Puerto}
			break
		}
	}
}

// aplicarCompose propone cuál es la app y cuál los datos, y avisa de lo que
// va a estorbar al levantar el entorno más de una vez. servicioDev es el
// «service» del devcontainer.json ("" si no hay) y reenviados sus forwardPorts.
//
// Si servicioDev existe en el compose, ese es la app, aunque no publique puertos
// (lo típico es un `sleep infinity` con el puerto en forwardPorts). Dos
// excepciones: si ningún forwardPorts se refiere al contenedor de desarrollo
// (sin servicio o con el suyo) pero alguno nombra otro servicio del compose que
// no sea de datos, la app es ese; y si servicioDev no existe en el compose, la
// app sale de los puertos que publica el compose y el forwardPorts del
// contenedor de desarrollo no le pertenece.
func (a *Analisis) aplicarCompose(b *Manifiesto, c *Compose, servicioDev string, reenviados []PuertoReenviado) {
	if c == nil {
		return
	}
	var app *ServicioCompose
	if servicioDev != "" {
		app = c.servicio(servicioDev)
		if app == nil {
			a.Avisos = append(a.Avisos, fmt.Sprintf("El service %q del devcontainer.json no existe en el compose: la app se propone a partir de los puertos que publica el compose.", servicioDev))
		}
	}
	if app != nil {
		if otro, puerto := servicioReenviado(c, servicioDev, reenviados); otro != nil {
			app = otro
			b.App = &App{Puerto: puerto}
		}
	} else {
		app = c.servicioApp()
		if servicioDev != "" && b.App != nil {
			// El puerto salió del forwardPorts del contenedor de desarrollo, que no es la app.
			b.App.Puerto = 0
			if *b.App == (App{}) {
				b.App = nil
			}
		}
	}
	switch {
	case app != nil:
		if b.App == nil {
			b.App = &App{}
		}
		b.App.Servicio = app.Nombre
		switch {
		case app.puertoInterno() > 0:
			b.App.PuertoInterno = app.puertoInterno()
		case b.App.Puerto > 0:
			// Un forwardPorts habla del puerto dentro del contenedor del servicio.
			b.App.PuertoInterno = b.App.Puerto
		}
	case len(c.Servicios) > 0 && (b.App == nil || b.App.Puerto == 0):
		a.Avisos = append(a.Avisos, "Ningún servicio de compose publica puertos: no hay una app con URL que mostrar.")
	}
	if d := c.servicioDatos(); d != nil {
		b.Datos = &Datos{Tipo: d.Datos, Servicio: d.Nombre}
	}
	var fijos []string
	for _, s := range c.Servicios {
		if s.NombreContenedor != "" {
			fijos = append(fijos, s.Nombre)
		}
	}
	if len(fijos) > 0 {
		a.Avisos = append(a.Avisos, fmt.Sprintf("Los servicios %s fijan container_name: con ese nombre dos entornos del mismo repo no pueden convivir.", strings.Join(fijos, ", ")))
	}
}

// servicioReenviado busca, entre los forwardPorts, el servicio que debe ser la
// app cuando ninguno se refiere al contenedor de desarrollo: el primero que
// nombra un servicio del compose que no es de datos. Devuelve también su puerto.
// nil si algún puerto es del contenedor de desarrollo o ninguno sirve.
func servicioReenviado(c *Compose, servicioDev string, reenviados []PuertoReenviado) (*ServicioCompose, int) {
	for _, p := range reenviados {
		if p.Servicio == "" || p.Servicio == servicioDev {
			return nil, 0
		}
	}
	for _, p := range reenviados {
		if s := c.servicio(p.Servicio); s != nil && s.Datos == "" {
			return s, p.Puerto
		}
	}
	return nil, 0
}
