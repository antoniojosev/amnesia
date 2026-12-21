package ejecutar

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/process"

	"github.com/antoniojosev/amnesia/internal/workspace"
)

// miembroProc es un proceso del árbol de una unidad.
type miembroProc struct {
	pid    int
	inicio int64
}

// arbol lista los procesos vivos (no zombis) de una unidad: los descendientes de
// las raíces y, si pgid > 1, todo lo que esté en ese grupo de procesos. Un
// descendiente que cambió de grupo (setsid) sigue encontrándose por parentesco.
func arbol(pgid int, raices []int) []miembroProc {
	ps, err := process.Processes()
	if err != nil {
		return nil
	}
	hijos := map[int][]int{}
	porPID := map[int]*process.Process{}
	for _, p := range ps {
		pp, err := p.Ppid()
		if err != nil {
			continue
		}
		hijos[int(pp)] = append(hijos[int(pp)], int(p.Pid))
		porPID[int(p.Pid)] = p
	}
	visto := map[int]bool{}
	var pila []int
	for _, r := range raices {
		if _, ok := porPID[r]; ok && !visto[r] {
			visto[r] = true
			pila = append(pila, r)
		}
	}
	if pgid > 1 {
		for pid := range porPID {
			if !visto[pid] && grupoDe(pid) == pgid {
				visto[pid] = true
				pila = append(pila, pid)
			}
		}
	}
	for len(pila) > 0 {
		pid := pila[len(pila)-1]
		pila = pila[:len(pila)-1]
		for _, h := range hijos[pid] {
			if !visto[h] {
				visto[h] = true
				pila = append(pila, h)
			}
		}
	}
	var out []miembroProc
	for pid := range visto {
		p := porPID[pid]
		if esZombi(p) {
			continue
		}
		ct, _ := inicioDe(p)
		out = append(out, miembroProc{pid: pid, inicio: ct})
	}
	return out
}

// barridosMarcados cuenta los recorridos completos de /proc de marcados (lo
// observan los tests, que fijan que Estado y la espera de Parar no barren en
// cada consulta ni en cada vuelta de 40 ms).
var barridosMarcados atomic.Int64

// intervaloBarridoEspera es cada cuánto, como mucho, esperarVacio vuelve a leer
// el entorno de todos los procesos mientras sigue habiendo miembros.
const intervaloBarridoEspera = 250 * time.Millisecond

// marcaUnidad es la variable que Arrancar pone en el entorno de cada unidad.
func marcaUnidad(id string) string { return "AMNESIA_UNIT=" + id }

// marcaUnidadAntigua es la marca con el nombre en español: una unidad arrancada
// por un daemon anterior se sigue reconociendo una versión más.
func marcaUnidadAntigua(id string) string { return "AMNESIA_UNIDAD=" + id }

// marcados lista los procesos vivos que pertenecen a la unidad por su marca
// AMNESIA_UNIT y por haber nacido después que ella. Sirve cuando la raíz ya
// no está para anclar el grupo: filtrar solo por «el grupo lleva el PID de la
// raíz» sería inseguro, porque un grupo vacío libera ese PID y otro programa
// puede reutilizarlo. Fuera de Linux, donde gopsutil no lee el entorno, se cae
// al grupo (con el mismo filtro de hora).
func marcados(r registro) []int {
	if r.deOtroArranque() {
		return nil
	}
	barridosMarcados.Add(1)
	ps, err := process.Processes()
	if err != nil {
		return nil
	}
	marca, antigua := marcaUnidad(r.ID), marcaUnidadAntigua(r.ID)
	var pids []int
	for _, p := range ps {
		ct, err := inicioDe(p)
		if err != nil || ct < r.Inicio-toleranciaInicio {
			continue
		}
		env, err := p.Environ()
		if err == nil {
			if !slices.Contains(env, marca) && !slices.Contains(env, antigua) {
				continue
			}
		} else if runtime.GOOS == "linux" || grupoDe(int(p.Pid)) != r.PID {
			continue // ilegible (de otro usuario o terminó): no es nuestro
		}
		pids = append(pids, int(p.Pid))
	}
	return pids
}

// miembrosSinRaiz lista lo que queda de una unidad cuya raíz ya no está: los
// marcados y todos sus descendientes.
func miembrosSinRaiz(r registro) []miembroProc {
	raices := marcados(r)
	if len(raices) == 0 {
		return nil
	}
	return arbol(0, raices)
}

