package readiness

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

type sondaFalsa struct {
	puerto, salud bool
	llamadas      int
}

func (s *sondaFalsa) sondas() Sondas {
	return Sondas{
		Puerto: func(context.Context, int) bool { s.llamadas++; return s.puerto },
		Salud:  func(context.Context, int, string) bool { s.llamadas++; return s.salud },
	}
}

func vigilante(t *testing.T, c Config, s *sondaFalsa) *Vigilante {
	t.Helper()
	v, err := NuevoVigilante(c, s.sondas())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func paso(v *Vigilante, o Observacion) Resultado { return v.Paso(context.Background(), o) }

func TestFatalErrorEnElLogCae(t *testing.T) {
	v := vigilante(t, Config{Puerto: 3000}, &sondaFalsa{})
	if r := paso(v, Observacion{Vivo: true, Log: "starting...\n"}); r.Estado != Arrancando {
		t.Fatalf("antes del fallo = %+v", r)
	}
	r := paso(v, Observacion{Vivo: true, Log: "PHP Fatal error:  Uncaught Exception: clave=hunter2\n"})
	if r.Estado != Caido || !strings.Contains(r.Motivo, "Fatal error") {
		t.Fatalf("r = %+v", r)
	}
	if strings.Contains(r.Motivo, "hunter2") {
		t.Fatalf("el motivo cita el log: %q", r.Motivo)
	}
	if !v.Terminal() {
		t.Fatal("caído debe ser terminal")
	}
	// Una vez caído no vuelve a listo aunque las sondas digan que sí.
	v.sondas.Puerto = func(context.Context, int) bool { return true }
	if r := paso(v, Observacion{Vivo: true}); r.Estado != Caido {
		t.Fatalf("resucitó: %+v", r)
	}
}

func TestPatronesBase(t *testing.T) {
	casos := map[string]string{
		"panic: runtime error: index out of range\n":               "panic",
		"Error: listen EADDRINUSE: address already in use :::3000": "puerto",
		"Error: Cannot find module 'express'":                      "módulo",
		"Traceback (most recent call last):\n  File":               "Python",
		"FATAL ERROR: Reached heap limit":                          "Fatal error",
		"fatal: not a git repository":                              "fatal:",
		"sh: 1: vite: command not found":                           "comando",
		"<--- Last few GCs --->\nJavaScript heap out of memory":    "memoria",
	}
	for log, quiero := range casos {
		v := vigilante(t, Config{Puerto: 1}, &sondaFalsa{})
		r := paso(v, Observacion{Vivo: true, Log: log})
		if r.Estado != Caido || !strings.Contains(r.Motivo, quiero) {
			t.Errorf("%q → %+v, quería %q", log, r, quiero)
		}
	}
	// Lo que parece fallo pero no lo es.
	for _, log := range []string{"0 fatal errors\n", "ready in 300 ms\n", "GET /api 500 Error: boom\n", "no panic here\n"} {
		v := vigilante(t, Config{Puerto: 1}, &sondaFalsa{})
		if r := paso(v, Observacion{Vivo: true, Log: log}); r.Estado == Caido {
			t.Errorf("%q no debería ser un fallo: %+v", log, r)
		}
	}
}

func TestPatronPartidoEntreLecturas(t *testing.T) {
	v := vigilante(t, Config{Puerto: 1}, &sondaFalsa{})
	paso(v, Observacion{Vivo: true, Log: "algo Fat"})
	if r := paso(v, Observacion{Vivo: true, Log: "al error: x"}); r.Estado != Caido {
		t.Fatalf("r = %+v", r)
	}
}

func TestFalloDeclaradoCuentaAunqueEsteListo(t *testing.T) {
	s := &sondaFalsa{puerto: true}
	v := vigilante(t, Config{Puerto: 3000, Falla: `Out of cheese`}, s)
	if r := paso(v, Observacion{Vivo: true}); r.Estado != Listo {
		t.Fatalf("r = %+v", r)
	}
	// Un patrón base ya no cuenta una vez listo…
	if r := paso(v, Observacion{Vivo: true, Log: "Fatal error en una petición\n"}); r.Estado != Listo {
		t.Fatalf("base tras listo: %+v", r)
	}
	// …pero el de la persona sí.
	if r := paso(v, Observacion{Vivo: true, Log: "Out of cheese\n"}); r.Estado != Caido {
		t.Fatalf("declarado: %+v", r)
	}
}

func TestSinBase(t *testing.T) {
	v := vigilante(t, Config{Puerto: 1, SinBase: true}, &sondaFalsa{})
	if r := paso(v, Observacion{Vivo: true, Log: "Fatal error\n"}); r.Estado != Arrancando {
		t.Fatalf("r = %+v", r)
	}
}

func TestListoPorSalud(t *testing.T) {
	s := &sondaFalsa{}
	v := vigilante(t, Config{Puerto: 3000, Salud: "/health"}, s)
	if r := paso(v, Observacion{Vivo: true}); r.Estado != Arrancando {
		t.Fatalf("r = %+v", r)
	}
	s.salud = true
	r := paso(v, Observacion{Vivo: true})
	if r.Estado != Listo || !strings.Contains(r.Motivo, "/health") {
		t.Fatalf("r = %+v", r)
	}
	// Listo no vuelve a sondear.
	n := s.llamadas
	paso(v, Observacion{Vivo: true})
	if s.llamadas != n {
		t.Fatal("siguió sondeando estando listo")
	}
}

func TestListoPorPuerto(t *testing.T) {
	s := &sondaFalsa{}
	v := vigilante(t, Config{Puerto: 3000}, s)
	if r := paso(v, Observacion{Vivo: true}); r.Estado != Arrancando {
		t.Fatalf("r = %+v", r)
	}
	s.puerto = true
	if r := paso(v, Observacion{Vivo: true}); r.Estado != Listo || !strings.Contains(r.Motivo, "3000") {
		t.Fatalf("r = %+v", r)
	}
}

func TestListoPorLog(t *testing.T) {
	v := vigilante(t, Config{ListoLog: `Listening on :\d+`}, &sondaFalsa{})
	if r := paso(v, Observacion{Vivo: true, Log: "booting\n"}); r.Estado != Arrancando {
		t.Fatalf("r = %+v", r)
	}
	if r := paso(v, Observacion{Vivo: true, Log: "Listening on :8080\n"}); r.Estado != Listo {
		t.Fatalf("r = %+v", r)
	}
}

func TestSenalesSeSuman(t *testing.T) {
	s := &sondaFalsa{puerto: true, salud: true}
	v := vigilante(t, Config{Puerto: 3000, Salud: "/up", ListoLog: "ready"}, s)
	if r := paso(v, Observacion{Vivo: true}); r.Estado != Arrancando {
		t.Fatalf("sin el log no está listo: %+v", r)
	}
	if r := paso(v, Observacion{Vivo: true, Log: "ready\n"}); r.Estado != Listo {
		t.Fatalf("r = %+v", r)
	}
	// El log que dijo «listo» antes que la salud cuenta cuando la salud responde después.
	s2 := &sondaFalsa{}
	v = vigilante(t, Config{Puerto: 3000, Salud: "/up", ListoLog: "ready"}, s2)
	paso(v, Observacion{Vivo: true, Log: "ready\n"})
	s2.salud = true
	if r := paso(v, Observacion{Vivo: true}); r.Estado != Listo {
		t.Fatalf("r = %+v", r)
	}
}

func TestSinSenalesBastaLaGracia(t *testing.T) {
	v := vigilante(t, Config{Gracia: 500 * time.Millisecond}, &sondaFalsa{})
	t0 := v.desde
	if r := paso(v, Observacion{Vivo: true, Ahora: t0.Add(100 * time.Millisecond)}); r.Estado != Arrancando {
		t.Fatalf("r = %+v", r)
	}
	if r := paso(v, Observacion{Vivo: true, Ahora: t0.Add(600 * time.Millisecond)}); r.Estado != Listo {
		t.Fatalf("r = %+v", r)
	}
}

func TestMotivoListoUsaLaGraciaEfectiva(t *testing.T) {
	v := vigilante(t, Config{Gracia: 500 * time.Millisecond}, &sondaFalsa{})
	r := paso(v, Observacion{Vivo: true, Ahora: v.desde.Add(600 * time.Millisecond)})
	if r.Estado != Listo || r.Motivo != "lleva vivo 500ms" {
		t.Fatalf("r = %+v", r)
	}
	v = vigilante(t, Config{}, &sondaFalsa{})
	r = paso(v, Observacion{Vivo: true, Ahora: v.desde.Add(2 * time.Second)})
	if r.Motivo != "lleva vivo "+GraciaSinSenales.String() {
		t.Fatalf("r = %+v", r)
	}
}

func TestAbandonarEsTerminal(t *testing.T) {
	v := vigilante(t, Config{Puerto: 3000}, &sondaFalsa{})
	if r := v.Abandonar("sin datos"); r.Estado != Caido || r.Motivo != "sin datos" || !v.Terminal() {
		t.Fatalf("r = %+v", r)
	}
	if r := v.Abandonar("otro"); r.Motivo != "sin datos" {
		t.Fatalf("el veredicto terminal no debe cambiar: %+v", r)
	}
}

func TestProcesoQueSaleCae(t *testing.T) {
	cod := 3
	v := vigilante(t, Config{Puerto: 3000}, &sondaFalsa{})
	r := paso(v, Observacion{Vivo: false, Salida: &cod})
	if r.Estado != Caido || !strings.Contains(r.Motivo, "3") {
		t.Fatalf("r = %+v", r)
	}
	// También estando listo.
	v = vigilante(t, Config{Puerto: 3000}, &sondaFalsa{puerto: true})
	paso(v, Observacion{Vivo: true})
	if r := paso(v, Observacion{Vivo: false}); r.Estado != Caido {
		t.Fatalf("r = %+v", r)
	}
}

func TestSalirConElLogDiceElPorQue(t *testing.T) {
	v := vigilante(t, Config{Puerto: 1}, &sondaFalsa{})
	cod := 255
	r := paso(v, Observacion{Vivo: false, Salida: &cod, Log: "PHP Fatal error: x\n"})
	if !strings.Contains(r.Motivo, "Fatal error") {
		t.Fatalf("el motivo debe ser el patrón, no la salida: %+v", r)
	}
}

func TestTopeDeArranque(t *testing.T) {
	v := vigilante(t, Config{Puerto: 3000, Tope: time.Minute}, &sondaFalsa{})
	if r := paso(v, Observacion{Vivo: true, Ahora: v.desde.Add(30 * time.Second)}); r.Estado != Arrancando {
		t.Fatalf("r = %+v", r)
	}
	if r := paso(v, Observacion{Vivo: true, Ahora: v.desde.Add(2 * time.Minute)}); r.Estado != Caido {
		t.Fatalf("r = %+v", r)
	}
}

func TestValidarConfig(t *testing.T) {
	buenas := []Config{{}, {Puerto: 80, Salud: "/health"}, {Puerto: 80, Salud: "/a/b?x=1"}, {ListoLog: "ready"}, {Falla: "(?i)boom"}}
	for _, c := range buenas {
		if err := ValidarConfig(c); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	malas := []Config{
		{Puerto: 80, Salud: "health"},
		{Puerto: 80, Salud: "//otro.host/x"},
		{Puerto: 80, Salud: "/a b"},
		{Puerto: 80, Salud: "/a\nb"},
		{Salud: "/health"}, // sin puerto
		{Puerto: 70000},
		{ListoLog: "("},
		{Falla: "[a-"},
	}
	for _, c := range malas {
		if err := ValidarConfig(c); err == nil {
			t.Errorf("%+v debería fallar", c)
		}
	}
	// Los errores no repiten el patrón.
	if err := ValidarConfig(Config{Falla: "(secreto-"}); err == nil || strings.Contains(err.Error(), "secreto") {
		t.Errorf("error = %v", err)
	}
}

func puertoDe(t *testing.T, addr string) int {
	t.Helper()
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(p)
	return n
}

func TestSondasReales(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(200)
		case "/login":
			http.Redirect(w, r, "/otra", http.StatusFound)
		case "/roto":
			w.WriteHeader(500)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	puerto := puertoDe(t, srv.Listener.Addr().String())
	ctx := context.Background()
	if !PuertoAbierto(ctx, puerto) {
		t.Error("el puerto está abierto")
	}
	for ruta, quiero := range map[string]bool{"/health": true, "/login": true, "/roto": false, "/nada": false, "sin-barra": false} {
		if got := SaludOK(ctx, puerto, ruta); got != quiero {
			t.Errorf("SaludOK(%q) = %v", ruta, got)
		}
	}
	srv.Close()
	if PuertoAbierto(ctx, puerto) {
		t.Error("el puerto se cerró")
	}
	if SaludOK(ctx, puerto, "/health") {
		t.Error("sin servidor no hay salud")
	}
	if PuertoAbierto(ctx, 0) || SaludOK(ctx, 0, "/health") {
		t.Error("el puerto 0 no existe")
	}
}

// Node reciente con «localhost» solo escucha en IPv6: las sondas deben llegar por ::1.
func TestSondasRealesPorIPv6(t *testing.T) {
	ln, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skipf("sin IPv6 de loopback: %v", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(200)
			return
		}
		http.NotFound(w, r)
	}))
	srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	defer srv.Close()
	puerto := puertoDe(t, ln.Addr().String())
	ctx := context.Background()
	if !PuertoAbierto(ctx, puerto) {
		t.Error("el puerto está abierto solo en ::1")
	}
	if !SaludOK(ctx, puerto, "/health") {
		t.Error("/health responde solo en ::1")
	}
	if SaludOK(ctx, puerto, "/nada") {
		t.Error("/nada responde 404")
	}
	srv.Close()
	// Comprobar «el puerto ya no responde» dependía de que nadie más lo tomara
	// justo después de cerrarlo (otro paquete de pruebas puede coger ese puerto
	// efímero). Se retiene el puerto con un servidor propio que responde 500: si se
	// logra, /health ya no puede dar 200 (la respuesta de antes era del servidor
	// cerrado); si otro lo tomó, no hay nada fiable que comprobar y se deja pasar.
	reten, err := net.Listen("tcp", ln.Addr().String())
	if err != nil {
		t.Logf("otro proceso tomó el puerto al cerrarse el servidor; no se comprueba el cierre: %v", err)
		return
	}
	retenedor := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })}
	go retenedor.Serve(reten)
	defer retenedor.Close()
	if SaludOK(ctx, puerto, "/health") {
		t.Error("el servidor se cerró: /health no puede seguir dando 200")
	}
}

