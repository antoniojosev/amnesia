// Package sensor reconoce las señales que una terminal emite sin que nadie las
// pida y las resume en un estado por terminal: lo que dice el agente (OSC 7501),
// el título (OSC 0/2), la campana, las marcas de la shell (OSC 133) y el proceso
// en primer plano.
//
// El sensor solo mira bytes de escape (ESC y BEL): no interpreta el texto ni lo
// copia, y la salida sigue su camino intacta hacia los clientes. Lo único que
// contesta el daemon es la consulta de OSC 7501; el resto de consultas (DA1, DSR,
// colores…) las contesta quien dibuja la terminal (xterm.js), y dos respuestas
// meterían basura en la entrada del agente. Además de esa, el daemon atiende la
// pregunta de OSC 7600 («dame el contexto de esta terminal»): ver pregunta.go.
package sensor

import (
	"strconv"
	"strings"
)

// TipoEvento distingue lo que el parser reconoció.
type TipoEvento int

const (
	// Estado7501 es un informe de estado del agente (OSC 7501;state=…).
	Estado7501 TipoEvento = iota + 1
	// Consulta7501 es la pregunta «¿hay alguien que escuche tu estado?» (OSC 7501;?).
	Consulta7501
	// Consulta7600 es la pregunta de un programa de la terminal: «¿qué contexto de
	// amnesia tiene esta terminal?» (OSC 7600;?). Ver pregunta.go.
	Consulta7600
	// Titulo es un cambio de título (OSC 0 o 2).
	Titulo
	// Campana es un BEL suelto (no el que termina una secuencia OSC).
	Campana
	// MarcaShell es una marca OSC 133 (A, B, C o D).
	MarcaShell
)

// Evento es una señal reconocida en el flujo.
type Evento struct {
	Tipo TipoEvento
	// Texto es el título (Titulo).
	Texto string
	// Campos son los pares clave=valor de un informe 7501 (state, app, kind, msg…).
	Campos map[string]string
	// Marca es A, B, C o D (MarcaShell).
	Marca byte
	// Codigo es el código de salida de una marca D, si lo trae.
	Codigo      int
	TieneCodigo bool
}

// maxPayload es lo más largo que se acepta de una secuencia OSC; una más larga
// se descarta entera (un programa mal portado no debe hacer crecer la memoria).
const maxPayload = 4096

const (
	gSuelo  = iota // fuera de toda secuencia
	gEsc           // tras ESC
	gOSC           // dentro de OSC (ESC ])
	gOSCEsc        // ESC dentro de OSC: ¿terminador «ESC \»?
	gCadena        // DCS, SOS, PM o APC: se ignora hasta ST
	gCadenaEsc
)

// Parser es incremental: recibe el flujo en trozos de cualquier tamaño (una
// secuencia puede partirse entre dos lecturas) y no guarda más que la secuencia
// OSC en curso. No es seguro para uso concurrente.
type Parser struct {
	estado int
	acum   []byte
	exceso bool // la secuencia en curso superó maxPayload
}

// Alimentar recorre p sin modificarlo ni copiarlo y devuelve las señales que
// completó, en orden. Devuelve nil si no hubo ninguna (lo habitual).
func (a *Parser) Alimentar(p []byte) []Evento {
	return a.alimentar(p, nil)
}