// Parar apaga el árbol completo de la unidad: SIGTERM al grupo y a cada
// descendiente, espera la gracia y remata con SIGKILL lo que quede. No devuelve
// hasta que no queda nadie del árbol (o falla diciendo quién resistió). Sirve
// también cuando la raíz ya salió pero aún quedan procesos suyos, haya sido
// lanzada por este daemon o readoptada.
//
// Un PID readoptado que ya no es el de la unidad no se toca: podría ser otro
// programa que reutilizó el PID.
func (e *Ejecutor) Parar(ctx context.Context, id string) error {
	u, err := e.unidad(id)
	if err != nil {
		return err
	}
	u.mu.Lock()
	r := u.reg
	u.mu.Unlock()

	if !r.Terminado && r.deOtroArranque() {
		// Registro de otro arranque del sistema: sus PID no son de nadie conocido
		// y señalarlos mataría a un programa ajeno.
		e.terminar(u)
		return nil
	}
	if !r.Terminado {
		if err := e.apagarArbol(ctx, r, e.raizViva(u, r)); err != nil {
			return err
		}
		if r.Scope != "" {
			// Atrapa a quien se escapó del árbol. En una unidad ya terminada no
			// hay nada que detener: se evita lanzar un systemctl inútil.
			detenerScope(ctx, r.Scope)
		}
	}

	if u.hijo != nil {
		select {
		case <-u.hecho:
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	e.terminar(u)
	return nil
}

func (e *Ejecutor) apagarArbol(ctx context.Context, r registro, raizViva bool) error {
	pgid := r.PID // lanzado con Setsid: el grupo lleva el PID de la raíz
	conocidos := map[int]int64{}
	// La raíz solo cuenta mientras siga siendo el mismo proceso: tras el SIGTERM
	// el daemon (o init) la recoge y su PID queda libre para otro programa, que
	// no debe recibir el SIGKILL de la segunda barrida.
	raizAun := func() bool { return raizViva && procesoVivo(r.PID, r.Inicio) }
	raices := func() []int { return raicesDe(r, raizAun(), conocidos) }
	// Con la raíz viva ella ancla el grupo (su PID no se reasigna mientras sea
	// pgid). Sin ella, el grupo no es de fiar. En ambos casos se suma lo marcado
	// con AMNESIA_UNIT: un doble fork con setsid sale de la sesión y del grupo
	// y lo reparenta init, así que ni el grupo ni el parentesco lo encuentran.
	listarCon := func(marc func() []int) []miembroProc {
		g := 0
		if raizAun() {
			g = pgid
		}
		return arbol(g, append(raices(), marc()...))
	}
	listar := func() []miembroProc { return listarCon(func() []int { return marcados(r) }) }
	// Mientras se espera, lo marcado se relee como mucho cada
	// intervaloBarridoEspera: el parentesco y los conocidos ya cubren lo que
	// sigue vivo y cada vuelta de 40 ms no recorre el entorno de todo el sistema.
	// Las señales (barrer) y la comprobación de «ya no queda nadie» usan siempre
	// el barrido fresco, de modo que un escapado nunca se da por ausente.
	var cacheMarcados []int
	var cacheT time.Time
	listarEspera := func() []miembroProc {
		ms := listarCon(func() []int {
			if cacheT.IsZero() || time.Since(cacheT) >= intervaloBarridoEspera {
				cacheMarcados, cacheT = marcados(r), time.Now()
			}
			return cacheMarcados
		})
		if len(ms) == 0 {
			return listar()
		}
		return ms
	}
	barrer := func(sig syscall.Signal) []miembroProc {
		grupoNuestro := raizAun()
		ms := listar()
		for _, m := range ms {
			conocidos[m.pid] = m.inicio
			if grupoDe(m.pid) == pgid {
				grupoNuestro = true
			}
		}
		if grupoNuestro {
			senalarGrupo(pgid, sig)
		}
		for _, m := range ms {
			senalar(m.pid, sig)
		}
		return ms
	}

	if len(barrer(syscall.SIGTERM)) == 0 {
		return nil
	}
	if esperarVacio(ctx, listarEspera, e.cfg.Gracia) {
		return ctx.Err()
	}
	barrer(syscall.SIGKILL)
	if esperarVacio(ctx, listarEspera, 3*time.Second) {
		return ctx.Err()
	}
	if resto := listar(); len(resto) > 0 {
		return fmt.Errorf("ejecutar: %d proceso(s) no se detuvieron (pid %d…)", len(resto), resto[0].pid)
	}
	return nil
}

// raicesDe junta la raíz (solo si sigue viva y es la misma) y los procesos ya
// vistos que siguen siendo los mismos: así los nietos huérfanos (reparentados al
// morir su padre) se siguen contando.
func raicesDe(r registro, raizViva bool, conocidos map[int]int64) []int {
	var rs []int
	if raizViva && procesoVivo(r.PID, r.Inicio) {
		rs = append(rs, r.PID)
	}
	for pid, ini := range conocidos {
		if pid != r.PID && procesoVivo(pid, ini) {
			rs = append(rs, pid)
		}
	}
	return rs
}

// esperarVacio espera hasta que no quede nadie del árbol. Devuelve true si se
// canceló el contexto.
func esperarVacio(ctx context.Context, listar func() []miembroProc, tope time.Duration) bool {
	fin := time.Now().Add(tope)
	for {
		if len(listar()) == 0 {
			return false
		}
		if time.Now().After(fin) {
			return false
		}
		select {
		case <-ctx.Done():
			return true
		case <-time.After(40 * time.Millisecond):
		}
	}
}

// detenerScope pide a systemd que detenga la unidad: mata lo que haya en su
// cgroup aunque haya salido del árbol de procesos. Es de mejor esfuerzo.
func detenerScope(ctx context.Context, unidad string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "systemctl", "--user", "stop", unidad)
	cmd.Env = conSesion(workspace.EntornoMinimo(nil))
	_ = cmd.Run()
}
