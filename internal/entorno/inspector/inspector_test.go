package inspector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

// entornoDePrueba junta una app de loopback, el proxy del daemon con el inspector
// y un servidor que los monta como lo hace el daemon.
type entornoDePrueba struct {
	insp  *Inspector
	proxy *puertos.Proxy
	dir   string // dirección del servidor del proxy
	ruta  string // archivo SQLite
}

func appDe(t testing.TB, h http.Handler) int {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.Listener.Addr().(*net.TCPAddr).Port
}

func montar(t testing.TB, h http.Handler, cfg Config) *entornoDePrueba {
	t.Helper()
	if cfg.Ruta == "" {
		cfg.Ruta = filepath.Join(t.TempDir(), "inspector.db")
	}
	insp, err := Abrir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { insp.Cerrar() })
	puerto := appDe(t, h)
	px := &puertos.Proxy{
		Destinos:   []puertos.Destinos{puertos.DestinosFunc(func(slug string) (int, bool) { return puerto, slug == "nub-1" })},
		Inspeccion: insp,
	}
	insp.Proxy = px
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if px.Atiende(r) {
			px.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return &entornoDePrueba{insp: insp, proxy: px, dir: srv.Listener.Addr().String(), ruta: cfg.Ruta}
}

// pedir hace una petición al proxy por host (nub-1.localhost) y devuelve estado y cuerpo.
func (e *entornoDePrueba) pedir(t testing.TB, metodo, ruta string, cab map[string]string, cuerpo []byte) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(metodo, "http://"+e.dir+ruta, bytes.NewReader(cuerpo))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "nub-1.localhost"
	for k, v := range cab {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("leyendo la respuesta (%d bytes leídos, Content-Length %d): %v", len(b), resp.ContentLength, err)
	}
	return resp.StatusCode, resp.Header, b
}

func eco() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("X-App", "eco")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, "%s %s host=%s body=%s auth=%s prefix=%s", r.Method, r.URL.RequestURI(), r.Host, b, r.Header.Get("Authorization"), r.Header.Get("X-Forwarded-Prefix"))
	})
}

func contexto(t testing.TB) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestInactivoNoGuardaNada(t *testing.T) {
	e := montar(t, eco(), Config{})
	e.pedir(t, "GET", "/hola", nil, nil)
	pg, err := e.insp.Listar(contexto(t), "nub-1", Filtro{})
	if err != nil {
		t.Fatal(err)
	}
	if len(pg.Peticiones) != 0 {
		t.Fatalf("con el inspector apagado no se guarda nada: %+v", pg.Peticiones)
	}
}

