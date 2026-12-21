// Package pmfake es un daemon de pm falso, por HTTP, que habla la API v1 tal
// como la documenta pm/docs/api/openapi.yaml (0.2.1): version, run, stop, logs,
// ps, leases, routes y owners, con las mismas reglas de validación y los mismos
// códigos de estado que el real (400 para casi todo, 404 solo en el borrado de
// una ruta, 409 en una ruta que ya apunta a otro puerto).
//
// Sirve para probar el adaptador sin pm ni systemd: ningún proceso se lanza de
// verdad. Se usa desde los tests del adaptador, del selector de procesos y de
// quien necesite un pm que responda. No es parte del binario.
package pmfake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/pm/client"
)

var (
	nombreRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	envRe    = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	hostRe   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*\.localhost$`)
)

const maxNombre = 64

// Opciones cambia lo que el falso ofrece, para probar la degradación.
type Opciones struct {
	// Version es la versión de pm que dice ser (por defecto 0.2.1).
	Version string
	// SinPS y SinRutas hacen que /api/v1/ps o /api/v1/routes respondan 404,
	// como un daemon anterior a 0.2.1.
	SinPS, SinRutas bool
}

type run struct {
	spec   client.RunSpec
	owner  string
	pid    int
	estado string // up | down | failed
	falla  string
}

// Servidor es el pm falso. Su valor útil sale de Nuevo.
type Servidor struct {
	*httptest.Server
	opts Opciones

	mu       sync.Mutex
	runs     map[string]*run // clave en minúsculas
	arriendo []client.Lease
	rutas    map[string]client.Route
	ocupados map[int]bool
	externos []client.Row
	buffers  map[string]*strings.Builder
	seq      int
	pids     int
}

// Nuevo arranca el falso y lo cierra al terminar el test.
func Nuevo(t testing.TB, o ...Opciones) *Servidor {
	t.Helper()
	s := &Servidor{
		runs: map[string]*run{}, rutas: map[string]client.Route{}, ocupados: map[int]bool{},
		buffers: map[string]*strings.Builder{}, pids: 40000,
	}
	if len(o) > 0 {
		s.opts = o[0]
	}
	if s.opts.Version == "" {
		s.opts.Version = "0.2.1"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/version", s.version)
	mux.HandleFunc("POST /api/v1/run", s.run)
	mux.HandleFunc("POST /api/v1/projects/{name}/stop", s.stop)
	mux.HandleFunc("GET /api/v1/projects/{name}/logs", s.logs)
	mux.HandleFunc("GET /api/v1/ps", s.ps)
	mux.HandleFunc("GET /api/v1/leases", s.listarArriendos)
	mux.HandleFunc("POST /api/v1/leases", s.crearArriendo)
	mux.HandleFunc("DELETE /api/v1/leases/{id}", s.soltarArriendo)
	mux.HandleFunc("GET /api/v1/routes", s.listarRutas)
	mux.HandleFunc("POST /api/v1/routes", s.crearRuta)
	mux.HandleFunc("DELETE /api/v1/routes/{host}", s.borrarRuta)
	mux.HandleFunc("POST /api/v1/owners/{owner}/stop", s.pararDueño)
	mux.HandleFunc("DELETE /api/v1/owners/{owner}", s.borrarDueño)
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Server.Close)
	return s
}

// Cliente devuelve un cliente oficial de pm apuntando al falso.
func (s *Servidor) Cliente() *client.Client { return client.New(s.URL) }

// --- control desde el test -------------------------------------------------

// Ocupar marca un puerto como tomado por un proceso ajeno (con listener).
func (s *Servidor) Ocupar(puerto int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ocupados[puerto] = true
}

// AgregarFila añade una fila a /ps: un proceso que pm ve y nadie reclamó.
func (s *Servidor) AgregarFila(r client.Row) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.externos = append(s.externos, r)
}

// Morir marca un run como terminado (down) o fallido (failed, con motivo). pm
// lo conserva en /ps hasta que se pare.
func (s *Servidor) Morir(nombre, falla string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.runs[strings.ToLower(nombre)]; ok {
		r.estado, r.falla = "down", ""
		if falla != "" {
			r.estado, r.falla = "failed", falla
		}
	}
}

// Escribir añade texto al log del run; si el run tiene un log en disco, también allí.
func (s *Servidor) Escribir(nombre, texto string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.buffers[strings.ToLower(nombre)]
	if b == nil {
		b = &strings.Builder{}
		s.buffers[strings.ToLower(nombre)] = b
	}
	b.WriteString(texto)
	if r, ok := s.runs[strings.ToLower(nombre)]; ok && r.spec.Log != "" {
		f, err := os.OpenFile(r.spec.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = f.WriteString(texto)
			f.Close()
		}
	}
}

// Runs devuelve los RunSpec recibidos de los runs que existen, por nombre.
func (s *Servidor) Runs() map[string]client.RunSpec {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]client.RunSpec{}
	for _, r := range s.runs {
		out[r.spec.Name] = r.spec
	}
	return out
}

// --- respuestas --------------------------------------------------------------

func escribir(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}

func fallo(w http.ResponseWriter, codigo int, formato string, a ...any) {
	escribir(w, codigo, map[string]string{"error": fmt.Sprintf(formato, a...)})
}

func leerEstricto(r *http.Request, dst any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(dst)
}

func (s *Servidor) version(w http.ResponseWriter, _ *http.Request) {
	escribir(w, 200, client.VersionInfo{Version: s.opts.Version, API: client.APIVersion, Caddy: true, Systemd: true})
}

func validarNombre(que, v string) error {
	if len(v) > maxNombre || !nombreRe.MatchString(v) {
		return fmt.Errorf("%s %q inválido: letras, dígitos, '.', '_' y '-', hasta %d, empezando por letra o dígito", que, v, maxNombre)
	}
	return nil
}

func (s *Servidor) run(w http.ResponseWriter, r *http.Request) {
	var sp client.RunSpec
	if err := leerEstricto(r, &sp); err != nil {
		fallo(w, 400, "cuerpo inválido: %v", err)
		return
	}
	if err := validarNombre("name", sp.Name); err != nil {
		fallo(w, 400, "%v", err)
		return
	}
	if !filepath.IsAbs(sp.Dir) {
		fallo(w, 400, "dir debe ser una ruta absoluta")
		return
	}
	if fi, err := os.Stat(sp.Dir); err != nil || !fi.IsDir() {
		fallo(w, 400, "dir no existe: %s", sp.Dir)
		return
	}
	if len(sp.Cmd) == 0 || sp.Cmd[0] == "" {
		fallo(w, 400, "cmd es obligatorio")
		return
	}
	for k := range sp.Env {
		if !envRe.MatchString(k) {
			fallo(w, 400, "nombre de variable inválido: %q", k)
			return
		}
		if k == "PM_PROJECT" || k == "PM_OWNER" {
			fallo(w, 400, "%s está reservada", k)
			return
		}
	}
	if sp.Compose != nil && (sp.Limits.Memory != "" || sp.Limits.CPU != "") {
		fallo(w, 400, "limits no vale con compose")
		return
	}
	if sp.Log != "" && !filepath.IsAbs(sp.Log) {
		fallo(w, 400, "log debe ser una ruta absoluta")
		return
	}
	owner := sp.Owner
	if owner == "" {
		owner = "local"
	}
	if err := validarNombre("owner", owner); err != nil {
		fallo(w, 400, "%v", err)
		return
	}
	if len(sp.Ports) > 100 {
		fallo(w, 400, "ports admite hasta 100")
		return
	}
	for _, p := range sp.Ports {
		if p < 1 || p > 65535 {
			fallo(w, 400, "puerto fuera de rango: %d", p)
			return
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.runs[strings.ToLower(sp.Name)]; ok && prev.estado == "up" {
		fallo(w, 400, "el nombre %q ya está en uso", sp.Name)
		return
	}
	for _, p := range sp.Ports {
		if s.ocupados[p] {
			fallo(w, 400, "el puerto %d tiene un listener", p)
			return
		}
		for _, l := range s.arriendo {
			if slices.Contains(l.Ports, p) && !strings.EqualFold(l.Owner, owner) {
				fallo(w, 400, "el puerto %d está arrendado a %s", p, l.Owner)
				return
			}
		}
		for _, o := range s.runs {
			if o.estado == "up" && !strings.EqualFold(o.spec.Name, sp.Name) && slices.Contains(o.spec.Ports, p) {
				fallo(w, 400, "el puerto %d lo declara el run %s", p, o.spec.Name)
				return
			}
		}
	}
	s.pids++
	s.runs[strings.ToLower(sp.Name)] = &run{spec: sp, owner: owner, pid: s.pids, estado: "up"}
	ports := sp.Ports
	if ports == nil {
		ports = []int{}
	}
	escribir(w, 200, client.RunResult{Unit: "pm-" + sp.Name + ".service", PID: s.pids, Ports: ports})
}

func (s *Servidor) stop(w http.ResponseWriter, r *http.Request) {
	nombre := strings.ToLower(r.PathValue("name"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.runs[nombre]; !ok {
		fallo(w, 400, "proyecto desconocido: %s", r.PathValue("name"))
		return
	}
	delete(s.runs, nombre)
	escribir(w, 200, map[string]bool{"ok": true})
}

func (s *Servidor) logs(w http.ResponseWriter, r *http.Request) {
	n := 200
	if v := r.URL.Query().Get("n"); v != "" {
		n, _ = strconv.Atoi(v)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	txt := ""
	if b := s.buffers[strings.ToLower(r.PathValue("name"))]; b != nil {
		txt = b.String()
	}
	lineas := strings.Split(txt, "\n")
	if n > 0 && len(lineas) > n {
		lineas = lineas[len(lineas)-n:]
	}
	escribir(w, 200, map[string]string{"logs": strings.Join(lineas, "\n")})
}

func (s *Servidor) ps(w http.ResponseWriter, _ *http.Request) {
	if s.opts.SinPS {
		fallo(w, 404, "not found")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	filas := []client.Row{}
	nombres := make([]string, 0, len(s.runs))
	for k := range s.runs {
		nombres = append(nombres, k)
	}
	sort.Strings(nombres)
	for _, k := range nombres {
		r := s.runs[k]
		f := client.Row{
			Name: r.spec.Name, Tier: "ephemeral", Status: r.estado, Failure: r.falla, Kind: "native",
			PID: r.pid, Unit: "pm-" + r.spec.Name + ".service", Owner: r.owner,
			Cmd: strings.Join(r.spec.Cmd, " "), Cwd: r.spec.Dir,
		}
		if len(r.spec.Ports) > 0 {
			f.Port = r.spec.Ports[0]
			f.LocalURL = "http://localhost:" + strconv.Itoa(f.Port)
			f.URL = "http://" + r.spec.Name + ".localhost"
		}
		if r.estado != "up" {
			f.PID = 0
		}
		filas = append(filas, f)
	}
	filas = append(filas, s.externos...)
	escribir(w, 200, filas)
}

// --- arriendos ----------------------------------------------------------------

func (s *Servidor) tomado(p int) bool {
	if s.ocupados[p] {
		return true
	}
	for _, l := range s.arriendo {
		if slices.Contains(l.Ports, p) {
			return true
		}
	}
	for _, r := range s.runs {
		if r.estado == "up" && slices.Contains(r.spec.Ports, p) {
			return true
		}
	}
	return false
}

func (s *Servidor) crearArriendo(w http.ResponseWriter, r *http.Request) {
	var q client.LeaseRequest
	if err := leerEstricto(r, &q); err != nil {
		fallo(w, 400, "cuerpo inválido: %v", err)
		return
	}
	if err := validarNombre("owner", q.Owner); err != nil {
		fallo(w, 400, "%v", err)
		return
	}
	if q.Count < 0 || q.Count > 100 {
		fallo(w, 400, "count debe estar entre 1 y 100")
		return
	}
	if q.Count == 0 {
		q.Count = 1
	}
	if q.Prefer < 0 || q.Prefer > 65535 {
		fallo(w, 400, "prefer fuera de rango")
		return
	}
	if q.Prefer == 0 {
		q.Prefer = 20000
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var ports []int
	for p := q.Prefer; p <= 65535 && p < q.Prefer+2000 && len(ports) < q.Count; p++ {
		if !s.tomado(p) {
			ports = append(ports, p)
		}
	}
	if len(ports) < q.Count {
		fallo(w, 400, "no hay %d puertos libres desde %d", q.Count, q.Prefer)
		return
	}
	s.seq++
	l := client.Lease{ID: fmt.Sprintf("l-%012x", s.seq), Owner: q.Owner, Ports: ports, CreatedAt: time.Now().UTC()}
	s.arriendo = append(s.arriendo, l)
	escribir(w, 200, l)
}

func (s *Servidor) listarArriendos(w http.ResponseWriter, r *http.Request) {
	owner := r.URL.Query().Get("owner")
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []client.Lease{}
	for _, l := range s.arriendo {
		if owner == "" || strings.EqualFold(l.Owner, owner) {
			out = append(out, l)
		}
	}
	escribir(w, 200, out)
}

func (s *Servidor) soltarArriendo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, l := range s.arriendo {
		if l.ID == id {
			s.arriendo = slices.Delete(s.arriendo, i, i+1)
			escribir(w, 200, map[string]bool{"ok": true})
			return
		}
	}
	fallo(w, 400, "arriendo desconocido: %s", id)
}

// --- rutas ---------------------------------------------------------------------

func (s *Servidor) crearRuta(w http.ResponseWriter, r *http.Request) {
	if s.opts.SinRutas {
		fallo(w, 404, "not found")
		return
	}
	var q client.RouteRequest
	if err := leerEstricto(r, &q); err != nil {
		fallo(w, 400, "cuerpo inválido: %v", err)
		return
	}
	host := strings.ToLower(q.Host)
	if !hostRe.MatchString(host) || host == "pm.localhost" {
		fallo(w, 400, "host inválido: %q", q.Host)
		return
	}
	if q.Port < 1 || q.Port > 65535 {
		fallo(w, 400, "port fuera de rango")
		return
	}
	if q.Owner != "" {
		if err := validarNombre("owner", q.Owner); err != nil {
			fallo(w, 400, "%v", err)
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, hay := s.rutas[host]
	if hay && prev.Port != q.Port {
		fallo(w, 409, "%s ya apunta al puerto %d: bórrala antes", host, prev.Port)
		return
	}
	owner := q.Owner
	if owner == "" && hay {
		owner = prev.Owner
	}
	rt := client.Route{Host: host, Port: q.Port, Owner: owner}
	s.rutas[host] = rt
	escribir(w, 201, rt)
}

func (s *Servidor) listarRutas(w http.ResponseWriter, _ *http.Request) {
	if s.opts.SinRutas {
		fallo(w, 404, "not found")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []client.RouteInfo{}
	for _, r := range s.rutas {
		out = append(out, client.RouteInfo{Host: r.Host, Port: r.Port, Owner: r.Owner, Source: client.RouteExplicit})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	escribir(w, 200, out)
}

func (s *Servidor) borrarRuta(w http.ResponseWriter, r *http.Request) {
	if s.opts.SinRutas {
		fallo(w, 404, "not found")
		return
	}
	host := strings.ToLower(r.PathValue("host"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rutas[host]; !ok {
		fallo(w, 404, "no hay ruta explícita para %s", host)
		return
	}
	delete(s.rutas, host)
	w.WriteHeader(http.StatusNoContent)
}

// --- dueños --------------------------------------------------------------------

func (s *Servidor) detener(owner string) client.OwnerResult {
	res := client.OwnerResult{Owner: owner, Stopped: []client.Stopped{}, LeasesReleased: []string{}}
	for k, r := range s.runs {
		if strings.EqualFold(r.owner, owner) {
			res.Stopped = append(res.Stopped, client.Stopped{Kind: "run", Name: r.spec.Name})
			delete(s.runs, k)
		}
	}
	sort.Slice(res.Stopped, func(i, j int) bool { return res.Stopped[i].Name < res.Stopped[j].Name })
	return res
}

func (s *Servidor) pararDueño(w http.ResponseWriter, r *http.Request) {
	owner := r.PathValue("owner")
	if err := validarNombre("owner", owner); err != nil {
		fallo(w, 400, "%v", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	escribir(w, 200, s.detener(owner))
}

func (s *Servidor) borrarDueño(w http.ResponseWriter, r *http.Request) {
	owner := r.PathValue("owner")
	if err := validarNombre("owner", owner); err != nil {
		fallo(w, 400, "%v", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res := s.detener(owner)
	restantes := s.arriendo[:0:0]
	for _, l := range s.arriendo {
		if strings.EqualFold(l.Owner, owner) {
			res.LeasesReleased = append(res.LeasesReleased, l.ID)
		} else {
			restantes = append(restantes, l)
		}
	}
	s.arriendo = restantes
	for h, rt := range s.rutas {
		if strings.EqualFold(rt.Owner, owner) {
			delete(s.rutas, h)
		}
	}
	escribir(w, 200, res)
}
