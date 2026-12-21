// Package app contiene los casos de uso. CLI, HTTP, MCP y hooks llaman aquí;
// nunca al hub ni al dominio directamente.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

// Tableros es la parte del hub que usan los casos de uso. Permite usar el hub
// embebido o, más adelante, un cliente del hub remoto con la misma forma.
type Tableros interface {
	CrearTablero(ctx context.Context, def domain.Tablero, autor domain.Autor) (domain.Evento, error)
	Publicar(ctx context.Context, ev domain.Evento) (hub.Resultado, error)
	Tablero(id string) (domain.Tablero, uint64, error)
	Tarjeta(tablero, id string) (domain.Tarjeta, error)
	Tarjetas(tablero string) ([]domain.Tarjeta, error)
}

// Servicio agrupa los casos de uso de tableros y tarjetas.
type Servicio struct {
	hub Tableros

	// muNotaCommit hace atómico «¿ya tiene la nota de este commit? → escribirla»:
	// el vigilante (AplicarCommits) y el cierre (ReflejoHub) pueden traer el
	// mismo commit a la vez.
	muNotaCommit sync.Mutex
}

func NuevoServicio(h Tableros) *Servicio { return &Servicio{hub: h} }

// NuevoTablero crea un tablero con las columnas base si no se dan otras.
func (s *Servicio) NuevoTablero(ctx context.Context, id, prefijo, nombre string, personas []string, autor domain.Autor) (domain.Tablero, error) {
	// Una persona vacía (un daemon sin persona) no es nadie: no se guarda.
	validas := make([]string, 0, len(personas))
	for _, p := range personas {
		if p = strings.TrimSpace(p); p != "" {
			validas = append(validas, p)
		}
	}
	def := domain.Tablero{ID: id, Prefijo: strings.ToUpper(prefijo), Nombre: nombre, Columnas: domain.ColumnasBase(), Personas: validas}
	if _, err := s.hub.CrearTablero(ctx, def, autor); err != nil {
		return domain.Tablero{}, err
	}
	return def, nil
}

// NuevaTarjeta son los datos para crear una tarjeta. Spec es el texto pegado
// (se separa en Qué y Hecho cuando); puede ir vacío.
type NuevaTarjeta struct {
	ID          string // opcional: fija el id (PREFIJO-NNN o similar); vacío = lo asigna el hub
	Titulo      string
	Tipo        domain.TipoTarjeta
	Estado      string
	Responsable string
	Prioridad   string
	Etiquetas   []string
	Origen      domain.Origen
	Spec        string
	Motivo      string
	// Padre es la tarjeta madre cuando esta es una subtarea (ver CrearSubtarea).
	Padre string
}

// CrearTarjeta publica tarjeta.creada y devuelve la tarjeta resultante.
func (s *Servicio) CrearTarjeta(ctx context.Context, tablero string, autor domain.Autor, n NuevaTarjeta) (domain.Tarjeta, error) {
	if n.ID != "" {
		if err := domain.ValidarIDTarjeta(n.ID); err != nil {
			return domain.Tarjeta{}, err
		}
	}
	if n.Origen.Tipo == "" {
		n.Origen.Tipo = "manual"
	}
	p := domain.PayloadTarjetaCreada{
		Titulo: strings.TrimSpace(n.Titulo), Tipo: n.Tipo, Estado: n.Estado, Responsable: n.Responsable,
		Prioridad: n.Prioridad, Etiquetas: n.Etiquetas, Origen: n.Origen, Padre: n.Padre,
	}
	if strings.TrimSpace(n.Spec) != "" {
		que, hecho := domain.SepararSpec(n.Spec)
		p.Spec = &domain.SpecEntrada{Que: que, HechoCuando: hecho, Origen: n.Origen, Motivo: n.Motivo}
	}
	r, err := s.publicar(ctx, tablero, domain.EvTarjetaCreada, n.ID, autor, p)
	if err != nil {
		return domain.Tarjeta{}, err
	}
	return s.hub.Tarjeta(tablero, r.Evento.Tarjeta)
}