// Un servidor distinto en el mismo puerto por IPv4 que responde mal no tapa a la
// app que escucha por ::1: la salud sigue por IPv6 (E1.2).
func TestSaludSigueConIPv6SiIPv4RespondeMal(t *testing.T) {
	v4 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer v4.Close()
	puerto := puertoDe(t, v4.Listener.Addr().String())
	ln, err := net.Listen("tcp", net.JoinHostPort("::1", strconv.Itoa(puerto)))
	if err != nil {
		t.Skipf("sin IPv6 de loopback o el puerto %d ocupado en ::1: %v", puerto, err)
	}
	v6 := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(503)
	}))
	v6.Listener.Close()
	v6.Listener = ln
	v6.Start()
	defer v6.Close()
	ctx := context.Background()
	if !SaludOK(ctx, puerto, "/health") {
		t.Error("/health responde 200 por ::1 aunque IPv4 diga 500")
	}
	if SaludOK(ctx, puerto, "/nada") {
		t.Error("/nada da 500 por IPv4 y 503 por ::1")
	}
}

// La cola que se conserva entre pasos empieza en un inicio de línea: un
// «panic: » anclado no puede coincidir con el trozo de «dont panic: x» que
// quedó al recortar (E1.2).
func TestColaRecortadaNoEmpiezaALaMitadDeUnaLinea(t *testing.T) {
	cola := "panic: x\n" + strings.Repeat("o", maxCola-len("panic: x\n")-1) + "\n"
	if len(cola) != maxCola {
		t.Fatalf("la prueba arma %d bytes, no %d", len(cola), maxCola)
	}
	v := vigilante(t, Config{Puerto: 1}, &sondaFalsa{})
	if r := paso(v, Observacion{Vivo: true, Log: "ok\n" + "dont " + cola}); r.Estado == Caido {
		t.Fatalf("«dont panic: x» no es un panic: %+v", r)
	}
	if r := paso(v, Observacion{Vivo: true, Log: "más log\n"}); r.Estado == Caido {
		t.Fatalf("el recorte de la cola dejó «panic: x» al inicio de una línea falsa: %+v", r)
	}
	// Un panic de verdad, en una línea nueva, sigue detectándose.
	if r := paso(v, Observacion{Vivo: true, Log: "panic: de verdad\n"}); r.Estado != Caido {
		t.Fatalf("r = %+v", r)
	}
}

