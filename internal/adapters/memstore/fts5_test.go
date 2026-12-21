package memstore

import (
	"database/sql"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// Verificación de día 0 del hito M1.0: la build de modernc.org/sqlite que usa
// el módulo incluye FTS5, con el tokenizador unicode61 y bm25, y sirve para
// buscar texto en español (acentos, prefijos).

func abrirMemoria(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("abrir sqlite: %v", err)
	}
	db.SetMaxOpenConns(1) // una sola conexión: ":memory:" es por conexión
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestFTS5EstaCompilado(t *testing.T) {
	db := abrirMemoria(t)
	filas, err := db.Query(`PRAGMA compile_options`)
	if err != nil {
		t.Fatalf("compile_options: %v", err)
	}
	defer filas.Close()
	var opciones []string
	for filas.Next() {
		var o string
		if err := filas.Scan(&o); err != nil {
			t.Fatal(err)
		}
		opciones = append(opciones, o)
	}
	t.Logf("compile_options: %s", strings.Join(opciones, ", "))
	for _, o := range opciones {
		if o == "ENABLE_FTS5" {
			return
		}
	}
	t.Fatal("la build de modernc.org/sqlite no declara ENABLE_FTS5")
}

func TestFTS5BusquedaEnEspanol(t *testing.T) {
	db := abrirMemoria(t)
	// remove_diacritics 2: «decisión» y «decision» coinciden.
	if _, err := db.Exec(`CREATE VIRTUAL TABLE obs USING fts5(titulo, cuerpo, tokenize = 'unicode61 remove_diacritics 2')`); err != nil {
		t.Fatalf("crear tabla FTS5: %v", err)
	}
	datos := [][2]string{
		{"Decisión de pagos", "Se usa Binance Pay para el checkout; la conciliación es diaria."},
		{"Convención de ramas", "Las ramas de trabajo salen de main y llevan el prefijo wf."},
		{"Problema con CORS", "El checkout falla en silencio por una cabecera de origen mal configurada."},
	}
	for _, d := range datos {
		if _, err := db.Exec(`INSERT INTO obs(titulo, cuerpo) VALUES (?, ?)`, d[0], d[1]); err != nil {
			t.Fatalf("insertar: %v", err)
		}
	}

	casos := []struct {
		nombre, consulta string
		quiero           []string // títulos esperados (cada caso devuelve 0 o 1 fila: el orden se prueba aparte)
	}{
		{"acentos: sin tilde encuentra con tilde", `decision`, []string{"Decisión de pagos"}},
		{"acentos: con tilde encuentra con tilde", `conciliación`, []string{"Decisión de pagos"}},
		{"acentos: sin tilde encuentra la palabra con tilde del cuerpo", `conciliacion`, []string{"Decisión de pagos"}},
		{"prefijo", `rama*`, []string{"Convención de ramas"}},
		{"dos términos (AND implícito)", `checkout cors`, []string{"Problema con CORS"}},
		{"columna concreta", `titulo:convencion`, []string{"Convención de ramas"}},
		{"sin resultados", `kubernetes`, nil},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			filas, err := db.Query(`SELECT titulo FROM obs WHERE obs MATCH ? ORDER BY bm25(obs)`, c.consulta)
			if err != nil {
				t.Fatalf("consulta %q: %v", c.consulta, err)
			}
			defer filas.Close()
			var got []string
			for filas.Next() {
				var titulo string
				if err := filas.Scan(&titulo); err != nil {
					t.Fatal(err)
				}
				got = append(got, titulo)
			}
			if strings.Join(got, "|") != strings.Join(c.quiero, "|") {
				t.Fatalf("consulta %q: obtuve %v, quería %v", c.consulta, got, c.quiero)
			}
		})
	}

	// Limitación conocida: unicode61 no hace stemming, así que los plurales
	// no coinciden por sí solos. El plan lo resuelve con una columna
	// normalizada y prefijos; aquí se deja constancia del comportamiento.
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM obs WHERE obs MATCH 'decisiones'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("unicode61 no debería hacer stemming: «decisiones» coincidió %d veces", n)
	}
}

// Todos los casos de arriba devuelven 0 o 1 fila, así que ahí bm25 no decide
// nada. Este test usa varias coincidencias con relevancia distinta y comprueba
// que ORDER BY bm25() las devuelve de más a menos relevante (bm25 de SQLite es
// negativo: más negativo = más relevante, por eso el orden es ascendente).
func TestFTS5OrdenPorBM25(t *testing.T) {
	db := abrirMemoria(t)
	if _, err := db.Exec(`CREATE VIRTUAL TABLE obs USING fts5(titulo, cuerpo, tokenize = 'unicode61 remove_diacritics 2')`); err != nil {
		t.Fatalf("crear tabla FTS5: %v", err)
	}
	datos := [][2]string{
		// Se insertan a propósito en orden distinto al de relevancia.
		{"Pagos", "Se usa Binance Pay para cobrar. El checkout pasa por una sola pantalla y la conciliación de cada pedido es diaria, revisada por el equipo de operaciones a primera hora."},
		{"Checkout lento", "El checkout tarda; el checkout móvil es peor y el checkout de escritorio también."},
		{"CORS", "El checkout falla por la cabecera de origen."},
		{"Ramas", "Las ramas salen de main."}, // no coincide
	}
	for _, d := range datos {
		if _, err := db.Exec(`INSERT INTO obs(titulo, cuerpo) VALUES (?, ?)`, d[0], d[1]); err != nil {
			t.Fatalf("insertar: %v", err)
		}
	}
	filas, err := db.Query(`SELECT titulo, bm25(obs) FROM obs WHERE obs MATCH 'checkout' ORDER BY bm25(obs)`)
	if err != nil {
		t.Fatalf("consulta: %v", err)
	}
	defer filas.Close()
	var titulos []string
	var puntajes []float64
	for filas.Next() {
		var titulo string
		var p float64
		if err := filas.Scan(&titulo, &p); err != nil {
			t.Fatal(err)
		}
		titulos = append(titulos, titulo)
		puntajes = append(puntajes, p)
	}
	t.Logf("orden: %v puntajes: %v", titulos, puntajes)
	// Más repeticiones en texto corto > una mención en texto corto > una mención en texto largo.
	if got, want := strings.Join(titulos, "|"), "Checkout lento|CORS|Pagos"; got != want {
		t.Fatalf("orden por bm25: obtuve %q, quería %q", got, want)
	}
	for i := 1; i < len(puntajes); i++ {
		if !(puntajes[i-1] < puntajes[i]) {
			t.Fatalf("los puntajes deben ser estrictamente crecientes (más negativo = más relevante): %v", puntajes)
		}
	}
}

func TestFTS5SnippetYResaltado(t *testing.T) {
	db := abrirMemoria(t)
	if _, err := db.Exec(`CREATE VIRTUAL TABLE obs USING fts5(cuerpo, tokenize = 'unicode61 remove_diacritics 2')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO obs(cuerpo) VALUES ('La migración de la base de datos se corre al ir a producción')`); err != nil {
		t.Fatal(err)
	}
	var s string
	if err := db.QueryRow(`SELECT snippet(obs, 0, '[', ']', '…', 8) FROM obs WHERE obs MATCH 'migracion'`).Scan(&s); err != nil {
		t.Fatalf("snippet: %v", err)
	}
	if !strings.Contains(s, "[migración]") {
		t.Fatalf("snippet sin resaltado: %q", s)
	}
}
