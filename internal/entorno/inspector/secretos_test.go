package inspector

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// leerArchivosDelAlmacen devuelve lo que hay en disco del almacén: la base y su
// WAL (donde está lo recién escrito).
func leerArchivosDelAlmacen(t *testing.T, ruta string) string {
	t.Helper()
	var todo strings.Builder
	for _, suf := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(ruta + suf)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		todo.Write(b)
	}
	return todo.String()
}

// Política del repo: un secreto nunca se guarda. Los valores de las cabeceras
// sensibles no llegan al archivo (ni a su WAL), ni de la petición ni de la
// respuesta; los webhooks tampoco.
func TestLosValoresSensiblesNoLlegaranAlDisco(t *testing.T) {
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sesion", Value: "galleta-de-respuesta-9X"})
		w.WriteHeader(http.StatusNoContent)
	})
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/privado", map[string]string{
		"Authorization":    "Bearer jwt-secreto-1A",
		"Cookie":           "sid=galleta-de-peticion-2B",
		"X-Api-Key":        "clave-3C",
		"Stripe-Signature": "t=1,v1=firma-4D",
	}, nil)
	e.pedir(t, "POST", "/_amnesia/webhooks/stripe", map[string]string{"Stripe-Signature": "t=1,v1=firma-webhook-5E"}, []byte(`{}`))
	if err := e.insp.Vaciar(ctx); err != nil {
		t.Fatal(err)
	}
	disco := leerArchivosDelAlmacen(t, e.ruta)
	for _, secreto := range []string{"jwt-secreto-1A", "galleta-de-peticion-2B", "clave-3C", "firma-4D", "galleta-de-respuesta-9X", "firma-webhook-5E"} {
		if strings.Contains(disco, secreto) {
			t.Fatalf("el secreto %q llegó al disco", secreto)
		}
	}
	if !strings.Contains(disco, "/privado") {
		t.Fatal("la prueba debería ver lo escrito en el WAL")
	}
	// Lo que no es secreto sí se guarda.
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	if len(pg.Peticiones) != 2 {
		t.Fatalf("%+v", pg.Peticiones)
	}
}

// Tras reiniciar el daemon los valores sensibles ya no existen: Detalle lo dice,
// Repetir envía sin esas cabeceras y lo avisa, y la persona puede aportarlas.
func TestRepetirTrasReiniciarOmiteLosSecretosYAceptaLosAportados(t *testing.T) {
	// La app no repite lo que recibe en la respuesta (si no, el valor llegaría al
	// disco por el cuerpo guardado): lo anota aparte.
	var visto atomic.Value
	visto.Store("")
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visto.Store(r.Header.Get("Authorization"))
		fmt.Fprint(w, "ok")
	})
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/api/yo", map[string]string{"Authorization": "Bearer viejo", "X-Trace": "t1"}, nil)
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	id := pg.Peticiones[0].ID
	if d, _ := e.insp.Detalle(ctx, "nub-1", id); len(d.SinValor) != 0 {
		t.Fatalf("con el daemon vivo los valores están: %v", d.SinValor)
	}
	// Con el daemon vivo, repetir manda el valor real.
	if rep, err := e.insp.Repetir(ctx, "nub-1", id, "", nil); err != nil || !rep.Igual || visto.Load() != "Bearer viejo" {
		t.Fatalf("repetir con el daemon vivo: %+v %v %q", rep, err, visto.Load())
	}
	if err := e.insp.Cerrar(); err != nil {
		t.Fatal(err)
	}

	e2 := montar(t, app, Config{Ruta: e.ruta}) // «reinicio»: mismo archivo, memoria nueva
	d, err := e2.insp.Detalle(ctx, "nub-1", id)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.SinValor) != 1 || d.SinValor[0] != "Authorization" || d.ReqCabeceras.Get("Authorization") != "Bearer "+mascara {
		t.Fatalf("Detalle debe avisar de lo que falta: %+v %v", d.SinValor, d.ReqCabeceras)
	}

	rep, err := e2.insp.Repetir(ctx, "nub-1", id, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.CabecerasOmitidas) != 1 || rep.CabecerasOmitidas[0] != "Authorization" {
		t.Fatalf("debe decir qué omitió: %v", rep.CabecerasOmitidas)
	}
	if visto.Load() != "" {
		t.Fatalf("no debe mandarse ni el valor tapado ni el viejo: %q", visto.Load())
	}

	rep, err = e2.insp.Repetir(ctx, "nub-1", id, "", map[string]string{"authorization": "Bearer nuevo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.CabecerasOmitidas) != 0 || visto.Load() != "Bearer nuevo" {
		t.Fatalf("lo aportado se envía: %v %q", rep.CabecerasOmitidas, visto.Load())
	}
	// Lo aportado tampoco se persiste.
	if err := e2.insp.Vaciar(ctx); err != nil {
		t.Fatal(err)
	}
	disco := leerArchivosDelAlmacen(t, e.ruta)
	if strings.Contains(disco, "Bearer nuevo") || strings.Contains(disco, "Bearer viejo") {
		t.Fatal("un valor sensible llegó al disco")
	}
}

