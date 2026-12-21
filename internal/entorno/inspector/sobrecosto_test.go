package inspector

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

// presupuestoSobrecosto es lo que el inspector activo puede sumar a una
// petición del proxy (criterio de E2.2).
const presupuestoSobrecosto = 2 * time.Millisecond

// descarte es un ResponseWriter que no guarda nada: el benchmark mide al proxy,
// no a quien recibe.
type descarte struct{ cab http.Header }

func (d *descarte) Header() http.Header         { return d.cab }
func (d *descarte) WriteHeader(int)             {}
func (d *descarte) Write(p []byte) (int, error) { return len(p), nil }

// proxiesDeMedida arma dos proxies hacia la misma app: uno sin inspector y otro
// con el inspector activo (archivo real, escritor real).
func proxiesDeMedida(tb testing.TB, tamCuerpo int) (sin, con *puertos.Proxy, insp *Inspector) {
	tb.Helper()
	cuerpo := bytes.Repeat([]byte("x"), tamCuerpo)
	puerto := appDe(tb, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(cuerpo)
	}))
	dest := []puertos.Destinos{puertos.DestinosFunc(func(slug string) (int, bool) { return puerto, slug == "nub-1" })}
	insp, err := Abrir(Config{Ruta: filepath.Join(tb.TempDir(), "bench.db")})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { insp.Cerrar() })
	if err := insp.Activar(contexto(tb), "nub-1", true); err != nil {
		tb.Fatal(err)
	}
	return &puertos.Proxy{Destinos: dest}, &puertos.Proxy{Destinos: dest, Inspeccion: insp}, insp
}

// peticion lanza una petición POST con cuerpo por el proxy.
func peticion(px *puertos.Proxy, cuerpo []byte) {
	req := httptest.NewRequest("POST", "http://nub-1.localhost/api/items?x=1", bytes.NewReader(cuerpo))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer x")
	px.ServeHTTP(&descarte{cab: http.Header{}}, req)
}

// TestSobrecostoDelInspectorMenorA2ms mide lo que suma el inspector activo a
// cada petición (cuerpos típicos de una API: 4 KB de ida y de vuelta), con el
// escritor SQLite trabajando de verdad, y exige que sea menor de 2 ms. Alterna
// proxy sin y con inspector para que la deriva de la máquina afecte a ambos.
func TestSobrecostoDelInspectorMenorA2ms(t *testing.T) {
	if testing.Short() {
		t.Skip("benchmark de presupuesto: se omite con -short")
	}
	sin, con, insp := proxiesDeMedida(t, 4<<10)
	cuerpo := []byte(strings.Repeat("y", 4<<10))
	const rondas, porRonda = 7, 400
	for range 200 { // calentamiento: conexiones y caches
		peticion(sin, cuerpo)
		peticion(con, cuerpo)
	}
	medir := func(px *puertos.Proxy) time.Duration {
		ini := time.Now()
		for range porRonda {
			peticion(px, cuerpo)
		}
		return time.Since(ini) / porRonda
	}
	var ts, tc []time.Duration
	for range rondas {
		ts = append(ts, medir(sin))
		tc = append(tc, medir(con))
	}
	slices.Sort(ts)
	slices.Sort(tc)
	sobre := tc[rondas/2] - ts[rondas/2]
	t.Logf("por petición: sin inspector %v, con inspector %v, sobrecosto %v (presupuesto %v)", ts[rondas/2], tc[rondas/2], sobre, presupuestoSobrecosto)
	if sobre >= presupuestoSobrecosto {
		t.Fatalf("el inspector suma %v por petición; el presupuesto es %v", sobre, presupuestoSobrecosto)
	}
	// Y nada se perdió por la cola: si no, el presupuesto podría pasar descartando registros.
	st, err := insp.Estado(contexto(t), "nub-1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Perdidas != 0 {
		t.Fatalf("la cola descartó %d registros durante la medición", st.Perdidas)
	}
	// La ráfaga pasó del tope por entorno: la poda diferida lo deja dentro.
	guardadas := st.Total
	fin := time.Now().Add(3 * EntrePodasPorDefecto)
	for st.Total > MaxFilasPorEntorno && time.Now().Before(fin) {
		time.Sleep(20 * time.Millisecond)
		if st, err = insp.Estado(contexto(t), "nub-1"); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("guardadas %d, tras la poda %d (tope por entorno %d), perdidas %d", guardadas, st.Total, MaxFilasPorEntorno, st.Perdidas)
	if st.Total > MaxFilasPorEntorno {
		t.Fatalf("pasado el plazo de poda quedan %d peticiones; el tope es %d", st.Total, MaxFilasPorEntorno)
	}
}

func benchmarkProxy(b *testing.B, tam int, inspector bool) {
	sin, con, _ := proxiesDeMedida(b, tam)
	px := sin
	if inspector {
		px = con
	}
	cuerpo := []byte(strings.Repeat("y", tam))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		peticion(px, cuerpo)
	}
}

func BenchmarkProxySinInspector4KB(b *testing.B)   { benchmarkProxy(b, 4<<10, false) }
func BenchmarkProxyConInspector4KB(b *testing.B)   { benchmarkProxy(b, 4<<10, true) }
func BenchmarkProxySinInspector256KB(b *testing.B) { benchmarkProxy(b, 256<<10, false) }
func BenchmarkProxyConInspector256KB(b *testing.B) { benchmarkProxy(b, 256<<10, true) }
