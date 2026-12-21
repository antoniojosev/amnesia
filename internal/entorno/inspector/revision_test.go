package inspector

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Con la respuesta de la app cortada a mitad del cuerpo y un contexto que viene
// del servidor HTTP (como el de POST …/repetir), el proxy aborta con
// panic(http.ErrAbortHandler). Repetir debe devolver una Repeticion, no caerse.
func TestRepetirConRespuestaCortadaNoEntraEnPanico(t *testing.T) {
	var corta atomic.Bool
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !corta.Load() {
			fmt.Fprint(w, "completa")
			return
		}
		w.Header().Set("Content-Length", "100")
		fmt.Fprint(w, "parcial")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler) // el servidor cierra la conexión sin terminar el cuerpo
	})
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/flujo", nil, nil)
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	id := pg.Peticiones[0].ID

	corta.Store(true)
	// Lo que lleva el contexto de una petición atendida por net/http.
	sctx := context.WithValue(ctx, http.ServerContextKey, &http.Server{})
	rep, err := e.insp.Repetir(sctx, "nub-1", id, "", nil)
	if err != nil {
		t.Fatalf("una respuesta cortada no es un error de Repetir: %v", err)
	}
	if rep.Igual || rep.Error == "" || rep.Estado != http.StatusOK || rep.ID == 0 {
		t.Fatalf("debe decir que la respuesta se cortó: %+v", rep)
	}
	if rep.RespCuerpo.Texto != "parcial" {
		t.Fatalf("lo recibido hasta el corte se devuelve: %+v", rep.RespCuerpo)
	}
	// La repetición quedó guardada y marcada como cortada.
	d, err := e.insp.Detalle(ctx, "nub-1", rep.ID)
	if err != nil || d.Error == "" || d.Origen != OrigenRepetida {
		t.Fatalf("%+v %v", d, err)
	}
}

