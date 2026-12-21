package logs

// Anillo guarda las últimas líneas con tope de cantidad y de bytes: al llenarse
// descarta las más viejas. No es seguro para uso concurrente: lo protege quien
// lo tiene (la Coleccion).
type Anillo struct {
	maxLineas int
	maxBytes  int
	buf       []Linea
	ini, n    int
	bytes     int
	sig       uint64 // Seq de la próxima línea
}

// NuevoAnillo crea un anillo (≤0 = valores por defecto: 5000 líneas y 8 MB).
func NuevoAnillo(maxLineas, maxBytes int) *Anillo {
	if maxLineas <= 0 {
		maxLineas = 5000
	}
	if maxBytes <= 0 {
		maxBytes = 8 << 20
	}
	return &Anillo{maxLineas: maxLineas, maxBytes: maxBytes, buf: make([]Linea, maxLineas), sig: 1}
}

func pesoDe(l Linea) int { return len(l.Texto) + len(l.Miembro) + 48 }

// Poner agrega la línea, le asigna Seq y la devuelve.
func (a *Anillo) Poner(l Linea) Linea {
	l.Seq = a.sig
	a.sig++
	for a.n > 0 && (a.n == a.maxLineas || a.bytes+pesoDe(l) > a.maxBytes) {
		a.bytes -= pesoDe(a.buf[a.ini])
		a.buf[a.ini] = Linea{}
		a.ini = (a.ini + 1) % a.maxLineas
		a.n--
	}
	a.buf[(a.ini+a.n)%a.maxLineas] = l
	a.n++
	a.bytes += pesoDe(l)
	return l
}

// Len es cuántas líneas hay.
func (a *Anillo) Len() int { return a.n }

// Ultimo es el Seq de la última línea puesta (0 si nunca hubo).
func (a *Anillo) Ultimo() uint64 { return a.sig - 1 }

// Primero es el Seq de la línea más vieja que queda (0 si el anillo está vacío).
func (a *Anillo) Primero() uint64 {
	if a.n == 0 {
		return 0
	}
	return a.en(0).Seq
}

func (a *Anillo) en(i int) Linea { return a.buf[(a.ini+i)%a.maxLineas] }

// Cola devuelve las últimas n líneas que pasan el filtro, de la más vieja a la más nueva.
func (a *Anillo) Cola(f Filtro, n int) []Linea {
	if n <= 0 {
		return nil
	}
	var rev []Linea
	for i := a.n - 1; i >= 0 && len(rev) < n; i-- {
		if l := a.en(i); f.Coincide(l) {
			rev = append(rev, l)
		}
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// Despues devuelve hasta n líneas con Seq mayor que seq que pasan el filtro, en orden.
func (a *Anillo) Despues(seq uint64, f Filtro, n int) []Linea {
	var out []Linea
	if a.n == 0 || seq >= a.Ultimo() {
		return out // nada posterior (también con un seq enorme, que no debe desbordar el índice)
	}
	// Los Seq son consecutivos dentro del anillo: se salta directo a la primera candidata.
	i := 0
	if primera := a.en(0).Seq; seq >= primera {
		i = int(seq - primera + 1)
	}
	for ; i < a.n && len(out) < n; i++ {
		if l := a.en(i); f.Coincide(l) {
			out = append(out, l)
		}
	}
	return out
}

// Todas devuelve una copia de todas las líneas, en orden.
func (a *Anillo) Todas() []Linea {
	out := make([]Linea, 0, a.n)
	for i := 0; i < a.n; i++ {
		out = append(out, a.en(i))
	}
	return out
}
