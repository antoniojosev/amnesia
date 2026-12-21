// Package tltest ayuda a las pruebas que quieren un trapline de verdad: halla
// o compila su binario y le manda errores como lo haría un SDK de Sentry.
package tltest

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Binario devuelve un binario de trapline de verdad, o salta la prueba:
//  1. TRAPLINE_BIN, si apunta a uno;
//  2. el del PATH;
//  3. el repo de trapline como carpeta hermana (errtrack, en este árbol de
//     trabajo), compilado con `go build`; se busca como hermano del repo y de
//     cada uno de sus ancestros cercanos (así vale también desde un worktree).
//
// Es la prueba que demuestra que el contrato que amnesia usa (los tres flags,
// setup, tokens, proyectos, errores sin resolver) es el del binario real y no
// solo el del fake.
func Binario(t testing.TB) string {
	t.Helper()
	if p := os.Getenv("TRAPLINE_BIN"); p != "" {
		return p
	}
	if p, err := exec.LookPath("trapline"); err == nil {
		return p
	}
	raiz, err := os.Getwd()
	if err != nil {
		t.Skip("sin directorio de trabajo")
	}
	for range 6 {
		for _, nombre := range []string{"errtrack", "trapline"} {
			dir := filepath.Join(filepath.Dir(raiz), nombre)
			mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
			if err != nil || !strings.Contains(string(mod), "module github.com/antoniojosev/trapline") {
				continue
			}
			if _, err := exec.LookPath("go"); err != nil {
				t.Skip("hay un repo de trapline pero no hay go para compilarlo")
			}
			bin := filepath.Join(t.TempDir(), "trapline")
			cmd := exec.Command("go", "build", "-o", bin, "./cmd/trapline")
			cmd.Dir = dir
			if salida, err := cmd.CombinedOutput(); err != nil {
				t.Skipf("no se pudo compilar trapline de %s: %v\n%s", dir, err, salida)
			}
			return bin
		}
		raiz = filepath.Dir(raiz)
	}
	t.Skip("no hay un binario de trapline (TRAPLINE_BIN, PATH o ../errtrack); la prueba con el fake cubre el contrato")
	return ""
}

// EnviarError manda a un DSN un error como lo haría un SDK de Sentry.
func EnviarError(t testing.TB, dsn, titulo string) {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil || u.User == nil {
		t.Fatalf("DSN inesperado")
	}
	clave := u.User.Username()
	proyecto := strings.TrimPrefix(u.Path, "/")
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	evento := fmt.Sprintf(`{"event_id":"%s","timestamp":"%s","platform":"go","level":"fatal","exception":{"values":[{"type":"panic","value":%q}]}}`,
		hex.EncodeToString(id), time.Now().UTC().Format(time.RFC3339), titulo)
	cuerpo := fmt.Sprintf("{\"dsn\":%q}\n{\"type\":\"event\",\"length\":%d}\n%s\n", dsn, len(evento), evento)
	req, _ := http.NewRequest(http.MethodPost, u.Scheme+"://"+u.Host+"/api/"+proyecto+"/envelope/", bytes.NewReader([]byte(cuerpo)))
	req.Header.Set("X-Sentry-Auth", "Sentry sentry_version=7, sentry_key="+clave)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("enviar el error: %v", err)
	}
	res.Body.Close()
	if res.StatusCode/100 != 2 {
		t.Fatalf("trapline rechazó el error: %d", res.StatusCode)
	}
}
