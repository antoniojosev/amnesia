package pruebas

import (
	"slices"
	"strings"
	"testing"
)

func contar(t *testing.T, salida string) Conteo {
	t.Helper()
	c, err := Contar(strings.NewReader(salida))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestContarFormatos(t *testing.T) {
	casos := []struct {
		nombre   string
		salida   string
		ok, fall int
		omit     int
		unidad   string
		formatos []string
		fallidos []string
	}{
		{
			nombre: "go test -v cuenta pruebas de primer nivel",
			salida: "=== RUN   TestA\n--- PASS: TestA (0.00s)\n=== RUN   TestB\n--- FAIL: TestB (0.01s)\n    --- FAIL: TestB/sub (0.00s)\n--- SKIP: TestC (0.00s)\nFAIL\nFAIL\tgithub.com/x/y\t0.02s\n",
			ok:     1, fall: 1, omit: 1, unidad: UnidadTests, formatos: []string{"go"}, fallidos: []string{"TestB"},
		},
		{
			nombre: "go test sin -v cuenta paquetes",
			salida: "ok  \tgithub.com/x/a\t0.1s\nok  \tgithub.com/x/b\t(cached)\n?   \tgithub.com/x/c\t[no test files]\nFAIL\tgithub.com/x/d\t0.3s\nFAIL\n",
			ok:     2, fall: 1, unidad: UnidadPaquetes, formatos: []string{"go"},
		},
		{
			nombre: "go test con paquete que no compila",
			salida: "--- PASS: TestA (0.00s)\nFAIL\tgithub.com/x/roto [build failed]\n",
			ok:     1, fall: 1, unidad: UnidadTests, formatos: []string{"go"},
		},
		{
			nombre: "jest",
			salida: "Test Suites: 1 failed, 3 passed, 4 total\nTests:       1 failed, 2 skipped, 42 passed, 45 total\n  ● Suite › hace algo\n  ● Console\n",
			ok:     42, fall: 1, omit: 2, unidad: UnidadTests, formatos: []string{"jest"}, fallidos: []string{"Suite › hace algo"},
		},
		{
			nombre: "jest ignora viñetas que no son pruebas",
			salida: "  ● Validation Warning:\n  ● Algo que imprime la app\n  ● Suite › hace algo\n  ● prueba suelta sin grupo\nTests:       2 failed, 1 passed, 3 total\n",
			ok:     1, fall: 2, unidad: UnidadTests, formatos: []string{"jest"}, fallidos: []string{"Suite › hace algo"},
		},
		{
			nombre: "vitest",
			salida: "      Tests  1 failed | 42 passed (43)\n",
			ok:     42, fall: 1, unidad: UnidadTests, formatos: []string{"jest"},
		},
		{
			nombre: "artisan test",
			salida: "  Tests:    1 failed, 42 passed (130 assertions)\n  Duration: 3.2s\n",
			ok:     42, fall: 1, unidad: UnidadTests, formatos: []string{"jest"},
		},
		{
			nombre: "phpunit correcto",
			salida: "OK (42 tests, 100 assertions)\n",
			ok:     42, unidad: UnidadTests, formatos: []string{"phpunit"},
		},
		{
			nombre: "phpunit con fallos",
			salida: "FAILURES!\nTests: 43, Assertions: 100, Failures: 1, Skipped: 2.\n",
			ok:     40, fall: 1, omit: 2, unidad: UnidadTests, formatos: []string{"phpunit"},
		},
		{
			nombre: "pytest con igual",
			salida: "FAILED tests/test_a.py::test_x - assert 1 == 2\n=== 1 failed, 42 passed, 2 skipped, 3 warnings in 0.52s ===\n",
			ok:     42, fall: 1, omit: 2, unidad: UnidadTests, formatos: []string{"pytest"}, fallidos: []string{"tests/test_a.py::test_x"},
		},
		{
			nombre: "pytest -q",
			salida: "42 passed in 0.5s\n",
			ok:     42, unidad: UnidadTests, formatos: []string{"pytest"},
		},
		{
			nombre: "cargo suma los binarios",
			salida: "test result: ok. 10 passed; 0 failed; 1 ignored; 0 measured; 0 filtered out\ntest result: FAILED. 5 passed; 2 failed; 0 ignored; 0 measured; 0 filtered out\n",
			ok:     15, fall: 2, omit: 1, unidad: UnidadTests, formatos: []string{"cargo"},
		},
		{
			nombre: "mocha",
			salida: "  42 passing (1s)\n  1 pending\n  2 failing\n",
			ok:     42, fall: 2, omit: 1, unidad: UnidadTests, formatos: []string{"mocha"},
		},
		{
			nombre: "flutter manda la última línea acumulada",
			salida: "00:01 +3: loading\n00:02 +40 ~1 -2: algo\n00:03 +42 ~1 -1: Some tests failed.\n",
			ok:     42, fall: 1, omit: 1, unidad: UnidadTests, formatos: []string{"flutter"},
		},
		{
			nombre: "con colores ANSI",
			salida: "\x1b[32mTests:\x1b[0m       \x1b[31m1 failed\x1b[0m, \x1b[32m42 passed\x1b[0m, 43 total\n",
			ok:     42, fall: 1, unidad: UnidadTests, formatos: []string{"jest"},
		},
		{
			nombre: "dos suites se suman",
			salida: "ok  \tgithub.com/x/a\t0.1s\nTests:       3 passed, 3 total\n",
			ok:     4, unidad: UnidadTests, formatos: []string{"go", "jest"},
		},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			got := contar(t, c.salida)
			if !got.Contado || got.Ok != c.ok || got.Fallo != c.fall || got.Omitidos != c.omit || got.Unidad != c.unidad {
				t.Errorf("contado: %+v; quería ok=%d fallo=%d omitidos=%d unidad=%s", got, c.ok, c.fall, c.omit, c.unidad)
			}
			if !slices.Equal(got.Formatos, c.formatos) {
				t.Errorf("formatos: %v; quería %v", got.Formatos, c.formatos)
			}
			if !slices.Equal(got.Fallidos, c.fallidos) {
				t.Errorf("fallidos: %v; quería %v", got.Fallidos, c.fallidos)
			}
		})
	}
}