// Un servicio externo es un servidor: sin Origin ni Sec-Fetch-Site. Un
// navegador de otra página (Origin ajeno, «null», same-site, cross-site) no
// escribe en el almacén; el de la propia página del entorno sí.
func TestWebhookReglaDeOrigen(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	enviar := func(cab map[string]string) int {
		t.Helper()
		est, _, _ := e.pedir(t, "POST", "/_amnesia/webhooks/stripe", cab, []byte(`{}`))
		return est
	}
	for nombre, c := range map[string]struct {
		cab map[string]string
		est int
	}{
		"servidor":         {nil, 200},
		"navegador-none":   {map[string]string{"Sec-Fetch-Site": "none"}, 200},
		"mismo-origen":     {map[string]string{"Origin": "http://nub-1.localhost", "Sec-Fetch-Site": "same-origin"}, 200},
		"origen-ajeno":     {map[string]string{"Origin": "http://pagina-ajena.example"}, 403},
		"otra-app-local":   {map[string]string{"Origin": "http://localhost:5173"}, 403},
		"otro-entorno":     {map[string]string{"Origin": "http://nub-2.localhost"}, 403},
		"origen-opaco":     {map[string]string{"Origin": "null"}, 403},
		"origen-ilegible":  {map[string]string{"Origin": "%%"}, 403},
		"mismo-sitio":      {map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		"entre-sitios":     {map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		"origen-ajeno+sfs": {map[string]string{"Origin": "http://pagina-ajena.example", "Sec-Fetch-Site": "cross-site"}, 403},
	} {
		if got := enviar(c.cab); got != c.est {
			t.Errorf("%s: esperaba %d y fue %d", nombre, c.est, got)
		}
	}
	// Lo rechazado no se guarda: solo los 3 aceptados.
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{Origen: OrigenWebhook})
	if len(pg.Peticiones) != 3 {
		t.Fatalf("solo se guardan los aceptados: %d", len(pg.Peticiones))
	}
}

// Los tokens de la consulta no llegan al disco: la ruta se guarda tapada y el
// valor real vive en memoria (como las cabeceras).
func TestLosTokensDeLaConsultaNoLlegaranAlDisco(t *testing.T) {
	var (
		mu    sync.Mutex
		vista string
	)
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		vista = r.URL.RawQuery
		mu.Unlock()
		fmt.Fprint(w, "ok") // no repite lo recibido: si no, llegaría al disco por el cuerpo
	})
	visto := func() string { mu.Lock(); defer mu.Unlock(); return vista }
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/api/yo?x=1&access_token=tok-secreto-7Q&api_key=clave-8R", nil, nil)
	e.pedir(t, "POST", "/_amnesia/webhooks/stripe?token=tok-webhook-9S&evento=pago", nil, []byte(`{}`))
	if err := e.insp.Vaciar(ctx); err != nil {
		t.Fatal(err)
	}
	disco := leerArchivosDelAlmacen(t, e.ruta)
	for _, s := range []string{"tok-secreto-7Q", "clave-8R", "tok-webhook-9S"} {
		if strings.Contains(disco, s) {
			t.Fatalf("el secreto %q de la consulta llegó al disco", s)
		}
	}
	if !strings.Contains(disco, "/api/yo") {
		t.Fatal("la prueba debería ver lo escrito en el WAL")
	}
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{Origen: OrigenProxy})
	id := pg.Peticiones[0].ID
	if !strings.Contains(pg.Peticiones[0].Ruta, "x=1") || strings.Contains(pg.Peticiones[0].Ruta, "tok-secreto") {
		t.Fatalf("la lista muestra la consulta tapada: %q", pg.Peticiones[0].Ruta)
	}
	if d, _ := e.insp.Detalle(ctx, "nub-1", id); len(d.ConsultaSinValor) != 0 {
		t.Fatalf("con el daemon vivo los valores están: %v", d.ConsultaSinValor)
	}

	// Con el daemon vivo, repetir manda la consulta real.
	rep, err := e.insp.Repetir(ctx, "nub-1", id, "", nil)
	if err != nil || !rep.Igual || len(rep.ConsultaOmitida) != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	if q, _ := url.ParseQuery(visto()); q.Get("access_token") != "tok-secreto-7Q" || q.Get("api_key") != "clave-8R" || q.Get("x") != "1" {
		t.Fatalf("la app debe recibir los valores reales: %q", visto())
	}
	if err := e.insp.Cerrar(); err != nil {
		t.Fatal(err)
	}

	// Tras un «reinicio» el valor ya no existe: se dice y no se envía la máscara.
	e2 := montar(t, app, Config{Ruta: e.ruta})
	d, err := e2.insp.Detalle(ctx, "nub-1", id)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(d.ConsultaSinValor, ",") != "access_token,api_key" {
		t.Fatalf("Detalle debe avisar de lo que falta: %v", d.ConsultaSinValor)
	}
	rep, err = e2.insp.Repetir(ctx, "nub-1", id, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(rep.ConsultaOmitida, ",") != "access_token,api_key" {
		t.Fatalf("debe decir qué omitió: %v", rep.ConsultaOmitida)
	}
	if visto() != "x=1" {
		t.Fatalf("la app solo recibe lo que no es secreto: %q", visto())
	}
}

func TestSepararYQuitarRutaEnmascarada(t *testing.T) {
	pub, real := separarRuta("/a?x=1&token=abc")
	if pub != "/a?x=1&token="+url.QueryEscape(mascara) || real != "/a?x=1&token=abc" {
		t.Fatalf("%q %q", pub, real)
	}
	if pub, real := separarRuta("/a?x=1"); pub != "/a?x=1" || real != "" {
		t.Fatalf("sin secretos no hay nada que recordar: %q %q", pub, real)
	}
	for ruta, quiero := range map[string]string{
		"/a?x=1&token=" + url.QueryEscape(mascara): "/a?x=1",
		"/a?token=" + url.QueryEscape(mascara):     "/a",
		"/a?x=1":                                   "/a?x=1",
		"/a":                                       "/a",
	} {
		if got, _ := quitarEnmascarados(ruta); got != quiero {
			t.Errorf("%q: esperaba %q y fue %q", ruta, quiero, got)
		}
	}
}

