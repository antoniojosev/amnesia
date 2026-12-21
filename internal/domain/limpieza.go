package domain

import "time"

// DiasDestruirPorDefecto son los días que un entorno apagado de una tarjeta
// terminada espera antes de que amnesia lo destruya (decisión E8).
const DiasDestruirPorDefecto = 7

// NuncaDestruir, como valor de DestruirDias, desactiva la destrucción por
// tiempo: el entorno se apaga al terminar la tarjeta y no se borra solo.
const NuncaDestruir = -1

// AccionLimpieza es lo que el ciclo de vida dispone para el entorno de una
// tarjeta en un barrido.
type AccionLimpieza string

const (
	LimpiezaNada     AccionLimpieza = ""
	LimpiezaApagar   AccionLimpieza = "apagar"
	LimpiezaDestruir AccionLimpieza = "destruir"
)

// EntradaLimpieza es lo que hace falta saber de una tarjeta para decidir.
type EntradaLimpieza struct {
	// Rol es el rol de la columna en que está la tarjeta (done, discarded…).
	Rol RolColumna
	// Entorno es el que la tarjeta registra.
	Entorno Entorno
	// EstadoDesde es cuándo entró en su columna actual.
	EstadoDesde time.Time
	// Archivada dice que la persona archivó la tarjeta: su entorno se destruye
	// sin esperar.
	Archivada bool
	Ahora     time.Time
	// DestruirDias son los días de espera antes de destruir (0 = el defecto,
	// DiasDestruirPorDefecto; NuncaDestruir = no destruir por tiempo).
	DestruirDias int
}

// TarjetaTerminada dice si el rol de columna es el de una tarjeta que ya no se
// trabaja: hecha o descartada.
func TarjetaTerminada(rol RolColumna) bool { return rol.Es(RolHecho) || rol.Es(RolDescartada) }

// DecidirLimpieza aplica el ciclo de vida del entorno (E8):
//
//   - una tarjeta archivada: destruir su entorno, esté como esté, siempre que
//     amnesia tenga algo suyo que borrar (lo que solo se observa no es suyo);
//   - una tarjeta hecha o descartada con el entorno en marcha: apagarlo;
//   - una tarjeta hecha o descartada con el entorno apagado desde hace
//     DestruirDias o más: destruirlo. Los días cuentan desde lo último entre
//     apagarlo y llegar a la columna, para que una tarjeta que acaba de
//     terminarse conserve sus datos el plazo entero;
//   - el resto: nada. En particular un entorno apagado a mano en una tarjeta
//     que sigue en curso nunca se destruye por tiempo: sus datos pueden hacer
//     falta.
//
// Es una función pura: no toca nada, solo dice qué toca.
func DecidirLimpieza(e EntradaLimpieza) AccionLimpieza {
	st := e.Entorno.Estado
	if e.Archivada {
		if st == "" || st == EntornoVacio || st == EntornoObservado {
			return LimpiezaNada
		}
		return LimpiezaDestruir
	}
	if !TarjetaTerminada(e.Rol) {
		return LimpiezaNada
	}
	if EstadoEnMarcha(st) {
		return LimpiezaApagar
	}
	if st != EntornoApagado && st != EntornoNoDisponible {
		return LimpiezaNada
	}
	dias := e.DestruirDias
	if dias == 0 {
		dias = DiasDestruirPorDefecto
	}
	if dias < 0 {
		return LimpiezaNada
	}
	desde := e.Entorno.ApagadoEn
	if e.EstadoDesde.After(desde) {
		desde = e.EstadoDesde
	}
	if desde.IsZero() {
		// Sin fecha no se puede saber cuánto lleva apagado: no se destruye a ciegas.
		return LimpiezaNada
	}
	if e.Ahora.Sub(desde) >= time.Duration(dias)*24*time.Hour {
		return LimpiezaDestruir
	}
	return LimpiezaNada
}