// Una salida sin ningún resumen conocido no inventa números.
func TestContarSinFormatoConocido(t *testing.T) {
	got := contar(t, "compilando...\nlisto\nTests run: 5, Failures: 0\n")
	if got.Contado || got.Ok != 0 || got.Fallo != 0 {
		t.Errorf("no se debe contar nada: %+v", got)
	}
}

// Las líneas enormes no revientan la memoria ni cortan el conteo de las que siguen.
func TestContarLineaEnorme(t *testing.T) {
	salida := strings.Repeat("x", 5<<20) + "\nTests:       2 passed, 2 total\n"
	got := contar(t, salida)
	if got.Ok != 2 {
		t.Errorf("la línea tras una de 5 MB debe contarse: %+v", got)
	}
	// Un resumen metido tras la línea de mucho texto, sin salto de línea al final.
	got = contar(t, "ok  \tgithub.com/x/a\t0.1s")
	if got.Ok != 1 {
		t.Errorf("la última línea sin salto de línea también cuenta: %+v", got)
	}
}

func TestContarTopaFallidos(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 30; i++ {
		b.WriteString("--- FAIL: Test" + strings.Repeat("N", i) + " (0.00s)\n")
	}
	b.WriteString("--- FAIL: Test" + strings.Repeat("L", 500) + " (0.00s)\n")
	got := contar(t, b.String())
	if got.Fallo != 31 || len(got.Fallidos) != maxFallidos {
		t.Errorf("cuenta todos y conserva %d nombres: fallo=%d nombres=%d", maxFallidos, got.Fallo, len(got.Fallidos))
	}
}

func TestLinea(t *testing.T) {
	cero, uno := 0, 1
	casos := []struct {
		r    Resultado
		want string
	}{
		{Resultado{Estado: EstadoFallo, Conteo: Conteo{Contado: true, Ok: 42, Fallo: 1}, Salida: &uno}, "tests: 42 ok, 1 falló"},
		{Resultado{Estado: EstadoPaso, Conteo: Conteo{Contado: true, Ok: 7}, Salida: &cero}, "tests: 7 ok, 0 falló"},
		{Resultado{Estado: EstadoPaso, Conteo: Conteo{Contado: true, Ok: 3, Unidad: UnidadPaquetes}}, "tests: 3 ok, 0 falló (paquetes)"},
		{Resultado{Estado: EstadoPaso}, "tests: ok (sin conteo)"},
		{Resultado{Estado: EstadoFallo, Salida: &uno}, "tests: falló (sin conteo, salida 1)"},
		{Resultado{Estado: EstadoFallo, Conteo: Conteo{Contado: true, Ok: 5}, Salida: &uno}, "tests: 5 ok, 0 falló (salió con error 1)"},
		{Resultado{Estado: EstadoTope, Tope: 90_000_000_000}, "tests: cortados a los 1m30s (sin conteo)"},
		{Resultado{Estado: EstadoTope, Tope: 1_000_000_000, Conteo: Conteo{Contado: true, Ok: 2, Fallo: 1}}, "tests: 2 ok, 1 falló (cortados a los 1s)"},
		{Resultado{Estado: EstadoExcedido}, "tests: cortados por exceso de salida (sin conteo)"},
		{Resultado{Estado: EstadoDesconocido}, "tests: terminaron (sin conteo ni código de salida)"},
	}
	for _, c := range casos {
		if got := c.r.Linea(); got != c.want {
			t.Errorf("Linea() = %q; quería %q", got, c.want)
		}
	}
}
