package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// Errores de regla. El hub los devuelve al cliente tal cual.
var (
	ErrTarjetaNoExiste = errors.New("la tarjeta no existe")
	ErrTarjetaExiste   = errors.New("la tarjeta ya existe")
	ErrIDTarjeta       = errors.New("id de tarjeta inválido (formato PREFIJO-NNN, p. ej. BE-001)")
	ErrColumnaNoExiste = errors.New("la columna no existe en el tablero")
	ErrMismaColumna    = errors.New("la tarjeta ya está en esa columna")
	ErrRetroceso       = errors.New("un commit solo puede avanzar la tarjeta")
	ErrSaltaRevision   = errors.New("solo una persona puede llevar la tarjeta a hecho; pasa por revisión")
	ErrRevisionPropia  = errors.New("la revisión la acepta otra persona del tablero")
	ErrSoloPersona     = errors.New("esta acción la hace una persona del tablero")
	ErrPersonaNoExiste = errors.New("la persona no pertenece al tablero")
	ErrCampoNoEditable = errors.New("campo no editable")
	// ErrValorCampo: el valor no tiene el tipo del campo (p. ej. un PR como URL en vez de número).
	ErrValorCampo      = errors.New("el valor no tiene el tipo del campo")
	ErrVersionNoExiste = errors.New("la versión de spec no existe")
	ErrCasillaNoExiste = errors.New("la casilla no existe en la spec vigente")
	ErrSinPayload      = errors.New("evento sin payload válido")
	ErrPadreNoExiste   = errors.New("la tarjeta madre no existe en este tablero")
	ErrPadreCiclo      = errors.New("una tarjeta no puede ser madre de sí misma ni de una de sus ancestras")
)

// Aviso no bloquea el evento pero se muestra (p.ej. "hecho con 2 casillas sin marcar").
type Aviso string

// CamposEditables son los que acepta tarjeta.campo. Estado, spec, casillas y
// bloqueo tienen eventos propios porque llevan reglas.
var CamposEditables = map[string]bool{
	"titulo": true, "responsable": true, "prioridad": true, "etiquetas": true,
	"tipo": true, "repos": true, "despliegue": true, "spec_refs": true, "relacionadas": true,
	"depende_de": true, "bloquea": true, "decisiones_dec": true, "origen": true, "modelo": true,
	"sin_contexto": true,
}

// Validar decide si un evento de tarjeta es aceptable dado el tablero y la tarjeta actual
// (nil si no existe). Es pura: no muta nada.
func Validar(tab Tablero, t *Tarjeta, ev Evento) ([]Aviso, error) {
	if ev.Tipo == EvTarjetaCreada {
		if t != nil {
			return nil, ErrTarjetaExiste
		}
		var p PayloadTarjetaCreada
		if err := ev.Decodificar(&p); err != nil {
			return nil, ErrSinPayload
		}
		if p.Titulo == "" {
			return nil, fmt.Errorf("tarjeta sin título")
		}
		if p.Estado != "" && tab.Indice(p.Estado) < 0 {
			return nil, ErrColumnaNoExiste
		}
		if p.Responsable != "" && !tab.EsPersona(p.Responsable) {
			return nil, ErrPersonaNoExiste
		}
		if p.Padre != "" {
			if err := ValidarIDTarjeta(p.Padre); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	if t == nil {
		return nil, ErrTarjetaNoExiste
	}

	switch ev.Tipo {
	case EvEstadoCambiado:
		var p PayloadEstado
		if err := ev.Decodificar(&p); err != nil {
			return nil, ErrSinPayload
		}
		return validarEstado(tab, t, ev.Autor, p.A)

	case EvTarjetaGrupo:
		var p PayloadGrupo
		if err := ev.Decodificar(&p); err != nil {
			return nil, ErrSinPayload
		}
		return nil, ValidarGrupo(p)

	case EvTarjetaPadre:
		var p PayloadPadre
		if err := ev.Decodificar(&p); err != nil {
			return nil, ErrSinPayload
		}
		if p.Padre == t.ID {
			return nil, ErrPadreCiclo
		}
		if p.Padre != "" {
			return nil, ValidarIDTarjeta(p.Padre)
		}
		return nil, nil

	case EvTarjetaCampo:
		var p PayloadCampo
		if err := ev.Decodificar(&p); err != nil {
			return nil, ErrSinPayload
		}
		if !CamposEditables[p.Campo] {
			return nil, fmt.Errorf("%w: %s", ErrCampoNoEditable, p.Campo)
		}
		// El valor tiene que encajar en el tipo del campo: un evento que no se puede
		// proyectar no entra al log (se quedaría ahí para siempre).
		if err := aplicarCampo(&Tarjeta{}, p); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrValorCampo, err)
		}
		if p.Campo == "responsable" {
			var r string
			if err := json.Unmarshal(p.Valor, &r); err != nil {
				return nil, ErrSinPayload
			}
			if r != "" && !tab.EsPersona(r) {
				return nil, ErrPersonaNoExiste
			}
		}
		if p.Campo == "modelo" {
			var m string
			if err := json.Unmarshal(p.Valor, &m); err != nil {
				return nil, ErrSinPayload
			}
			if m != "" && !ModeloValido(m) {
				return nil, fmt.Errorf("%w: modelo %q no válido", ErrSinPayload, m)
			}
		}
		return nil, nil

	case EvSpecMotivo:
		var p PayloadMotivo
		if err := ev.Decodificar(&p); err != nil {
			return nil, ErrSinPayload
		}
		if p.Version < 1 || p.Version > len(t.Spec) {
			return nil, ErrVersionNoExiste
		}
		return nil, nil

	case EvCasillaMarcada:
		var p PayloadCasilla
		if err := ev.Decodificar(&p); err != nil {
			return nil, ErrSinPayload
		}
		s, ok := t.SpecVigente()
		if !ok || p.Indice < 0 || p.Indice >= len(s.HechoCuando) {
			return nil, ErrCasillaNoExiste
		}
		return nil, nil
	}
	return nil, nil
}

