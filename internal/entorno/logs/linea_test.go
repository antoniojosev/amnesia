package logs

import (
	"math/rand"
	"strings"
	"testing"
	"unicode"
)

func TestClasificar(t *testing.T) {
	casos := []struct{ texto, quiero string }{
		{"servidor escuchando en :3000", ""},
		{"2026-10-12T10:00:00Z ERROR no se pudo abrir la base", NivelError},
		{"[error] connect ECONNREFUSED 127.0.0.1:5432", NivelError},
		{"panic: runtime error: index out of range", NivelError},
		{"Traceback (most recent call last):", NivelError},
		{`{"level":"fatal","msg":"x"}`, NivelError},
		{`127.0.0.1 - - "GET /api HTTP/1.1" 500 12`, NivelError},
		{`127.0.0.1 - - "GET /api HTTP/1.1" 200 12`, ""},
		{"status=503 path=/x", NivelError},
		{"WARN: la opción X está deprecated", NivelAviso},
		{"warning: unused variable", NivelAviso},
		{"error_count=0 todo bien", ""},
		{"se atendieron 500 peticiones", ""},
		{"Permission denied al leer el archivo", NivelError},
		{"un aviso y un error: gana el error (warn, error)", NivelError},
	}
	for _, c := range casos {
		if got := Clasificar(c.texto); got != c.quiero {
			t.Errorf("Clasificar(%q) = %q, quería %q", c.texto, got, c.quiero)
		}
	}
	// Solo se mira el comienzo de una línea enorme: un error más allá no la marca.
	if got := Clasificar(strings.Repeat("a", 5000) + " error"); got != "" {
		t.Errorf("una línea enorme se clasifica por su comienzo, no por su final: %q", got)
	}
}

func TestFiltro(t *testing.T) {
	l := Linea{Miembro: "api", Nivel: NivelAviso}
	for _, c := range []struct {
		f      Filtro
		quiero bool
	}{
		{Filtro{}, true},
		{Filtro{Miembro: "api"}, true},
		{Filtro{Miembro: "db"}, false},
		{Filtro{Nivel: NivelAviso}, true},
		{Filtro{Nivel: NivelError}, false},
		{Filtro{Miembro: "api", Nivel: NivelError}, false},
	} {
		if got := c.f.Coincide(l); got != c.quiero {
			t.Errorf("%+v: %v", c.f, got)
		}
	}
	if !(Filtro{Nivel: NivelError}).Coincide(Linea{Nivel: NivelError}) || !(Filtro{Nivel: NivelAviso}).Coincide(Linea{Nivel: NivelError}) {
		t.Error("un error pasa el filtro de avisos y el de errores")
	}
	if (Filtro{Nivel: "grave"}).Valido() || !(Filtro{Nivel: NivelError}).Valido() || !(Filtro{}).Valido() {
		t.Error("validez del nivel")
	}
}

func TestRecortarNoPartaUTF8(t *testing.T) {
	if got := recortar("corta"); got != "corta" {
		t.Fatal(got)
	}
	// Un carácter de 3 bytes justo en el corte.
	s := strings.Repeat("a", maxLinea-1) + "€€"
	r := recortar(s)
	if !strings.HasSuffix(r, "…") {
		t.Fatalf("falta la marca de corte: %q", r[len(r)-8:])
	}
	for _, c := range r {
		if c == '�' {
			t.Fatal("el recorte partió un carácter")
		}
	}
}

// clasificarSinPrefiltro es la definición: las expresiones sobre el comienzo de la línea.
func clasificarSinPrefiltro(texto string) string {
	if len(texto) > topeClasificacion {
		texto = texto[:topeClasificacion]
	}
	switch {
	case reError.MatchString(texto):
		return NivelError
	case reAviso.MatchString(texto):
		return NivelAviso
	}
	return ""
}

// El prefiltro de Clasificar nunca puede cambiar el resultado de las expresiones:
// se compara con ellas sobre líneas armadas con cada palabra clave (en varias
// mayúsculas), con estados HTTP, con caracteres no ASCII y con relleno.
func TestClasificarConPrefiltroDaLoMismoQueLasExpresiones(t *testing.T) {
	piezas := []string{
		"error", "ERROR", "Fatal", "panic", "Exception", "TRACEBACK", "critical", "segfault", "Unhandled",
		"ECONNREFUSED", "connection refused", "Permission Denied", "out of memory", "failed", "Failure",
		"warn", "WARNING", "deprecated", "Deprecation", "status=503", "status: 500", `status="502"`, "status=200",
		`HTTP/1.1" 500`, `HTTP/2 503`, `HTTP/1.1" 404`, "HTTP/1.0 200", "500", "5", "http/", "status",
		"errors", "terror", "error_count", "warnx", "ſegfault", "ſtatus=500", "tracebac\u212A", "\u212Aeyerror", "Conexión", "Se agotó el tiempo", "🚀", "WARN→", "ERROR", "é", "日本語", "x", "id=0a1b2c", " ", " - ", "→",
	}
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 20000; i++ {
		var b strings.Builder
		for n := 1 + r.Intn(6); n > 0; n-- {
			b.WriteString(piezas[r.Intn(len(piezas))])
			if r.Intn(3) > 0 {
				b.WriteByte(' ')
			}
		}
		texto := b.String()
		if got, quiero := Clasificar(texto), clasificarSinPrefiltro(texto); got != quiero {
			t.Fatalf("Clasificar(%q) = %q; las expresiones dan %q", texto, got, quiero)
		}
		if got, quiero := clasificarBytes([]byte(texto)), clasificarSinPrefiltro(texto); got != quiero {
			t.Fatalf("clasificarBytes(%q) = %q; las expresiones dan %q", texto, got, quiero)
		}
	}
	// Una palabra clave que cruza el tope de clasificación no cuenta, igual que antes.
	largo := strings.Repeat("a", topeClasificacion-3) + "error"
	if Clasificar(largo) != clasificarSinPrefiltro(largo) {
		t.Fatalf("el tope de clasificación cambió: %q", Clasificar(largo))
	}
}

func BenchmarkClasificarLineaNormal(b *testing.B) {
	linea := "2026-10-12T10:11:12.345Z INFO GET /api/usuarios -> 200 311 bytes 12ms ua=Mozilla/5.0 (X11; Linux x86_64) id=1a2b3c4d"
	b.SetBytes(int64(len(linea)))
	for i := 0; i < b.N; i++ {
		if Clasificar(linea) != "" {
			b.Fatal("la línea es normal")
		}
	}
}

// El prefiltro de Clasificar da por hecho que solo dos caracteres no ASCII se
// pliegan con una letra ASCII en una expresión (?i): ſ (con la s) y el signo Kelvin
// (con la k). Si una versión de Unicode añadiera otro, esta prueba avisa.
func TestSoloDosCaracteresNoASCIISePliegaConUnaLetraASCII(t *testing.T) {
	var raros []rune
	for r := 'a'; r <= 'z'; r++ {
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f >= 0x80 {
				raros = append(raros, f)
			}
		}
	}
	if len(raros) != 2 || raros[0] != 'ſ' && raros[1] != 'ſ' || raros[0] != '\u212A' && raros[1] != '\u212A' {
		t.Fatalf("los caracteres no ASCII que se pliegan con una letra ASCII son %U, no solo ſ y K", raros)
	}
}