func TestGuardaPeticionYRespuesta(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	if err := e.insp.Activar(ctx, "nub-1", true); err != nil {
		t.Fatal(err)
	}
	est, hdr, cuerpo := e.pedir(t, "POST", "/api/items?x=1&token=secreto", map[string]string{
		"Authorization": "Bearer abc.def", "Content-Type": "application/json", "Cookie": "sid=1234",
	}, []byte(`{"a":1}`))
	if est != 201 || hdr.Get("X-App") != "eco" || !strings.Contains(string(cuerpo), `body={"a":1}`) {
		t.Fatalf("la respuesta debe llegar intacta: %d %v %s", est, hdr, cuerpo)
	}
	e.pedir(t, "GET", "/dos", nil, nil)

	pg, err := e.insp.Listar(ctx, "nub-1", Filtro{})
	if err != nil {
		t.Fatal(err)
	}
	if len(pg.Peticiones) != 2 {
		t.Fatalf("se esperaban 2 peticiones: %+v", pg.Peticiones)
	}
	if pg.Peticiones[0].Ruta != "/dos" || pg.Peticiones[1].Metodo != "POST" {
		t.Fatalf("de la más reciente a la más vieja: %+v", pg.Peticiones)
	}
	post := pg.Peticiones[1]
	if post.Estado != 201 || post.Origen != OrigenProxy || post.ReqTam != 7 {
		t.Fatalf("resumen: %+v", post)
	}
	if !strings.Contains(post.Ruta, "x=1") || strings.Contains(post.Ruta, "secreto") {
		t.Fatalf("el token de la consulta debe salir tapado: %q", post.Ruta)
	}

	d, err := e.insp.Detalle(ctx, "nub-1", post.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.ReqCuerpo.Texto != `{"a":1}` || !strings.Contains(d.RespCuerpo.Texto, "POST /api/items") {
		t.Fatalf("cuerpos: req=%+v resp=%+v", d.ReqCuerpo, d.RespCuerpo)
	}
	if d.ReqCabeceras.Get("Authorization") != "Bearer "+mascara || d.ReqCabeceras.Get("Cookie") != mascara {
		t.Fatalf("las cabeceras sensibles salen tapadas: %v", d.ReqCabeceras)
	}
	if d.ReqCabeceras.Get("Content-Type") != "application/json" || d.RespCabeceras.Get("X-App") != "eco" {
		t.Fatalf("el resto de cabeceras sale tal cual: %v %v", d.ReqCabeceras, d.RespCabeceras)
	}
	if !d.Repetible {
		t.Fatal("debería ser repetible")
	}
	// Los valores reales no están en el disco: lo guardado lleva las cabeceras tapadas.
	r, err := e.insp.obtener(ctx, "nub-1", post.ID)
	if err != nil || r.ReqCab.Get("Authorization") != "Bearer "+mascara || r.ReqCab.Get("Cookie") != mascara {
		t.Fatalf("lo guardado lleva las cabeceras sensibles tapadas: %v %v", r, err)
	}
	// Y lo que hay en memoria para repetir es lo real.
	if real := e.insp.secretos.de("nub-1", post.ID); real.Get("Authorization") != "Bearer abc.def" || real.Get("Cookie") != "sid=1234" {
		t.Fatalf("en memoria quedan los valores reales: %v", real)
	}
}

func TestPorPrefijoGuardaLaRutaDeLaApp(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	resp, err := http.Get("http://" + e.dir + "/e/nub-1/api/x?q=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	if len(pg.Peticiones) != 1 || pg.Peticiones[0].Ruta != "/api/x?q=1" {
		t.Fatalf("por prefijo se guarda la ruta que ve la app: %+v", pg.Peticiones)
	}
}

func TestCuerpoMayorAlTopeSeTrunca(t *testing.T) {
	grande := bytes.Repeat([]byte("a"), MaxCuerpo+5000)
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Write(grande)
	})
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	_, _, resp := e.pedir(t, "POST", "/big", nil, grande)
	if len(resp) != len(grande) {
		t.Fatalf("el proxy no debe cortar la respuesta: %d", len(resp))
	}
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	d, err := e.insp.Detalle(ctx, "nub-1", pg.Peticiones[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.ReqCuerpo.Texto) != MaxCuerpo || d.ReqCuerpo.Tam != int64(len(grande)) || !d.ReqCuerpo.Truncado {
		t.Fatalf("petición: %d bytes guardados, tam=%d truncado=%v", len(d.ReqCuerpo.Texto), d.ReqCuerpo.Tam, d.ReqCuerpo.Truncado)
	}
	if len(d.RespCuerpo.Texto) != MaxCuerpo || d.RespCuerpo.Tam != int64(len(grande)) || !d.RespCuerpo.Truncado {
		t.Fatalf("respuesta: %d bytes guardados, tam=%d truncado=%v", len(d.RespCuerpo.Texto), d.RespCuerpo.Tam, d.RespCuerpo.Truncado)
	}
	if d.Repetible {
		t.Fatal("con el cuerpo de la petición truncado no se puede repetir")
	}
	if _, err := e.insp.Repetir(ctx, "nub-1", d.ID, "", nil); !errors.Is(err, ErrNoRepetible) {
		t.Fatalf("repetir una petición truncada: %v", err)
	}
}