// alimentar es Alimentar y, si fines no es nil, anota por cada evento el índice
// de p justo después de la secuencia que lo produjo (las marcas de comando
// necesitan saber en qué byte del flujo ocurrieron).
func (a *Parser) alimentar(p []byte, fines *[]int) []Evento {
	var out []Evento
	nota := func(i int) {
		if fines != nil {
			*fines = append(*fines, i+1)
		}
	}
	for i, c := range p {
		switch a.estado {
		case gSuelo:
			switch c {
			case 0x1b:
				a.estado = gEsc
			case 0x07:
				out = append(out, Evento{Tipo: Campana})
				nota(i)
			}
		case gEsc:
			switch c {
			case ']':
				a.estado, a.acum, a.exceso = gOSC, a.acum[:0], false
			case 'P', 'X', '^', '_':
				a.estado = gCadena
			case 0x1b:
				// ESC ESC: el segundo puede abrir algo
			default:
				a.estado = gSuelo
			}
		case gOSC:
			switch c {
			case 0x07:
				out = a.cerrarOSC(out, i, fines)
			case 0x1b:
				a.estado = gOSCEsc
			default:
				a.guardar(c)
			}
		case gOSCEsc:
			if c == '\\' {
				out = a.cerrarOSC(out, i, fines)
			} else {
				// ESC dentro de un OSC lo cancela; el byte puede abrir otra secuencia.
				a.estado = gSuelo
				if c == ']' {
					a.estado, a.acum, a.exceso = gOSC, a.acum[:0], false
				} else if c == 0x1b {
					a.estado = gEsc
				}
			}
		case gCadena:
			if c == 0x1b {
				a.estado = gCadenaEsc
			}
		case gCadenaEsc:
			if c == '\\' {
				a.estado = gSuelo
			} else {
				a.estado = gCadena
			}
		}
	}
	return out
}

func (a *Parser) guardar(c byte) {
	if a.exceso {
		return
	}
	if len(a.acum) >= maxPayload {
		a.exceso = true
		a.acum = a.acum[:0]
		return
	}
	a.acum = append(a.acum, c)
}

// cerrarOSC interpreta la secuencia completa y vuelve al suelo.
func (a *Parser) cerrarOSC(out []Evento, i int, fines *[]int) []Evento {
	a.estado = gSuelo
	if a.exceso {
		a.exceso = false
		return out
	}
	if ev, ok := interpretar(string(a.acum)); ok {
		out = append(out, ev)
		if fines != nil {
			*fines = append(*fines, i+1)
		}
	}
	return out
}

// interpretar reconoce el contenido de un OSC («Ps;Pt»). Lo que no es de interés
// se ignora sin error.
func interpretar(s string) (Evento, bool) {
	num, resto, _ := strings.Cut(s, ";")
	switch num {
	case "7501":
		if resto == "?" {
			return Evento{Tipo: Consulta7501}, true
		}
		campos := parsearCampos(resto)
		if campos["state"] == "" {
			return Evento{}, false
		}
		return Evento{Tipo: Estado7501, Campos: campos}, true
	case "7600":
		// Solo la pregunta: la respuesta (v=1;ctx=…) pasa por aquí cuando un eco la devuelve
		// y no debe contestarse otra vez.
		if resto == "?" {
			return Evento{Tipo: Consulta7600}, true
		}
		return Evento{}, false
	case "0", "2":
		return Evento{Tipo: Titulo, Texto: resto}, true
	case "133":
		marca, params, _ := strings.Cut(resto, ";")
		if len(marca) != 1 || !strings.Contains("ABCD", marca) {
			return Evento{}, false
		}
		ev := Evento{Tipo: MarcaShell, Marca: marca[0]}
		if marca == "D" && params != "" {
			// «D;0», «D;0;aid=…»: el código es el primer parámetro.
			cod, _, _ := strings.Cut(params, ";")
			if n, err := strconv.Atoi(cod); err == nil {
				ev.Codigo, ev.TieneCodigo = n, true
			}
		}
		return ev, true
	}
	return Evento{}, false
}

// parsearCampos separa «state=idle:app=claude-code:msg=YWJj…» en un mapa. Los
// campos van separados por «:» y cada uno se parte en el primer «=» (el valor
// puede llevar «=» de relleno de base64).
func parsearCampos(s string) map[string]string {
	campos := map[string]string{}
	for _, par := range strings.Split(s, ":") {
		k, v, ok := strings.Cut(par, "=")
		if !ok || k == "" {
			continue
		}
		campos[k] = v
	}
	return campos
}
