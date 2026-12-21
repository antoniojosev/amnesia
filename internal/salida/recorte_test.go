package salida

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestTacharSecretos(t *testing.T) {
	token := "ghp_" + strings.Repeat("a1B2", 9)
	entrada := []string{
		"clonando con " + token + " ok",
		"export API_TOKEN=supersecreto123",
		"curl -H 'Authorization: Bearer abcdefghijkl1234'",
		"postgres://app:hunter2@db.local:5432/app",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"b3BlbnNzaC1rZXktdjEAAAAABG5vbmU",
		"-----END OPENSSH PRIVATE KEY-----",
		"todo normal",
	}
	copia := append([]string(nil), entrada...)
	got := Tachar(entrada)
	if !reflect.DeepEqual(entrada, copia) {
		t.Fatal("Tachar modificó la entrada")
	}
	juntas := strings.Join(got, "\n")
	for _, secreto := range []string{token, "supersecreto123", "abcdefghijkl1234", "hunter2", "b3BlbnNzaC1rZXktdjEAAAAABG5vbmU", "BEGIN OPENSSH"} {
		if strings.Contains(juntas, secreto) {
			t.Errorf("quedó %q en:\n%s", secreto, juntas)
		}
	}
	if got[len(got)-1] != "todo normal" || !strings.Contains(juntas, marcaClave) {
		t.Fatalf("lo demás debe quedar: %q", got)
	}
}

func lineasNumeradas(n int) []string {
	var out []string
	for i := 1; i <= n; i++ {
		out = append(out, fmt.Sprintf("compilando paquete %d", i))
	}
	return out
}

func TestUtilNoTocaLoCorto(t *testing.T) {
	in := []string{"a", "", "b", "   ", "c"}
	got, om := Util(in, 40)
	if !reflect.DeepEqual(got, []string{"a", "b", "c"}) || om != 0 {
		t.Fatalf("%q %d", got, om)
	}
}

func TestUtilConservaErroresYResumen(t *testing.T) {
	ls := lineasNumeradas(120)
	ls = append(ls, "main.go:42:7: undefined: calcular", "\tnecesita importar el paquete")
	ls = append(ls, lineasNumeradas(200)...)
	ls = append(ls, "--- FAIL: TestTotales (0.00s)", "FAIL", "FAIL\tejemplo.com/app\t0.012s", "make: *** [Makefile:3: test] Error 1")
	got, om := Util(ls, 40)
	var utiles int
	for _, l := range got {
		if !strings.HasPrefix(l, "… (") {
			utiles++
		}
	}
	if utiles > 40 {
		t.Fatalf("%d líneas útiles, el tope es 40", utiles)
	}
	juntas := strings.Join(got, "\n")
	for _, quiero := range []string{"undefined: calcular", "necesita importar", "--- FAIL: TestTotales", "make: *** [Makefile:3: test] Error 1"} {
		if !strings.Contains(juntas, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, juntas)
		}
	}
	if om == 0 || !strings.Contains(juntas, "líneas omitidas") {
		t.Fatalf("debe marcar lo omitido: %d\n%s", om, juntas)
	}
	// El orden original se respeta.
	if strings.Index(juntas, "undefined: calcular") > strings.Index(juntas, "--- FAIL") {
		t.Fatal("orden alterado")
	}
}

func TestUtilConMuchosErroresSigueEnElTope(t *testing.T) {
	var ls []string
	for i := 0; i < 500; i++ {
		ls = append(ls, fmt.Sprintf("error: fallo número %d", i))
	}
	got, _ := Util(ls, 40)
	utiles := 0
	for _, l := range got {
		if !strings.HasPrefix(l, "… (") {
			utiles++
		}
	}
	if utiles != 40 {
		t.Fatalf("%d líneas útiles", utiles)
	}
	// La cola (donde está el resumen) siempre entra.
	if !strings.Contains(strings.Join(got, "\n"), "fallo número 499") {
		t.Fatal("falta la última línea")
	}
}

func TestHayFallo(t *testing.T) {
	casos := map[string]bool{
		"--- FAIL: TestX (0.01s)":            true,
		"make: *** [Makefile:3: test] Error": true,
		"Traceback (most recent call last):": true,
		"Tests: 1 failed, 3 passed":          true,
		"npm ERR! code ELIFECYCLE":           true,
		"ok  \tejemplo.com/app\t0.012s":      false,
		"0 errors, 0 warnings":               false,
		"todo bien":                          false,
	}
	for l, quiero := range casos {
		if got := HayFallo([]string{l}); got != quiero {
			t.Errorf("%q: got %v, quería %v", l, got, quiero)
		}
	}
}

func TestLineaTecleada(t *testing.T) {
	casos := map[string]string{
		"make test":               "make test",
		"make test\r\n":           "make test",
		"\x1b[1mmake\x1b[0m test": "make test",
		"make tesx\b\bst":         "make test",
		"  git   status  ":        "git status",
		"ls\x1b[K\r\x1b[Kgit log": "git log",
	}
	for in, quiero := range casos {
		if got := LineaTecleada([]byte(in)); got != quiero {
			t.Errorf("%q: got %q, quería %q", in, got, quiero)
		}
	}
}