func TestCuerpoBinarioVaEnBase64(t *testing.T) {
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte{0xff, 0x00, 0xfe, 0x10}) })
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/bin", nil, nil)
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	d, _ := e.insp.Detalle(ctx, "nub-1", pg.Peticiones[0].ID)
	if d.RespCuerpo.Texto != "" || d.RespCuerpo.Base64 != "/wD+EA==" {
		t.Fatalf("binario: %+v", d.RespCuerpo)
	}
}

func TestActivarSeRecuerdaAlReabrir(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	if err := e.insp.Activar(ctx, "nub-1", true); err != nil {
		t.Fatal(err)
	}
	e.pedir(t, "GET", "/a", nil, nil)
	if err := e.insp.Cerrar(); err != nil {
		t.Fatal(err)
	}
	otro, err := Abrir(Config{Ruta: e.ruta})
	if err != nil {
		t.Fatal(err)
	}
	defer otro.Cerrar()
	if !otro.Activo("nub-1") || otro.Activo("nub-2") {
		t.Fatal("el inspector activo debe recordarse al reabrir")
	}
	pg, _ := otro.Listar(ctx, "nub-1", Filtro{})
	if len(pg.Peticiones) != 1 {
		t.Fatalf("lo guardado sobrevive al reinicio: %+v", pg.Peticiones)
	}
	// Los números no se repiten tras reabrir.
	if id := otro.siguienteID(); id <= pg.Peticiones[0].ID {
		t.Fatalf("id %d debe superar a %d", id, pg.Peticiones[0].ID)
	}
	if err := otro.Activar(ctx, "nub-1", false); err != nil || otro.Activo("nub-1") {
		t.Fatalf("apagar: %v", err)
	}
}

func TestArchivoConPermisosPrivados(t *testing.T) {
	e := montar(t, eco(), Config{})
	st, err := os.Stat(e.ruta)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("el archivo guarda cabeceras reales y debe ser 0600: %v", st.Mode().Perm())
	}
}

func TestFiltrosYPaginacion(t *testing.T) {
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/falla") {
			w.WriteHeader(500)
		}
	})
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	for i := range 7 {
		e.pedir(t, "GET", fmt.Sprintf("/ok/%d", i), nil, nil)
	}
	e.pedir(t, "POST", "/falla/uno", nil, nil)
	e.pedir(t, "GET", "/falla_100%25", nil, nil)

	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{Limite: 4})
	if len(pg.Peticiones) != 4 || pg.Siguiente == 0 {
		t.Fatalf("primera página: %d filas, siguiente=%d", len(pg.Peticiones), pg.Siguiente)
	}
	sig, _ := e.insp.Listar(ctx, "nub-1", Filtro{Limite: 4, Antes: pg.Siguiente})
	if len(sig.Peticiones) != 4 || sig.Siguiente == 0 || sig.Peticiones[0].ID >= pg.Peticiones[3].ID {
		t.Fatalf("segunda página: %+v", sig)
	}
	ult, _ := e.insp.Listar(ctx, "nub-1", Filtro{Limite: 4, Antes: sig.Siguiente})
	if len(ult.Peticiones) != 1 || ult.Siguiente != 0 {
		t.Fatalf("última página: %+v", ult)
	}
	cinco, _ := e.insp.Listar(ctx, "nub-1", Filtro{EstadoMin: 500, EstadoMax: 599})
	if len(cinco.Peticiones) != 2 {
		t.Fatalf("5xx: %+v", cinco.Peticiones)
	}
	post, _ := e.insp.Listar(ctx, "nub-1", Filtro{Metodo: "post"})
	if len(post.Peticiones) != 1 || post.Peticiones[0].Ruta != "/falla/uno" {
		t.Fatalf("método: %+v", post.Peticiones)
	}
	// «%» y «_» en la búsqueda son literales.
	lit, _ := e.insp.Listar(ctx, "nub-1", Filtro{Texto: "_100%25"})
	if len(lit.Peticiones) != 1 {
		t.Fatalf("texto literal: %+v", lit.Peticiones)
	}
	ok, _ := e.insp.Listar(ctx, "nub-1", Filtro{Texto: "OK/3"})
	if len(ok.Peticiones) != 1 {
		t.Fatalf("texto sin distinguir mayúsculas: %+v", ok.Peticiones)
	}
	otro, _ := e.insp.Listar(ctx, "otro", Filtro{})
	if len(otro.Peticiones) != 0 {
		t.Fatal("cada entorno ve solo lo suyo")
	}
}