func TestLimpiarSueltaLosSecretosEnMemoria(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/a", map[string]string{"Authorization": "Bearer x"}, nil)
	_ = e.insp.Vaciar(ctx)
	if len(e.insp.secretos.por) != 1 {
		t.Fatalf("hay un secreto recordado: %d", len(e.insp.secretos.por))
	}
	if _, err := e.insp.Limpiar(ctx, "nub-1"); err != nil {
		t.Fatal(err)
	}
	if len(e.insp.secretos.por) != 0 || len(e.insp.secretos.orden) != 0 {
		t.Fatalf("Limpiar suelta los secretos: %d %d", len(e.insp.secretos.por), len(e.insp.secretos.orden))
	}
}

func TestSecretosAcotadosEnMemoria(t *testing.T) {
	s := nuevosSecretos()
	for id := int64(1); id <= maxSecretos+50; id++ {
		s.guardar(id, "nub-1", http.Header{"Authorization": {"x"}}, "")
	}
	if len(s.por) != maxSecretos || s.de("nub-1", 1) != nil || s.de("nub-1", maxSecretos+50) == nil {
		t.Fatalf("se recuerdan solo las más recientes: %d", len(s.por))
	}
	if s.de("otro", maxSecretos+50) != nil {
		t.Fatal("un secreto solo se entrega a su entorno")
	}
}

func TestCabecerasAportadasInvalidas(t *testing.T) {
	for nombre, m := range map[string]map[string]string{
		"nombre con salto":   {"X-A\r\nB": "v"},
		"nombre vacío":       {"": "v"},
		"valor con salto":    {"X-A": "v\r\nX-B: w"},
		"valor enorme":       {"X-A": strings.Repeat("a", maxValorCabecera+1)},
		"nombre con espacio": {"X A": "v"},
	} {
		if _, err := cabecerasAportadas(m); !errors.Is(err, ErrPeticion) {
			t.Errorf("%s: debería rechazarse: %v", nombre, err)
		}
	}
	muchas := map[string]string{}
	for i := range maxCabecerasAportadas + 1 {
		muchas["X-H"+strings.Repeat("a", i)] = "v"
	}
	if _, err := cabecerasAportadas(muchas); !errors.Is(err, ErrPeticion) {
		t.Errorf("demasiadas cabeceras: %v", err)
	}
	if h, err := cabecerasAportadas(map[string]string{"authorization": "Bearer z"}); err != nil || h.Get("Authorization") != "Bearer z" {
		t.Errorf("una cabecera normal pasa y se canoniza: %v %v", h, err)
	}
}

