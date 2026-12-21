package engram

import (
	"strings"
	"testing"
	"time"
)

func TestLeerFixture(t *testing.T) {
	e, err := LeerArchivo("testdata/export-reducido.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Sesiones) != 6 || len(e.Observaciones) != 14 || len(e.Prompts) != 11 {
		t.Fatalf("cuentas: %d sesiones, %d observaciones, %d prompts", len(e.Sesiones), len(e.Observaciones), len(e.Prompts))
	}
	o := e.Observaciones[0]
	if o.Tipo != "decision" || o.Tema() != "pagos/webhook" || o.ProyectoDe() != "mi-proyecto" || o.Borrada() || !strings.HasPrefix(o.Clave(), "obs-") {
		t.Fatalf("primera observación: %+v", o)
	}
	if !e.Observaciones[9].Borrada() {
		t.Fatal("la décima está borrada")
	}
	if e.Observaciones[13].ProyectoDe() != "" {
		t.Fatal("la última no tiene proyecto")
	}
	if e.Sesiones[0].Fin == "" || e.Sesiones[1].Fin != "" {
		t.Fatalf("fines de sesión: %+v %+v", e.Sesiones[0], e.Sesiones[1])
	}
}

func TestLeerRechazaLoQueNoEsUnExport(t *testing.T) {
	for nombre, entrada := range map[string]string{
		"vacío": "", "no json": "hola", "arreglo": "[1,2]", "objeto ajeno": `{"a":1}`,
	} {
		if _, err := Leer(strings.NewReader(entrada)); err == nil {
			t.Errorf("%s: debía fallar", nombre)
		}
	}
	if _, err := Leer(strings.NewReader(`{"sessions":[],"observations":[],"prompts":[]}`)); err != nil {
		t.Fatalf("un export vacío es válido: %v", err)
	}
}

func TestClaveSinSyncID(t *testing.T) {
	if k := (Observacion{ID: 7}).Clave(); k != "id-7" {
		t.Fatalf("clave: %q", k)
	}
}

func TestFecha(t *testing.T) {
	for entrada, quiero := range map[string]time.Time{
		"2026-07-22 22:30:14":  time.Date(2026, 7, 22, 22, 30, 14, 0, time.UTC),
		"2026-07-22T22:30:14Z": time.Date(2026, 7, 22, 22, 30, 14, 0, time.UTC),
		"2026-07-22":           time.Date(2026, 7, 22, 0, 0, 0, 0, time.UTC),
	} {
		if got, ok := Fecha(entrada); !ok || !got.Equal(quiero) {
			t.Errorf("%q: %v %v", entrada, got, ok)
		}
	}
	for _, mala := range []string{"", "  ", "ayer"} {
		if _, ok := Fecha(mala); ok {
			t.Errorf("%q no es una fecha", mala)
		}
	}
}