// Config.Ahora gobierna la hora de lo guardado y la de la poda.
func TestConfigAhoraGobiernaHoraYPoda(t *testing.T) {
	var (
		mu  sync.Mutex
		hoy = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	)
	reloj := func() time.Time { mu.Lock(); defer mu.Unlock(); return hoy }
	avanzar := func(d time.Duration) { mu.Lock(); hoy = hoy.Add(d); mu.Unlock() }
	e := montar(t, eco(), Config{MaxFilas: 2, EntrePodas: time.Hour, Ahora: reloj})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)

	e.pedir(t, "GET", "/0", nil, nil) // primera poda del entorno
	for _, r := range []string{"/1", "/2", "/3"} {
		e.pedir(t, "GET", r, nil, nil)
	}
	e.pedir(t, "POST", "/_amnesia/webhooks/w", nil, []byte(`{}`))
	st, err := e.insp.Estado(ctx, "nub-1")
	if err != nil || st.Total != 5 {
		t.Fatalf("dentro de EntrePodas (según Ahora) la poda espera: %+v %v", st, err)
	}
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	for _, p := range pg.Peticiones {
		if !p.Hora.Equal(hoy) {
			t.Fatalf("la hora guardada es la de Ahora: %v", p.Hora)
		}
	}
	avanzar(2 * time.Hour)
	e.pedir(t, "GET", "/4", nil, nil)
	if st, err := e.insp.Estado(ctx, "nub-1"); err != nil || st.Total != 2 {
		t.Fatalf("vencido EntrePodas (según Ahora) se poda al topo: %+v %v", st, err)
	}
}

// Si la app responde 101 pero cambia a un protocolo distinto del pedido, el
// ReverseProxy llama al ErrorHandler (Fallo) cuando el registro ya se encoló.
// Fallo no debe tocar un registro que el escritor ya puede estar leyendo (carrera
// de datos con -race) ni cambiar el 101 ya anotado.
func TestUpgradeFallidoNoTocaElRegistroEncolado(t *testing.T) {
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, bw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprint(bw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: otro\r\nConnection: Upgrade\r\n\r\n")
		bw.Flush()
	})
	e := montar(t, app, Config{})
	ctx := contexto(t)
	if err := e.insp.Activar(ctx, "nub-1", true); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 20; n++ {
		c, err := net.Dial("tcp", e.dir)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(c, "GET /ws HTTP/1.1\r\nHost: nub-1.localhost\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		// El proxy contesta 502 (el protocolo no es el pedido) o cierra sin más.
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if resp, err := http.ReadResponse(bufio.NewReader(c), nil); err == nil {
			resp.Body.Close()
		}
		c.Close()
	}
	// Vaciar espera a que el escritor haya guardado lo encolado.
	pg, err := e.insp.Listar(ctx, "nub-1", Filtro{})
	if err != nil {
		t.Fatal(err)
	}
	if len(pg.Peticiones) != 20 {
		t.Fatalf("se esperaban 20 registros: %d", len(pg.Peticiones))
	}
	for _, p := range pg.Peticiones {
		if p.Estado != http.StatusSwitchingProtocols || p.Error != "" {
			t.Fatalf("el registro de un upgrade queda con el 101 del apretón: %+v", p)
		}
	}
}

// Con un contexto que vence antes de que la app mande las cabeceras, Repetir
// dice que la app no respondió a tiempo (504 y Error), no un 200 con un 502
// del manejador de errores del proxy.
func TestRepetirConContextoCortoDice504(t *testing.T) {
	var lenta atomic.Bool
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if lenta.Load() {
			select {
			case <-time.After(1500 * time.Millisecond):
			case <-r.Context().Done():
			}
		}
		fmt.Fprint(w, "ok")
	})
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/lenta", nil, nil)
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	id := pg.Peticiones[0].ID

	lenta.Store(true)
	corto, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	rep, err := e.insp.Repetir(corto, "nub-1", id, "", nil)
	if err != nil {
		t.Fatalf("no responder a tiempo no es un error de Repetir: %v", err)
	}
	if rep.Estado != http.StatusGatewayTimeout || rep.Igual || rep.Error == "" || rep.ID == 0 {
		t.Fatalf("debe decir que la app no respondió a tiempo: %+v", rep)
	}
	if strings.Contains(rep.RespCuerpo.Texto, "no responde en su puerto") {
		t.Fatalf("el texto del proxy engaña: %q", rep.RespCuerpo.Texto)
	}
}