// Los números ya entregados no se reutilizan, aunque se borre todo y se reinicie.
func TestLosNumerosNoSeReutilizanTrasLimpiarYReiniciar(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "inspector.db")
	e := montar(t, eco(), Config{Ruta: ruta})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	for range 3 {
		e.pedir(t, "GET", "/a", nil, nil)
	}
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	ultimo := pg.Peticiones[0].ID
	if _, err := e.insp.Limpiar(ctx, "nub-1"); err != nil {
		t.Fatal(err)
	}
	if err := e.insp.Cerrar(); err != nil {
		t.Fatal(err)
	}

	e2 := montar(t, eco(), Config{Ruta: ruta})
	e2.pedir(t, "GET", "/b", nil, nil)
	pg, _ = e2.insp.Listar(ctx, "nub-1", Filtro{})
	if len(pg.Peticiones) != 1 || pg.Peticiones[0].ID <= ultimo {
		t.Fatalf("el número nuevo debe ser mayor que %d: %+v", ultimo, pg.Peticiones)
	}
}

func TestDestinoDeRepeticion(t *testing.T) {
	for _, c := range []struct {
		nombre, hostOrig, rutaApp, host, ruta string
	}{
		{"por host con puerto", "nub-1.localhost:9810", "/a?x=1", "nub-1.localhost:9810", "/a?x=1"},
		{"por host sin puerto", "nub-1.localhost", "/a", "nub-1.localhost", "/a"},
		{"por prefijo con IP", "127.0.0.1:9810", "/api/x", "127.0.0.1:9810", "/e/nub-1/api/x"},
		{"por prefijo con localhost", "localhost:9810", "/", "localhost:9810", "/e/nub-1/"},
		{"por prefijo con IPv6", "[::1]:9810", "/a?b=c", "[::1]:9810", "/e/nub-1/a?b=c"},
		{"por prefijo con otro nombre", "amnesia.example:9810", "/a", "amnesia.example:9810", "/e/nub-1/a"},
		{"host sin dato", "", "/a", "nub-1.localhost", "/a"},
		// Un *.localhost que no es el del entorno no se copia: el proxy lo mandaría a otro entorno.
		{"otro *.localhost", "nub-2.localhost:9810", "/a", "nub-1.localhost:9810", "/a"},
	} {
		host, ruta := destinoDeRepeticion("nub-1", c.hostOrig, c.rutaApp)
		if host != c.host || ruta != c.ruta {
			t.Errorf("%s: %q %q, quiero %q %q", c.nombre, host, ruta, c.host, c.ruta)
		}
	}
}

// Una petición que llegó por el prefijo /e/<slug>/ se repite por el prefijo y la
// app ve lo mismo que la primera vez: el mismo Host y el mismo X-Forwarded-Prefix.
func TestRepetirPorPrefijoDaLaMismaRespuesta(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	req, err := http.NewRequest("POST", "http://"+e.dir+"/e/nub-1/api/x?y=2", strings.NewReader(`{"k":1}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer via-prefijo")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	if len(pg.Peticiones) != 1 || pg.Peticiones[0].Ruta != "/api/x?y=2" || pg.Peticiones[0].Host != e.dir {
		t.Fatalf("la original: %+v", pg.Peticiones)
	}
	rep, err := e.insp.Repetir(ctx, "nub-1", pg.Peticiones[0].ID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Igual {
		t.Fatalf("repetir por prefijo debe dar la misma respuesta: %+v %q", rep, rep.RespCuerpo.Texto)
	}
	for _, quiero := range []string{"host=" + e.dir, "prefix=/e/nub-1", "auth=Bearer via-prefijo", `body={"k":1}`, "POST /api/x?y=2"} {
		if !strings.Contains(rep.RespCuerpo.Texto, quiero) {
			t.Errorf("la app debió ver %q: %q", quiero, rep.RespCuerpo.Texto)
		}
	}
	// La repetición quedó guardada con la misma ruta de la app (sin el prefijo).
	d, err := e.insp.Detalle(ctx, "nub-1", rep.ID)
	if err != nil || d.Ruta != "/api/x?y=2" || d.Host != e.dir || d.Origen != OrigenRepetida {
		t.Fatalf("%+v %v", d, err)
	}
}