// esperarTotalMenorOIgual espera (acotado) a que el entorno tenga como mucho n peticiones
// guardadas: la poda de una ráfaga puede ser diferida (EntrePodas).
func esperarTotalMenorOIgual(t *testing.T, e *entornoDePrueba, n int) Estado {
	t.Helper()
	fin := time.Now().Add(5 * time.Second)
	for {
		st, err := e.insp.Estado(contexto(t), "nub-1")
		if err != nil {
			t.Fatal(err)
		}
		if st.Total <= n {
			return st
		}
		if time.Now().After(fin) {
			t.Fatalf("el tope de %d peticiones no se aplicó: hay %d", n, st.Total)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Una ráfaga que llega entera dentro de la ventana entre podas, y después nada de
// tráfico, igual queda dentro del tope: lo pendiente se poda al vencer el plazo.
func TestPodaPorFilasTrasUnaRafagaSinMasTrafico(t *testing.T) {
	e := montar(t, eco(), Config{MaxFilas: 10, EntrePodas: 100 * time.Millisecond})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	for i := range 60 {
		e.pedir(t, "GET", fmt.Sprintf("/p/%d", i), nil, nil)
		if i%7 == 6 {
			_ = e.insp.Vaciar(ctx) // varios lotes dentro de la misma ventana
		}
	}
	e.pedir(t, "GET", "/ultima", nil, nil)
	st := esperarTotalMenorOIgual(t, e, 10)
	if st.Total == 0 {
		t.Fatal("se conserva lo más reciente")
	}
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	if pg.Peticiones[0].Ruta != "/ultima" || len(pg.Peticiones) != st.Total {
		t.Fatalf("lo último se conserva: %+v", pg.Peticiones[0])
	}
	// Sin más tráfico el total no vuelve a subir ni cambia.
	time.Sleep(250 * time.Millisecond)
	st2, _ := e.insp.Estado(ctx, "nub-1")
	if st2.Total != st.Total {
		t.Fatalf("el total debe mantenerse: %d y luego %d", st.Total, st2.Total)
	}
}

// El tope de bytes también se cumple tras una ráfaga: pasado el tope queda lo
// más reciente.
func TestPodaPorBytesDeCadaEntorno(t *testing.T) {
	e := montar(t, eco(), Config{MaxBytes: 4 << 10, EntrePodas: 50 * time.Millisecond})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	cuerpo := bytes.Repeat([]byte("z"), 3<<10) // cada registro pesa ~7 KB con su respuesta
	for range 12 {
		e.pedir(t, "POST", "/gordo", nil, cuerpo)
	}
	st := esperarTotalMenorOIgual(t, e, 1)
	if st.Total != 1 {
		t.Fatalf("pasado el tope de bytes queda solo el último: %d", st.Total)
	}
}

func TestLimpiarYOlvidar(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/a", nil, nil)
	e.pedir(t, "GET", "/b", nil, nil)
	n, err := e.insp.Limpiar(ctx, "nub-1")
	if err != nil || n != 2 || !e.insp.Activo("nub-1") {
		t.Fatalf("limpiar borra lo guardado y deja el inspector como estaba: %d %v", n, err)
	}
	e.pedir(t, "GET", "/c", nil, nil)
	e.insp.Olvidar("nub-1")
	st, _ := e.insp.Estado(ctx, "nub-1")
	if st.Activo || st.Total != 0 {
		t.Fatalf("olvidar apaga y borra: %+v", st)
	}
}

func TestRespuestaEnFlujoNoSeBufferiza(t *testing.T) {
	soltar := make(chan struct{})
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: uno\n\n")
		w.(http.Flusher).Flush()
		<-soltar
		fmt.Fprint(w, "data: dos\n\n")
	})
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	req, _ := http.NewRequest("GET", "http://"+e.dir+"/sse", nil)
	req.Host = "nub-1.localhost"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 64)
	n, err := resp.Body.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "uno") {
		t.Fatalf("el primer evento debe llegar sin esperar al final: %q %v", buf[:n], err)
	}
	close(soltar)
	rest, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(rest), "dos") {
		t.Fatalf("el resto llega: %q", rest)
	}
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	if len(pg.Peticiones) != 1 {
		t.Fatalf("se guarda al terminar: %+v", pg.Peticiones)
	}
	d, _ := e.insp.Detalle(ctx, "nub-1", pg.Peticiones[0].ID)
	if d.RespCuerpo.Texto != "data: uno\n\ndata: dos\n\n" {
		t.Fatalf("cuerpo del flujo: %q", d.RespCuerpo.Texto)
	}
}