// ResultadoSpec dice qué pasó al pegar una spec.
type ResultadoSpec struct {
	Version  int
	Cambio   bool // false si el texto pegado es igual a la versión vigente
	Añadidas int
	Quitadas int
}

// PegarSpec crea una versión nueva de la spec si el texto cambió.
// motivo puede ir vacío: queda pendiente y el agente lo pregunta.
func (s *Servicio) PegarSpec(ctx context.Context, tablero, id string, autor domain.Autor, texto string, origen domain.Origen, motivo string) (ResultadoSpec, error) {
	t, err := s.hub.Tarjeta(tablero, id)
	if err != nil {
		return ResultadoSpec{}, err
	}
	que, hecho := domain.SepararSpec(texto)
	casillas := domain.ParsearCasillas(hecho)
	prev, hay := t.SpecVigente()
	if hay && domain.SpecIgual(prev, que, casillas) {
		return ResultadoSpec{Version: prev.Version}, nil
	}
	if origen.Tipo == "" {
		origen = t.Origen
	}
	if _, err := s.publicar(ctx, tablero, domain.EvSpecActualizada, id, autor,
		domain.SpecEntrada{Que: que, HechoCuando: hecho, Origen: origen, Motivo: motivo}); err != nil {
		return ResultadoSpec{}, err
	}
	res := ResultadoSpec{Version: len(t.Spec) + 1, Cambio: true}
	res.Añadidas, res.Quitadas = DiffLineas(textoSpec(prev), textoSpec(domain.SpecVersion{Que: que, HechoCuando: casillas}))
	return res, nil
}

// Motivo fija el motivo de una versión de spec.
func (s *Servicio) Motivo(ctx context.Context, tablero, id string, autor domain.Autor, version int, motivo string) error {
	motivo = strings.TrimSpace(motivo)
	if motivo == "" {
		motivo = domain.MotivoDesconocido
	}
	_, err := s.publicar(ctx, tablero, domain.EvSpecMotivo, id, autor, domain.PayloadMotivo{Version: version, Motivo: motivo})
	return err
}

// Mover cambia la columna. Devuelve los avisos de regla.
func (s *Servicio) Mover(ctx context.Context, tablero, id string, autor domain.Autor, destino string) ([]domain.Aviso, error) {
	t, err := s.hub.Tarjeta(tablero, id)
	if err != nil {
		return nil, err
	}
	r, err := s.publicar(ctx, tablero, domain.EvEstadoCambiado, id, autor, domain.PayloadEstado{De: t.Estado, A: destino})
	return r.Avisos, err
}

// Nota añade una línea a la bitácora.
func (s *Servicio) Nota(ctx context.Context, tablero, id string, autor domain.Autor, texto string) error {
	return s.texto(ctx, tablero, id, autor, domain.EvBitacora, texto)
}

// Problema añade un problema encontrado.
func (s *Servicio) Problema(ctx context.Context, tablero, id string, autor domain.Autor, texto string) error {
	return s.texto(ctx, tablero, id, autor, domain.EvProblema, texto)
}

// Decidir registra una decisión de la tarjeta.
func (s *Servicio) Decidir(ctx context.Context, tablero, id string, autor domain.Autor, d domain.PayloadDecision) error {
	if strings.TrimSpace(d.Que) == "" || strings.TrimSpace(d.PorQue) == "" {
		return fmt.Errorf("una decisión necesita qué y por qué")
	}
	_, err := s.publicar(ctx, tablero, domain.EvDecision, id, autor, d)
	return err
}

// Casilla marca o desmarca una casilla de la spec vigente.
func (s *Servicio) Casilla(ctx context.Context, tablero, id string, autor domain.Autor, indice int, valor bool) error {
	_, err := s.publicar(ctx, tablero, domain.EvCasillaMarcada, id, autor, domain.PayloadCasilla{Indice: indice, Valor: valor})
	return err
}

