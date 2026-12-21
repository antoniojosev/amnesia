package archivos

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Git ejecuta git con timeout. El cero es utilizable.
type Git struct {
	Timeout time.Duration // por comando; 0 = 10 s
}

// MaxTextoBusqueda recorta el texto de cada coincidencia.
const MaxTextoBusqueda = 300

// TimeoutBusqueda limita git grep.
const TimeoutBusqueda = 3 * time.Second

func (g Git) run(dir string, args ...string) (string, error) {
	t := g.Timeout
	if t <= 0 {
		t = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), t)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

func (g Git) rama(dir string) string {
	out, err := g.run(dir, "branch", "--show-current")
	if err != nil {
		return ""
	}
	if r := strings.TrimSpace(out); r != "" {
		return r
	}
	if s, err := g.run(dir, "rev-parse", "--short", "HEAD"); err == nil {
		return strings.TrimSpace(s)
	}
	return ""
}

// marcas es el estado por ruta (relativa a la raíz del repo).
type marcas struct {
	archivos map[string]string
	sinSeg   []string // carpetas enteras sin seguimiento, con "/" final
}

func (m marcas) de(ruta string, dir bool) string {
	if m.archivos == nil {
		return ""
	}
	for _, d := range m.sinSeg {
		if ruta+"/" == d || strings.HasPrefix(ruta+"/", d) {
			return "U"
		}
	}
	if !dir {
		return m.archivos[ruta]
	}
	pre := ruta + "/"
	for k := range m.archivos {
		if strings.HasPrefix(k, pre) {
			return "M"
		}
	}
	return ""
}

// estado lee `git status --porcelain=v1 -z`.
func (g Git) estado(dir string) marcas {
	out, err := g.run(dir, "status", "--porcelain=v1", "-z")
	if err != nil {
		return marcas{}
	}
	m := marcas{archivos: map[string]string{}}
	campos := strings.Split(out, "\x00")
	for i := 0; i < len(campos); i++ {
		c := campos[i]
		if len(c) < 4 {
			continue
		}
		x, y, ruta := c[0], c[1], c[3:]
		if x == 'R' || x == 'C' {
			i++ // el siguiente campo es el origen
		}
		switch {
		case x == '?' && y == '?':
			if strings.HasSuffix(ruta, "/") {
				m.sinSeg = append(m.sinSeg, ruta)
			} else {
				m.archivos[ruta] = "U"
			}
		case x == 'D' || y == 'D':
			m.archivos[ruta] = "D"
		case x == 'A':
			m.archivos[ruta] = "A"
		default:
			m.archivos[ruta] = "M"
		}
	}
	return m
}

func (g Git) seguido(dir, ruta string) bool {
	out, err := g.run(dir, "ls-files", "--", ruta)
	return err == nil && strings.TrimSpace(out) != ""
}

// lineasCambiadas son los números de línea (lado nuevo) tocados respecto a HEAD.
func (g Git) lineasCambiadas(dir, ruta string) []int {
	out, err := g.run(dir, "diff", "-U0", "--no-color", "HEAD", "--", ruta)
	lineas := []int{}
	if err != nil {
		return lineas
	}
	return parsearHunks(out)
}

func parsearHunks(diff string) []int {
	lineas := []int{}
	for _, l := range strings.Split(diff, "\n") {
		if !strings.HasPrefix(l, "@@") {
			continue
		}
		i := strings.Index(l, "+")
		if i < 0 {
			continue
		}
		rango := l[i+1:]
		if j := strings.IndexByte(rango, ' '); j >= 0 {
			rango = rango[:j]
		}
		ini, n := rango, "1"
		if k := strings.IndexByte(rango, ','); k >= 0 {
			ini, n = rango[:k], rango[k+1:]
		}
		a, err1 := strconv.Atoi(ini)
		c, err2 := strconv.Atoi(n)
		if err1 != nil || err2 != nil {
			continue
		}
		for k := 0; k < c; k++ {
			lineas = append(lineas, a+k)
		}
	}
	return lineas
}

// Resultado es una coincidencia de la búsqueda.
type Resultado struct {
	Ruta  string `json:"ruta"`
	Linea int    `json:"linea"`
	Texto string `json:"texto"`
}

// Buscar corre `git grep` (texto literal, sin binarios, incluye sin seguimiento).
// Si se agota el tiempo o se llega a max devuelve lo reunido.
func (r Raiz) Buscar(q string, max int) ([]Resultado, error) {
	if strings.TrimSpace(q) == "" || strings.ContainsRune(q, 0) || strings.ContainsRune(q, '\n') {
		return nil, ErrConsulta
	}
	if max <= 0 || max > 1000 {
		max = 200
	}
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutBusqueda)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "grep", "-n", "-z", "-I", "--fixed-strings", "--untracked", "-e", q)
	cmd.Dir = r.Dir
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	res := []Resultado{}
	sc := bufio.NewScanner(pipe)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		p := strings.SplitN(sc.Text(), "\x00", 3)
		if len(p) < 3 {
			continue
		}
		n, err := strconv.Atoi(p[1])
		if err != nil {
			continue
		}
		res = append(res, Resultado{Ruta: p[0], Linea: n, Texto: recortar(p[2])})
		if len(res) >= max {
			cancel()
			break
		}
	}
	_ = cmd.Wait() // código 1 = sin coincidencias; cancelado = parcial
	return res, nil
}

func recortar(s string) string {
	s = strings.TrimRight(s, "\r")
	if utf8.RuneCountInString(s) <= MaxTextoBusqueda {
		return s
	}
	return string([]rune(s)[:MaxTextoBusqueda])
}