func TestAppCaidaSeGuardaComoFallo(t *testing.T) {
	e := montar(t, eco(), Config{})
	// El destino es un puerto cerrado.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	cerrado := l.Addr().(*net.TCPAddr).Port
	l.Close()
	e.proxy.Destinos = []puertos.Destinos{puertos.DestinosFunc(func(slug string) (int, bool) { return cerrado, slug == "nub-1" })}
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	est, _, _ := e.pedir(t, "GET", "/x", nil, nil)
	if est != http.StatusBadGateway {
		t.Fatalf("estado %d", est)
	}
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	if len(pg.Peticiones) != 1 || pg.Peticiones[0].Estado != 502 || pg.Peticiones[0].Error == "" {
		t.Fatalf("%+v", pg.Peticiones)
	}
	if strings.Contains(pg.Peticiones[0].Error, strconvPuerto(cerrado)) {
		t.Fatalf("el motivo no cita direcciones: %q", pg.Peticiones[0].Error)
	}
}

func strconvPuerto(p int) string { return fmt.Sprint(p) }

func TestWebhookSeGuardaAunqueElInspectorEsteApagado(t *testing.T) {
	var llamadasApp atomic.Int32
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { llamadasApp.Add(1) })
	e := montar(t, app, Config{})
	ctx := contexto(t)

	est, hdr, cuerpo := e.pedir(t, "POST", "/_amnesia/webhooks/stripe?evento=pago", map[string]string{
		"Content-Type": "application/json", "Stripe-Signature": "t=1,v1=abc",
	}, []byte(`{"tipo":"pago"}`))
	if est != 200 || !strings.Contains(hdr.Get("Content-Type"), "json") {
		t.Fatalf("el receptor responde 200 JSON: %d %v %s", est, hdr, cuerpo)
	}
	var rec struct {
		Recibido bool  `json:"recibido"`
		ID       int64 `json:"id"`
	}
	if err := json.Unmarshal(cuerpo, &rec); err != nil || !rec.Recibido || rec.ID == 0 {
		t.Fatalf("respuesta: %s %v", cuerpo, err)
	}
	if llamadasApp.Load() != 0 {
		t.Fatal("un webhook no se reenvía solo a la app")
	}
	// También por prefijo.
	resp, err := http.Post("http://"+e.dir+"/e/nub-1/_amnesia/webhooks/github", "text/plain", strings.NewReader("hola"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("por prefijo: %d", resp.StatusCode)
	}

	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{Origen: OrigenWebhook})
	if len(pg.Peticiones) != 2 {
		t.Fatalf("webhooks guardados: %+v", pg.Peticiones)
	}
	if pg.Peticiones[1].ID != rec.ID || pg.Peticiones[1].Webhook != "stripe" || pg.Peticiones[0].Webhook != "github" {
		t.Fatalf("%+v", pg.Peticiones)
	}
	d, _ := e.insp.Detalle(ctx, "nub-1", rec.ID)
	if d.ReqCuerpo.Texto != `{"tipo":"pago"}` || d.Ruta != "/_amnesia/webhooks/stripe?evento=pago" || d.Estado != 200 {
		t.Fatalf("detalle: %+v", d)
	}
	if d.ReqCabeceras.Get("Stripe-Signature") != mascara {
		t.Fatalf("la firma sale tapada: %v", d.ReqCabeceras)
	}
}

