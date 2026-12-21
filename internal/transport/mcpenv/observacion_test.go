package mcpenv

import (
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/entorno/logs"
)

// Un hueco en la lectura «desde» se le dice al agente: si no, creería que lo que
// lee es continuo con lo que ya vio.
func TestFormatoLogsAvisaDelHueco(t *testing.T) {
	r := app.RespuestaLogs{
		Lineas: []logs.Linea{{Seq: 40, Miembro: "api", Texto: "hola"}},
		Ultimo: 40, Primero: 40, Hueco: true,
	}
	txt := formatoLogs(r)
	if !strings.Contains(txt, "faltan líneas") || !strings.Contains(txt, "40") {
		t.Fatalf("no avisa del hueco: %q", txt)
	}
	r.Hueco = false
	if strings.Contains(formatoLogs(r), "faltan líneas") {
		t.Fatal("avisa de un hueco que no hay")
	}
}