// validarEstado aplica las reglas decididas:
//   - un commit solo avanza (según el orden de columnas);
//   - solo una persona lleva una tarjeta a la columna de rol hecho cuando el tablero tiene revisión;
//   - de revisión a hecho lo hace otra persona distinta del responsable, salvo tablero de una persona;
//   - sacar una tarjeta de descartada lo hace una persona;
//   - hecho con casillas sin marcar avisa, no bloquea.
//
// PROVISIONAL: la sesión de diseño de columnas por tablero puede cambiar quién avanza qué.
func validarEstado(tab Tablero, t *Tarjeta, autor Autor, destino string) ([]Aviso, error) {
	dst, ok := tab.Columna(destino)
	if !ok {
		return nil, ErrColumnaNoExiste
	}
	if destino == t.Estado {
		return nil, ErrMismaColumna
	}
	org, _ := tab.Columna(t.Estado)

	if autor.Tipo == AutorCommit && tab.Indice(destino) <= tab.Indice(t.Estado) {
		return nil, ErrRetroceso
	}
	if org.Rol.Es(RolDescartada) && !autor.EsPersona() {
		return nil, ErrSoloPersona
	}
	if dst.Rol.Es(RolHecho) {
		_, hayRevision := tab.ConRol(RolRevision)
		if hayRevision && !autor.EsPersona() {
			return nil, ErrSaltaRevision
		}
		if org.Rol.Es(RolRevision) && len(tab.Personas) > 1 {
			if !autor.EsPersona() {
				return nil, ErrSoloPersona
			}
			if t.Responsable != "" && autor.ID == t.Responsable {
				return nil, ErrRevisionPropia
			}
		}
	}

	var avisos []Aviso
	if dst.Rol.Es(RolHecho) {
		if n := t.CasillasPendientes(); n > 0 {
			avisos = append(avisos, Aviso(fmt.Sprintf("pasa a %s con %d casilla(s) sin marcar", dst.Nombre, n)))
		}
	}
	return avisos, nil
}

var reIDTarjeta = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]+$`)

// ValidarIDTarjeta comprueba el formato de un id de tarjeta fijado a mano.
func ValidarIDTarjeta(id string) error {
	if !reIDTarjeta.MatchString(id) {
		return fmt.Errorf("%w: %q", ErrIDTarjeta, id)
	}
	return nil
}

// PadreDeEvento devuelve la madre que fija un evento (tarjeta.creada con padre o
// tarjeta.padre). ok es false si el evento no toca la madre; padre vacío con ok
// verdadero es «sin madre».
func PadreDeEvento(ev Evento) (padre string, ok bool) {
	switch ev.Tipo {
	case EvTarjetaCreada:
		var p PayloadTarjetaCreada
		if ev.Decodificar(&p) != nil {
			return "", false
		}
		return p.Padre, true
	case EvTarjetaPadre:
		var p PayloadPadre
		if ev.Decodificar(&p) != nil {
			return "", false
		}
		return p.Padre, true
	}
	return "", false
}

// ValidarPadre comprueba que id puede tener a padre por madre: la madre existe en
// el mismo tablero (buscar solo mira las tarjetas de ese tablero) y la cadena de
// madres de padre no vuelve a id (sin ciclos). Es pura: no muta nada. Padre
// vacío siempre vale.
func ValidarPadre(buscar func(id string) *Tarjeta, id, padre string) error {
	if padre == "" {
		return nil
	}
	if padre == id {
		return ErrPadreCiclo
	}
	visto := map[string]bool{}
	for actual := padre; actual != ""; {
		t := buscar(actual)
		if t == nil {
			if actual == padre {
				return fmt.Errorf("%w: %s", ErrPadreNoExiste, padre)
			}
			return nil // una ancestra que ya no está corta la cadena: no hay ciclo posible por ahí
		}
		if t.ID == id || visto[t.ID] {
			return ErrPadreCiclo
		}
		visto[t.ID] = true
		actual = t.Padre
	}
	return nil
}