func TestWebhookNombreInvalidoYEntornoInexistente(t *testing.T) {
	e := montar(t, eco(), Config{})
	est, _, _ := e.pedir(t, "POST", "/_amnesia/webhooks/", nil, nil)
	if est != 400 {
		t.Fatalf("sin nombre: %d", est)
	}
	est, _, _ = e.pedir(t, "POST", "/_amnesia/webhooks/a%20b", nil, nil)
	if est != 400 {
		t.Fatalf("nombre con espacio: %d", est)
	}
	req, _ := http.NewRequest("POST", "http://"+e.dir+"/_amnesia/webhooks/x", nil)
	req.Host = "otro.localhost"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("un entorno que no existe no recibe webhooks: %d", resp.StatusCode)
	}
	pg, _ := e.insp.Listar(contexto(t), "otro", Filtro{})
	if len(pg.Peticiones) != 0 {
		t.Fatal("no se guarda nada de un entorno inexistente")
	}
}

func TestWebhookMayorAlLimiteDa413(t *testing.T) {
	e := montar(t, eco(), Config{})
	est, _, _ := e.pedir(t, "POST", "/_amnesia/webhooks/grande", nil, bytes.Repeat([]byte("x"), maxCuerpoWebhook+1))
	if est != http.StatusRequestEntityTooLarge {
		t.Fatalf("estado %d", est)
	}
}

func TestRepetirDaLaMismaRespuesta(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "POST", "/api/pedidos?id=7", map[string]string{"Authorization": "Bearer real", "Content-Type": "application/json"}, []byte(`{"n":42}`))
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	orig := pg.Peticiones[0]

	rep, err := e.insp.Repetir(ctx, "nub-1", orig.ID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Igual || rep.Estado != 201 || rep.EstadoOriginal != 201 || rep.RepetidaDe != orig.ID {
		t.Fatalf("repetir debe dar la misma respuesta: %+v", rep)
	}
	if !strings.Contains(rep.RespCuerpo.Texto, `POST /api/pedidos?id=7`) || !strings.Contains(rep.RespCuerpo.Texto, `body={"n":42}`) {
		t.Fatalf("la app recibió otra cosa: %q", rep.RespCuerpo.Texto)
	}
	// La repetición queda guardada, con su origen.
	d, err := e.insp.Detalle(ctx, "nub-1", rep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Origen != OrigenRepetida || d.RepetidaDe != orig.ID || d.Estado != 201 {
		t.Fatalf("la repetición se guarda: %+v", d)
	}
	// Lo que la app recibió es el token real (no el tapado)...
	if !strings.Contains(rep.RespCuerpo.Texto, "auth=Bearer real") {
		t.Fatalf("la repetición envía las cabeceras reales: %q", rep.RespCuerpo.Texto)
	}
	if len(rep.CabecerasOmitidas) != 0 {
		t.Fatalf("no se omitió nada: %v", rep.CabecerasOmitidas)
	}
	// ...y el disco sigue sin el valor.
	r, _ := e.insp.obtener(ctx, "nub-1", rep.ID)
	if r.ReqCab.Get("Authorization") != "Bearer "+mascara {
		t.Fatalf("la repetición tampoco guarda el valor real: %v", r.ReqCab)
	}
}

func TestRepetirFuncionaConElInspectorApagado(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/a", nil, nil)
	_ = e.insp.Activar(ctx, "nub-1", false)
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	rep, err := e.insp.Repetir(ctx, "nub-1", pg.Peticiones[0].ID, "", nil)
	if err != nil || !rep.Igual {
		t.Fatalf("%+v %v", rep, err)
	}
	// Una petición normal posterior sigue sin guardarse.
	e.pedir(t, "GET", "/b", nil, nil)
	pg, _ = e.insp.Listar(ctx, "nub-1", Filtro{})
	if len(pg.Peticiones) != 2 {
		t.Fatalf("original + repetición, nada más: %+v", pg.Peticiones)
	}
}

func TestRepetirDetectaRespuestaDistinta(t *testing.T) {
	var n atomic.Int32
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "llamada %d", n.Add(1)) })
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/c", nil, nil)
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	rep, err := e.insp.Repetir(ctx, "nub-1", pg.Peticiones[0].ID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Igual {
		t.Fatalf("la app respondió otra cosa: no es igual: %+v", rep)
	}
}

