package pty

import (
	"time"

	"github.com/antoniojosev/amnesia/internal/salida"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

// maxComandos es cuántos comandos recuerda cada terminal. Cada uno solo guarda
// dos cursores sobre el anillo: lo caro (los bytes) vive en el anillo y se va con él.
const maxComandos = 64

// Comando es un comando de la terminal, de su inicio a su fin, localizado en el
// flujo del anillo con cursores (desplazamientos desde que arrancó la terminal).
// Lo marca el sensor: OSC 133 si la shell lo emite, o el cambio del proceso en
// primer plano si no (entonces el inicio y el fin son aproximados y un comando de
// menos de un segundo puede no verse).
type Comando struct {
	// N es el número de orden dentro de la terminal, desde 1.
	N int
	// Linea es lo que se ejecutó, lo mejor que se sabe: lo que la persona tecleó
	// (marcas 133 B a C), la línea de comando del proceso (/proc, solo Linux) o su
	// nombre. Puede llevar secretos: quien la expone la tacha.
	Linea string
	// Inicio y Fin son los cursores del flujo; Fin vale 0 mientras EnCurso.
	Inicio, Fin uint64
	EnCurso     bool
	// Codigo es el código de salida, solo si la shell lo marcó (OSC 133 D).
	Codigo *int
	// Desde y Hasta son las horas de inicio y fin (Hasta es cero mientras EnCurso).
	Desde, Hasta time.Time
	// FinAproximado: el fin lo dedujo el sondeo del primer plano, no una marca; la
	// última línea del flujo puede ser ya el prompt de la shell.
	FinAproximado bool

	prio int // de dónde salió Linea: 0 nombre, 1 /proc, 2 lo tecleado
}

const (
	prioNombre = iota
	prioProc
	prioTecleado
)

// alTransicion lleva el estado de los comandos. Lo llama el sensor sin su candado:
// desde la goroutine de lectura (las marcas traen Pos, el punto del trozo que se
// acaba de leer, que ya está en el anillo: el cursor es baseTrozo+Pos) o desde la
// del sondeo (Pos -1: «ahora» es el total).
func (t *Terminal) alTransicion(tr sensor.Transicion) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ahora := time.Now()
	off := t.anillo.total
	if tr.Pos >= 0 {
		off = t.baseTrozo + uint64(tr.Pos)
	}
	switch tr.Tipo {
	case sensor.TransEntrada:
		t.entrada, t.hayEntrada = off, true
	case sensor.TransInicio:
		t.cerrarAbierto(off, nil, ahora, tr.Pos < 0)
		c := &Comando{Linea: tr.Nombre, EnCurso: true, Desde: ahora, Inicio: off}
		switch {
		case tr.Pos >= 0 && t.hayEntrada && t.entrada <= off:
			// La shell marcó el inicio: la línea es lo que se escribió entre el prompt y el Enter.
			if b, _ := t.anillo.rango(t.entrada, off); len(b) > 0 {
				if l := salida.LineaTecleada(b); l != "" {
					c.Linea, c.prio = l, prioTecleado
				}
			}
		case tr.Pos < 0:
			// Lo detectó el sondeo, con retraso: el comando empezó tras el último sondeo
			// en que la shell tenía la terminal.
			c.Inicio = min(t.totalLibre, off)
		}
		t.hayEntrada = false
		t.anotar(c)
	case sensor.TransFin:
		if t.abierto != nil {
			t.cerrarAbierto(off, tr.Codigo, ahora, tr.Pos < 0)
			return
		}
		// Un fin sin inicio. Si el sondeo acaba de cerrar un comando sin código y la
		// shell lo trae ahora, es el mismo: se completa. Si no, la shell no marcó el inicio
		// (D sin C): el comando va desde que se terminó el prompt.
		if n := len(t.comandos); n > 0 {
			u := t.comandos[n-1]
			if u.FinAproximado && u.Codigo == nil && tr.Codigo != nil && tr.Pos >= 0 && ahora.Sub(u.Hasta) < 5*time.Second {
				c := *tr.Codigo
				u.Codigo, u.Fin, u.FinAproximado = &c, off, false
				return
			}
		}
		if tr.Pos >= 0 && t.hayEntrada && t.entrada <= off {
			c := &Comando{Desde: ahora, Inicio: t.entrada, EnCurso: true}
			t.anotar(c)
			t.cerrarAbierto(off, tr.Codigo, ahora, false)
		}
		// El fin del sondeo puede llegar después de un prompt nuevo (B) que entregó
		// el lector: no borra esa entrada.
		if tr.Pos >= 0 {
			t.hayEntrada = false
		}
	}
}

// anotar da el número al comando y lo deja como el abierto. Requiere t.mu.
func (t *Terminal) anotar(c *Comando) {
	t.nComandos++
	c.N = t.nComandos
	t.comandos = append(t.comandos, c)
	if len(t.comandos) > maxComandos {
		t.comandos = t.comandos[len(t.comandos)-maxComandos:]
	}
	t.abierto = c
}

// cerrarAbierto da por terminado el comando abierto, si lo hay. Requiere t.mu.
func (t *Terminal) cerrarAbierto(off uint64, codigo *int, ahora time.Time, aprox bool) {
	c := t.abierto
	if c == nil {
		return
	}
	c.EnCurso, c.Fin, c.Hasta, c.FinAproximado = false, max(off, c.Inicio), ahora, aprox
	if codigo != nil {
		v := *codigo
		c.Codigo = &v
	}
	t.abierto = nil
}

// nombrarAbierto mejora el nombre del comando en curso con la línea de comando
// del proceso, si no se sabía algo mejor.
func (t *Terminal) nombrarAbierto(linea string) {
	if linea == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if c := t.abierto; c != nil && c.prio < prioProc {
		c.Linea, c.prio = linea, prioProc
	}
}

// Comandos devuelve los últimos comandos de la terminal, del más antiguo al más
// reciente (copias: el llamador puede quedárselas).
func (t *Terminal) Comandos() []Comando {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Comando, len(t.comandos))
	for i, c := range t.comandos {
		out[i] = *c
		if c.Codigo != nil {
			v := *c.Codigo
			out[i].Codigo = &v
		}
	}
	return out
}

// SalidaDe devuelve los bytes que escribió el comando (con sus escapes: quien los
// quiera como texto los pasa por salida.Pantalla). truncada es true si el
// principio ya se salió del anillo.
func (t *Terminal) SalidaDe(c Comando) (b []byte, truncada bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fin := c.Fin
	if c.EnCurso {
		fin = t.anillo.total
	}
	return t.anillo.rango(c.Inicio, fin)
}

// Reciente devuelve lo último que escribió la terminal (el contenido del anillo,
// con sus escapes) y si ya dio la vuelta (empieza a mitad de algo).
func (t *Terminal) Reciente() (b []byte, dioLaVuelta bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.anillo.rango(0, t.anillo.total)
}

// Tam devuelve el tamaño actual de la terminal.
func (t *Terminal) Tam() (cols, rows uint16) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cols, t.rows
}
