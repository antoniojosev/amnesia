package canalapi_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/antoniojosev/amnesia/internal/pty"
)

// envServirE2E activa TestServidorParaE2EDeLaInterfaz.
const envServirE2E = "AMNESIA_E2E_SERVE"

// TestServidorParaE2EDeLaInterfaz NO es una prueba: es el daemon de prueba que usa el e2e de
// Chromium de «Mandar a…» (web/e2e/mandar.test.mjs). Levanta el mismo mundo que los e2e de este
// paquete (rutas reales de terminales, sesiones, canal y hooks, con un claude falso en las
// sesiones y una terminal real con un `make test` que falla), imprime una línea
// «AMNESIA_E2E_READY {json}» con su URL y los ids, y sigue sirviendo hasta que su entrada estándar
// se cierra (el e2e la cierra al terminar o, si muere, el sistema). Sin AMNESIA_E2E_SERVE=1 se salta.
func TestServidorParaE2EDeLaInterfaz(t *testing.T) {
	if os.Getenv(envServirE2E) != "1" {
		t.Skip("es el daemon de prueba del e2e de Chromium; se activa con " + envServirE2E + "=1")
	}
	m := nuevoE2E(t)
	s1 := m.sesion("personal", "LS-001")
	s2 := m.sesion("personal", "LS-002")
	ajena := m.sesion("otro", "OT-001")
	m.terminalMake("sh-1", filepath.Join(m.raiz1, "app"), pty.Opciones{})

	srv := httptest.NewServer(m.mux)
	defer srv.Close()
	info, _ := json.Marshal(map[string]string{"url": srv.URL, "terminal": "sh-1", "sesion": s1, "otra": s2, "ajena": ajena})
	fmt.Printf("AMNESIA_E2E_READY %s\n", info)

	// Hasta que quien nos lanzó cierre la entrada (o muera).
	for sc := bufio.NewScanner(os.Stdin); sc.Scan(); {
	}
}
