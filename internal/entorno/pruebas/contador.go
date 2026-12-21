// Package pruebas corre las pruebas de una tarjeta (el campo tests del
// manifiesto del repo) sobre el contrato Ejecutar y cuenta cuántas pasaron y
// cuántas fallaron leyendo su salida.
//
// Contar no pide que el repo use un formato propio: se reconocen los resúmenes
// que imprimen los ejecutores de pruebas más comunes (go test, jest, vitest,
// pytest, phpunit y artisan test, cargo test, mocha, flutter test). Si en la
// salida hay más de uno (un `make test` que corre dos suites) se suman. Cuando no
// se reconoce ninguno, el resultado se queda con el código de salida y lo dice:
// nunca se inventa un número.
package pruebas

import (
	"bufio"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Topes de lo que se retiene de la salida de las pruebas.
const (
	maxLinea     = 64 << 10 // bytes de una línea que se examinan; el resto se descarta
	maxFallidos  = 10       // nombres de pruebas fallidas que se conservan
	maxNombreFal = 120      // caracteres de cada nombre
)

// Unidades en que se cuenta.
const (
	UnidadTests    = "tests"
	UnidadPaquetes = "paquetes" // go test sin -v solo dice qué paquetes pasaron
)

// Conteo es lo que se pudo leer de la salida.
type Conteo struct {
	Ok       int `json:"ok"`
	Fallo    int `json:"fallo"`
	Omitidos int `json:"omitidos,omitempty"`
	// Contado dice si se reconoció algún formato. Sin él, Ok y Fallo valen cero y no significan nada.
	Contado bool `json:"contado"`
	// Unidad es «tests», o «paquetes» cuando el único formato visto fue el de
	// paquetes de go test sin -v.
	Unidad string `json:"unidad,omitempty"`
	// Formatos son los ejecutores reconocidos, en el orden en que se vieron.
	Formatos []string `json:"formatos,omitempty"`
	// Fallidos son los nombres de pruebas que fallaron (hasta maxFallidos), para
	// los ejecutores que los imprimen.
	Fallidos []string `json:"fallidos,omitempty"`
}

// parcial es lo que cuenta un formato.
type parcial struct {
	ok, fallo, omit int
	visto           bool
}

func (p *parcial) sumar(ok, fallo, omit int) {
	p.ok, p.fallo, p.omit, p.visto = p.ok+ok, p.fallo+fallo, p.omit+omit, true
}

func (p *parcial) fijar(ok, fallo, omit int) { p.ok, p.fallo, p.omit, p.visto = ok, fallo, omit, true }

// Contador lee la salida de las pruebas línea a línea.
type Contador struct {
	goTests, goPaquetes, goConstruccion       parcial
	goPasaron                                 int // líneas «--- PASS» de primer nivel: solo salen con -v
	jest, pytest, phpunit, cargo, mocha, dart parcial

	fallidos []string
}

// Expresiones de los resúmenes. Todas se aplican a líneas sin colores ANSI.
var (
	reANSI = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

	// go test: «--- FAIL: TestX (0.00s)» en el primer nivel (los subtests van sangrados).
	reGoPrueba = regexp.MustCompile(`^--- (PASS|FAIL|SKIP): (\S+)`)
	// go test: «ok  \tpkg\t0.5s» y «FAIL\tpkg\t0.5s» o «FAIL\tpkg [build failed]».
	reGoPaquete = regexp.MustCompile(`^(ok  |FAIL)\t(\S+)(?:\t| \[)(.*)$`)

	// jest, vitest y artisan test: «Tests:  1 failed, 42 passed, 43 total» o
	// «Tests  1 failed | 42 passed (43)».
	reJestLinea = regexp.MustCompile(`^\s*Tests[:\s]\s*(.*)$`)
	reParConteo = regexp.MustCompile(`(\d+) (failed|passed|skipped|todo)`)

	// phpunit: «Tests: 43, Assertions: 100, Failures: 1.» y «OK (42 tests, 100 assertions)».
	rePhpunit   = regexp.MustCompile(`^Tests: (\d+), Assertions: \d+(.*)$`)
	rePhpunitOK = regexp.MustCompile(`^OK \((\d+) tests?, \d+ assertions?\)`)
	rePhpunitN  = regexp.MustCompile(`(Failures|Errors|Skipped|Incomplete|Risky): (\d+)`)

	// pytest: «=== 1 failed, 42 passed, 2 skipped in 0.52s ===» o sin los «=».
	rePytest  = regexp.MustCompile(`^=*\s*(\d+ (?:failed|passed|skipped|errors?|xfailed|xpassed|deselected|warnings?)(?:, \d+ (?:failed|passed|skipped|errors?|xfailed|xpassed|deselected|warnings?))*) in [\d.]+s`)
	rePyPar   = regexp.MustCompile(`(\d+) (failed|passed|skipped|errors?|xfailed|xpassed)`)
	rePyFallo = regexp.MustCompile(`^FAILED (\S+)`)

	// cargo test: «test result: ok. 42 passed; 0 failed; 1 ignored; …» (uno por binario).
	reCargo = regexp.MustCompile(`^test result: (?:ok|FAILED)\. (\d+) passed; (\d+) failed; (\d+) ignored`)

	// mocha: «  42 passing (1s)» y «  1 failing».
	reMocha = regexp.MustCompile(`^\s+(\d+) (passing|failing|pending)\b`)

	// flutter y dart test: «00:05 +42 ~1 -2: texto» (cuenta acumulada).
	reDart = regexp.MustCompile(`^\d{2}:\d{2}(?::\d{2})?\s+\+(\d+)(?:\s+~(\d+))?(?:\s+-(\d+))?:\s`)

	// Nombres de pruebas fallidas de jest («● Suite › prueba»). Se exige el « › »
	// que une el grupo (describe) con la prueba: jest también marca con ● avisos
	// que no son pruebas («● Validation Warning», «● Console») y lo que la propia
	// app imprima con esa viñeta, y esas líneas no deben acabar en la memoria ni en
	// la bitácora (solo se registran nombres de pruebas, nunca líneas de la salida).
	// Cuesta no nombrar una prueba suelta sin grupo; sí se cuenta como fallida.
	reJestFallo = regexp.MustCompile(`^\s*● (\S.* › .*\S)\s*$`)
)

// Linea examina una línea de la salida.
func (c *Contador) Linea(l string) {
	if strings.ContainsRune(l, '\x1b') {
		l = reANSI.ReplaceAllString(l, "")
	}
	l = strings.TrimRight(l, "\r")
	if l == "" {
		return
	}
	// Cada formato dice si la línea era suya; la primera que la reconoce se la queda.
	_ = c.contarGo(l) || c.contarJest(l) || c.contarPhpunit(l) || c.contarPytest(l) ||
		c.contarCargo(l) || c.contarMocha(l) || c.contarDart(l)
}

func (c *Contador) fallo(nombre string) {
	nombre = strings.TrimSpace(nombre)
	if nombre == "" || len(c.fallidos) >= maxFallidos {
		return
	}
	if utf8.RuneCountInString(nombre) > maxNombreFal {
		nombre = string([]rune(nombre)[:maxNombreFal-1]) + "…"
	}
	if !slices.Contains(c.fallidos, nombre) {
		c.fallidos = append(c.fallidos, nombre)
	}
}

func (c *Contador) contarGo(l string) bool {
	if m := reGoPrueba.FindStringSubmatch(l); m != nil {
		switch m[1] {
		case "PASS":
			c.goPasaron++
			c.goTests.sumar(1, 0, 0)
		case "FAIL":
			c.goTests.sumar(0, 1, 0)
			c.fallo(m[2])
		case "SKIP":
			c.goTests.sumar(0, 0, 1)
		}
		return true
	}
	if m := reGoPaquete.FindStringSubmatch(l); m != nil {
		if m[1] == "ok  " {
			c.goPaquetes.sumar(1, 0, 0)
			return true
		}
		c.goPaquetes.sumar(0, 1, 0)
		if strings.Contains(m[3], "build failed") || strings.Contains(m[3], "setup failed") {
			c.goConstruccion.sumar(0, 1, 0) // un paquete que no compiló no tiene líneas «---»
		}
		return true
	}
	return false
}

func (c *Contador) contarJest(l string) bool {
	m := reJestLinea.FindStringSubmatch(l)
	if m == nil || rePhpunit.MatchString(l) {
		if f := reJestFallo.FindStringSubmatch(l); f != nil && !strings.HasPrefix(f[1], "Console") && !strings.HasPrefix(f[1], "Test suite failed") {
			c.fallo(f[1])
			return true
		}
		return false
	}
	var ok, fallo, omit int
	pares := reParConteo.FindAllStringSubmatch(m[1], -1)
	if len(pares) == 0 {
		return false
	}
	for _, p := range pares {
		n, _ := strconv.Atoi(p[1])
		switch p[2] {
		case "passed":
			ok += n
		case "failed":
			fallo += n
		default:
			omit += n
		}
	}
	c.jest.sumar(ok, fallo, omit)
	return true
}

func (c *Contador) contarPhpunit(l string) bool {
	if m := rePhpunitOK.FindStringSubmatch(l); m != nil {
		n, _ := strconv.Atoi(m[1])
		c.phpunit.sumar(n, 0, 0)
		return true
	}
	m := rePhpunit.FindStringSubmatch(l)
	if m == nil {
		return false
	}
	total, _ := strconv.Atoi(m[1])
	var fallo, omit int
	for _, p := range rePhpunitN.FindAllStringSubmatch(m[2], -1) {
		n, _ := strconv.Atoi(p[2])
		if p[1] == "Failures" || p[1] == "Errors" {
			fallo += n
		} else {
			omit += n
		}
	}
	c.phpunit.sumar(max(total-fallo-omit, 0), fallo, omit)
	return true
}

func (c *Contador) contarPytest(l string) bool {
	if m := rePyFallo.FindStringSubmatch(l); m != nil {
		c.fallo(m[1])
		return true
	}
	m := rePytest.FindStringSubmatch(l)
	if m == nil {
		return false
	}
	var ok, fallo, omit int
	for _, p := range rePyPar.FindAllStringSubmatch(m[1], -1) {
		n, _ := strconv.Atoi(p[1])
		switch {
		case p[2] == "passed" || p[2] == "xpassed":
			ok += n
		case p[2] == "failed" || strings.HasPrefix(p[2], "error"):
			fallo += n
		default:
			omit += n
		}
	}
	c.pytest.sumar(ok, fallo, omit)
	return true
}

func (c *Contador) contarCargo(l string) bool {
	m := reCargo.FindStringSubmatch(l)
	if m == nil {
		return false
	}
	ok, _ := strconv.Atoi(m[1])
	fallo, _ := strconv.Atoi(m[2])
	omit, _ := strconv.Atoi(m[3])
	c.cargo.sumar(ok, fallo, omit)
	return true
}

func (c *Contador) contarMocha(l string) bool {
	m := reMocha.FindStringSubmatch(l)
	if m == nil {
		return false
	}
	n, _ := strconv.Atoi(m[1])
	switch m[2] {
	case "passing":
		c.mocha.sumar(n, 0, 0)
	case "failing":
		c.mocha.sumar(0, n, 0)
	default:
		c.mocha.sumar(0, 0, n)
	}
	return true
}

func (c *Contador) contarDart(l string) bool {
	m := reDart.FindStringSubmatch(l)
	if m == nil {
		return false
	}
	ok, _ := strconv.Atoi(m[1])
	omit, _ := strconv.Atoi(m[2])
	fallo, _ := strconv.Atoi(m[3])
	c.dart.fijar(ok, fallo, omit) // la cuenta es acumulada: manda la última línea
	return true
}

// Conteo devuelve lo contado hasta ahora.
func (c *Contador) Conteo() Conteo {
	out := Conteo{Unidad: UnidadTests, Fallidos: slices.Clone(c.fallidos)}
	sumar := func(nombre string, p parcial) {
		if !p.visto {
			return
		}
		out.Ok, out.Fallo, out.Omitidos, out.Contado = out.Ok+p.ok, out.Fallo+p.fallo, out.Omitidos+p.omit, true
		out.Formatos = append(out.Formatos, nombre)
	}
	// go test: con -v hay una línea por prueba; sin él solo se sabe de los
	// paquetes, y lo que se cuenta son ellos.
	paquetes := false
	switch {
	case c.goPasaron > 0:
		g := c.goTests
		g.fallo += c.goConstruccion.fallo
		sumar("go", g)
	case c.goPaquetes.visto:
		sumar("go", c.goPaquetes)
		paquetes = true
	case c.goTests.visto:
		// Solo fallos de primer nivel y ningún paquete (otro runner de go): se cuentan tal cual.
		g := c.goTests
		g.fallo += c.goConstruccion.fallo
		sumar("go", g)
	}
	sumar("jest", c.jest)
	sumar("phpunit", c.phpunit)
	sumar("pytest", c.pytest)
	sumar("cargo", c.cargo)
	sumar("mocha", c.mocha)
	sumar("flutter", c.dart)
	if paquetes && len(out.Formatos) == 1 {
		out.Unidad = UnidadPaquetes
	}
	return out
}

// Contar lee toda la salida y devuelve lo contado. Las líneas muy largas se
// examinan hasta maxLinea bytes; el resto se descarta sin cargarlo en memoria.
func Contar(r io.Reader) (Conteo, error) {
	c := &Contador{}
	br := bufio.NewReaderSize(r, 64<<10)
	var linea []byte
	for {
		trozo, prefijo, err := br.ReadLine()
		if len(linea) < maxLinea {
			linea = append(linea, trozo[:min(len(trozo), maxLinea-len(linea))]...)
		}
		if err != nil {
			if len(linea) > 0 {
				c.Linea(string(linea))
			}
			if err == io.EOF {
				return c.Conteo(), nil
			}
			return c.Conteo(), err
		}
		if prefijo {
			continue // la línea sigue en la próxima lectura
		}
		c.Linea(string(linea))
		linea = linea[:0]
	}
}