func TestRepetirWebhookReenviaALaRutaIndicada(t *testing.T) {
	var visto atomic.Value
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		visto.Store(r.Method + " " + r.URL.Path + " sig=" + r.Header.Get("Stripe-Signature") + " " + string(b))
		w.WriteHeader(204)
	})
	e := montar(t, app, Config{})
	ctx := contexto(t)
	_, _, cuerpo := e.pedir(t, "POST", "/_amnesia/webhooks/stripe", map[string]string{"Stripe-Signature": "t=1,v1=abc"}, []byte("evento"))
	var rec struct{ ID int64 }
	_ = json.Unmarshal(cuerpo, &rec)

	if _, err := e.insp.Repetir(ctx, "nub-1", rec.ID, "", nil); !errors.Is(err, ErrPeticion) {
		t.Fatalf("un webhook sin ruta de reenvío: %v", err)
	}
	for _, mala := range []string{"api/x", "//otro.host/x", "http://otro.host/x", "/_amnesia/webhooks/y", "/_AMNESIA/x", "/a b", "/a\r\nX: 1"} {
		if _, err := e.insp.Repetir(ctx, "nub-1", rec.ID, mala, nil); !errors.Is(err, ErrPeticion) {
			t.Fatalf("la ruta %q no debe aceptarse: %v", mala, err)
		}
	}
	rep, err := e.insp.Repetir(ctx, "nub-1", rec.ID, "/api/webhooks/stripe?x=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Estado != 204 {
		t.Fatalf("%+v", rep)
	}
	if got := visto.Load(); got != "POST /api/webhooks/stripe sig=t=1,v1=abc evento" {
		t.Fatalf("la app recibió: %v", got)
	}
}

func TestRepetirPeticionNormalNoAdmiteOtraRuta(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/a", nil, nil)
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	if _, err := e.insp.Repetir(ctx, "nub-1", pg.Peticiones[0].ID, "/b", nil); !errors.Is(err, ErrPeticion) {
		t.Fatalf("%v", err)
	}
	if _, err := e.insp.Repetir(ctx, "nub-1", 9999, "", nil); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("%v", err)
	}
	if _, err := e.insp.Repetir(ctx, "otro", pg.Peticiones[0].ID, "", nil); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("un entorno no repite lo de otro: %v", err)
	}
}

func TestRepetirSinDestinoDaErrSinEntorno(t *testing.T) {
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/a", nil, nil)
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	e.proxy.Destinos = nil // el entorno ya no tiene puerto
	if _, err := e.insp.Repetir(ctx, "nub-1", pg.Peticiones[0].ID, "", nil); !errors.Is(err, ErrSinEntorno) {
		t.Fatalf("%v", err)
	}
}