// Una línea más larga que la cola no deja ningún inicio de línea fiable: la cola
// se reduce a un marcador que no es inicio de línea. «panic: » cae justo al
// inicio de la ventana de maxCola bytes: sin ese recorte, la cola arrancaría
// en «panic: …» y el salto de línea siguiente lo daría por una línea de pánico.
func TestColaSinSaltoDeLineaSeDescarta(t *testing.T) {
	v := vigilante(t, Config{Puerto: 1}, &sondaFalsa{})
	paso(v, Observacion{Vivo: true, Log: "dont " + "panic: " + strings.Repeat("o", maxCola-len("panic: "))})
	if r := paso(v, Observacion{Vivo: true, Log: "\nbien\n"}); r.Estado == Caido {
		t.Fatalf("r = %+v", r)
	}
	if len(v.cola) > maxCola {
		t.Fatalf("la cola pasa de %d bytes: %d", maxCola, len(v.cola))
	}
}

// Una línea más larga que la cola, sin salto de línea, no deja la cola vacía: el
// trozo que llega después sigue esa misma línea y no puede evaluarse como inicio
// de línea (un «panic: » a mitad de línea no es un pánico).
func TestColaDeLineaLargaNoHaceInicioDeLineaFalso(t *testing.T) {
	v := vigilante(t, Config{Puerto: 1}, &sondaFalsa{})
	paso(v, Observacion{Vivo: true, Log: strings.Repeat("o", maxCola+10) + " dont "})
	if r := paso(v, Observacion{Vivo: true, Log: "panic: no es un panic\n"}); r.Estado == Caido {
		t.Fatalf("un trozo de línea se evaluó como inicio de línea: %+v", r)
	}
	// Tras un salto de línea de verdad, un panic en línea nueva sí cuenta.
	if r := paso(v, Observacion{Vivo: true, Log: "panic: de verdad\n"}); r.Estado != Caido {
		t.Fatalf("r = %+v", r)
	}
}