// Bloquear pone o quita la marca de bloqueada.
func (s *Servicio) Bloquear(ctx context.Context, tablero, id string, autor domain.Autor, valor bool, esperaA []string) error {
	_, err := s.publicar(ctx, tablero, domain.EvMarcaBloqueada, id, autor, domain.PayloadBloqueada{Valor: valor, EsperaA: esperaA})
	return err
}

// Campo cambia un campo editable con un valor serializable a JSON.
func (s *Servicio) Campo(ctx context.Context, tablero, id string, autor domain.Autor, campo string, valor any) error {
	b, err := json.Marshal(valor)
	if err != nil {
		return err
	}
	_, err = s.publicar(ctx, tablero, domain.EvTarjetaCampo, id, autor, domain.PayloadCampo{Campo: campo, Valor: b})
	return err
}

// Tablero devuelve la definición de un tablero (columnas, roles, personas).
func (s *Servicio) Tablero(id string) (domain.Tablero, error) {
	def, _, err := s.hub.Tablero(id)
	return def, err
}

// Tarjeta y Tarjetas son lecturas directas.
func (s *Servicio) Tarjeta(tablero, id string) (domain.Tarjeta, error) {
	return s.hub.Tarjeta(tablero, id)
}
func (s *Servicio) Tarjetas(tablero string) ([]domain.Tarjeta, error) { return s.hub.Tarjetas(tablero) }

func (s *Servicio) texto(ctx context.Context, tablero, id string, autor domain.Autor, tipo domain.TipoEvento, texto string) error {
	texto = strings.TrimSpace(texto)
	if texto == "" {
		return fmt.Errorf("texto vacío")
	}
	// Un secreto del entorno de la shell que el agente copie en la bitácora no
	// queda tal cual en el hub (que se comparte con la Mesa y los peers).
	texto = sensor.TacharConocidos(texto)
	_, err := s.publicar(ctx, tablero, tipo, id, autor, domain.PayloadTexto{Texto: texto})
	return err
}

func (s *Servicio) publicar(ctx context.Context, tablero string, tipo domain.TipoEvento, id string, autor domain.Autor, p any) (hub.Resultado, error) {
	ev, err := domain.NuevoEvento(tablero, tipo, id, autor, p)
	if err != nil {
		return hub.Resultado{}, err
	}
	return s.hub.Publicar(ctx, ev)
}

// textoSpec da una forma textual estable de una versión, para diffs.
func textoSpec(v domain.SpecVersion) string {
	var b strings.Builder
	b.WriteString(v.Que)
	b.WriteString("\n")
	for _, c := range v.HechoCuando {
		b.WriteString("- [ ] ")
		b.WriteString(c.Texto)
		b.WriteString("\n")
	}
	return b.String()
}

// DiffLineas cuenta líneas añadidas y quitadas entre dos textos con LCS por líneas.
// Las specs son cortas (decenas de líneas); O(n·m) es suficiente.
func DiffLineas(a, b string) (añadidas, quitadas int) {
	la, lb := lineas(a), lineas(b)
	n, m := len(la), len(lb)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if la[i] == lb[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	comun := dp[0][0]
	return m - comun, n - comun
}

func lineas(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// RegistrarCierre publica el resultado de un cierre narrativo.
func (s *Servicio) RegistrarCierre(ctx context.Context, tablero, id string, autor domain.Autor, sesion string, ok bool, texto string) error {
	tipo, p := domain.EvCierreHecho, domain.PayloadCierre{SesionID: sesion, Resumen: texto}
	if !ok {
		tipo, p = domain.EvCierreFallido, domain.PayloadCierre{SesionID: sesion, Error: texto}
	}
	_, err := s.publicar(ctx, tablero, tipo, id, autor, p)
	return err
}