func TestRepetirAfirmaElDestinoPorElSlug(t *testing.T) {
	// Aunque el registro guardado diga otro host, la repetición solo llega al
	// puerto que el proxy resuelve por el slug del entorno.
	var otraApp atomic.Int32
	otro := appDe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { otraApp.Add(1) }))
	_ = otro
	e := montar(t, eco(), Config{})
	ctx := contexto(t)
	_ = e.insp.Activar(ctx, "nub-1", true)
	e.pedir(t, "GET", "/a", nil, nil)
	_ = e.insp.Vaciar(ctx)
	if _, err := e.insp.db.Exec(`UPDATE peticiones SET host='127.0.0.1:` + fmt.Sprint(otro) + `'`); err != nil {
		t.Fatal(err)
	}
	pg, _ := e.insp.Listar(ctx, "nub-1", Filtro{})
	rep, err := e.insp.Repetir(ctx, "nub-1", pg.Peticiones[0].ID, "", nil)
	if err != nil || rep.Estado != 201 {
		t.Fatalf("%+v %v", rep, err)
	}
	if otraApp.Load() != 0 {
		t.Fatal("la repetición no puede llegar a un puerto elegido por lo guardado")
	}
}

func TestCerrarEsIdempotenteYNoBloquea(t *testing.T) {
	e := montar(t, eco(), Config{})
	_ = e.insp.Activar(contexto(t), "nub-1", true)
	e.pedir(t, "GET", "/a", nil, nil)
	if err := e.insp.Cerrar(); err != nil {
		t.Fatal(err)
	}
	if err := e.insp.Cerrar(); err != nil {
		t.Fatal(err)
	}
	// Tras cerrar, el proxy sigue funcionando y no guarda.
	est, _, _ := e.pedir(t, "GET", "/b", nil, nil)
	if est != 201 {
		t.Fatalf("el proxy sigue sirviendo: %d", est)
	}
	if _, err := e.insp.Listar(contexto(t), "nub-1", Filtro{}); !errors.Is(err, ErrNoDisponible) {
		t.Fatalf("%v", err)
	}
}

func TestMascaras(t *testing.T) {
	h := http.Header{
		"Authorization":   {"Basic dXNlcjpwYXNz"},
		"X-Api-Key":       {"k"},
		"Set-Cookie":      {"a=1", "b=2"},
		"Accept":          {"*/*"},
		"X-Forwarded-For": {"127.0.0.1"},
	}
	m := enmascararCabeceras(h)
	if m.Get("Authorization") != "Basic "+mascara || m.Get("X-Api-Key") != mascara || len(m["Set-Cookie"]) != 2 || m["Set-Cookie"][1] != mascara {
		t.Fatalf("%v", m)
	}
	if m.Get("Accept") != "*/*" || m.Get("X-Forwarded-For") != "127.0.0.1" {
		t.Fatalf("lo demás queda igual: %v", m)
	}
	if h.Get("Authorization") != "Basic dXNlcjpwYXNz" {
		t.Fatal("no debe tocar el original")
	}
	for in, esperado := range map[string]string{
		"/x":                      "/x",
		"/x?a=1&b=2":              "/x?a=1&b=2",
		"/x?access_token=abc&b=2": "/x?access_token=" + "%E2%80%A2%E2%80%A2%E2%80%A2%E2%80%A2%E2%80%A2%E2%80%A2" + "&b=2",
		"/x?solo&password=1":      "/x?solo&password=%E2%80%A2%E2%80%A2%E2%80%A2%E2%80%A2%E2%80%A2%E2%80%A2",
	} {
		if got := enmascararRuta(in); got != esperado {
			t.Errorf("enmascararRuta(%q) = %q, quiero %q", in, got, esperado)
		}
	}
}