// Con un ejecutor que no sabe decir si el proceso vive, una app lista que deja
// de responder se da por caída tras varios sondeos seguidos, no a la primera (E1.2).
func TestListoSinSaberSiViveCaeSiDejaDeResponder(t *testing.T) {
	s := &sondaFalsa{puerto: true}
	v := vigilante(t, Config{Puerto: 3000}, s)
	presunto := Observacion{Vivo: true, VivoPresunto: true}
	if r := paso(v, presunto); r.Estado != Listo {
		t.Fatalf("r = %+v", r)
	}
	// Un sondeo fallido suelto no cae; si vuelve a responder, la cuenta empieza de cero.
	s.puerto = false
	for i := 0; i < maxSinRespuesta-1; i++ {
		if r := paso(v, presunto); r.Estado != Listo {
			t.Fatalf("cayó en el sondeo %d: %+v", i+1, r)
		}
	}
	s.puerto = true
	paso(v, presunto)
	s.puerto = false
	for i := 0; i < maxSinRespuesta-1; i++ {
		if r := paso(v, presunto); r.Estado != Listo {
			t.Fatalf("la cuenta no se reinició (sondeo %d): %+v", i+1, r)
		}
	}
	r := paso(v, presunto)
	if r.Estado != Caido || !strings.Contains(r.Motivo, "3000") {
		t.Fatalf("r = %+v", r)
	}
	if !v.Terminal() {
		t.Fatal("caído es terminal")
	}
}

// Si el proceso sí se sabe vivo (Vivo sin presunción) no se vuelve a sondear
// una vez listo: es lo de siempre.
func TestListoConProcesoConocidoNoVuelveASondear(t *testing.T) {
	s := &sondaFalsa{puerto: true}
	v := vigilante(t, Config{Puerto: 3000}, s)
	paso(v, Observacion{Vivo: true})
	s.puerto = false
	n := s.llamadas
	for i := 0; i < 2*maxSinRespuesta; i++ {
		if r := paso(v, Observacion{Vivo: true}); r.Estado != Listo {
			t.Fatalf("r = %+v", r)
		}
	}
	if s.llamadas != n {
		t.Fatalf("sondeó %d veces de más", s.llamadas-n)
	}
	// Y sin puerto no hay nada que sondear aunque no se sepa si vive.
	v = vigilante(t, Config{ListoLog: "listo"}, s)
	paso(v, Observacion{Vivo: true, VivoPresunto: true, Log: "listo\n"})
	for i := 0; i < 2*maxSinRespuesta; i++ {
		if r := paso(v, Observacion{Vivo: true, VivoPresunto: true}); r.Estado != Listo {
			t.Fatalf("r = %+v", r)
		}
	}
}
