package memstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

var t0 = time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)

func nuevo(t testing.TB) *Store {
	t.Helper()
	s, err := Abrir(Memoria)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func ses(id string, mutar ...func(*domain.Sesion)) domain.Sesion {
	s := domain.Sesion{ID: id, Workspace: "personal", Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: t0}
	for _, m := range mutar {
		m(&s)
	}
	return s
}

func obs(titulo string, mutar ...func(*domain.Observacion)) domain.Observacion {
	o := domain.Observacion{Workspace: "personal", Autor: domain.AutorObsCierre, Tipo: domain.ObsNota, Titulo: titulo, TS: t0}
	for _, m := range mutar {
		m(&o)
	}
	return o
}

func guardar(t *testing.T, s *Store, o domain.Observacion) domain.Observacion {
	t.Helper()
	g, err := s.GuardarObservacion(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func titulos(rs []Resultado) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.Observacion.Titulo)
	}
	return out
}

// ---- migración y apertura ----

func TestAbrirMigraYSeReabre(t *testing.T) {
	ctx := context.Background()
	ruta := filepath.Join(t.TempDir(), "ws", "memoria.db")
	s, err := Abrir(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok, err := s.Meta(ctx, "version_esquema"); err != nil || !ok || v != strconv.Itoa(versionEsquema) {
		t.Fatalf("versión de esquema: %q ok=%v err=%v", v, ok, err)
	}
	if err := s.GuardarSesion(ctx, ses("s1")); err != nil {
		t.Fatal(err)
	}
	guardar(t, s, obs("Decisión de pagos"))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	if st, err := os.Stat(ruta); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("el archivo debe ser 0600: %v %v", st, err)
	}
	if st, err := os.Stat(filepath.Dir(ruta)); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("el directorio debe ser 0700: %v %v", st, err)
	}

	// Reabrir no repite la migración y conserva lo escrito (también el índice de texto).
	s2, err := Abrir(ruta)
	if err != nil {
		t.Fatalf("reabrir: %v", err)
	}
	defer s2.Close()
	if _, err := s2.Sesion(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	rs, err := s2.Buscar(ctx, Consulta{Workspace: "personal", Q: "decision"})
	if err != nil || len(rs) != 1 {
		t.Fatalf("la búsqueda tras reabrir: %v err=%v", titulos(rs), err)
	}
}

func TestAbrirRechazaEsquemaMasNuevo(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "memoria.db")
	s, err := Abrir(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.esc.Exec(`UPDATE meta SET valor='99' WHERE clave='version_esquema'`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := Abrir(ruta); err == nil || !strings.Contains(err.Error(), "v99") {
		t.Fatalf("un esquema más nuevo debe rechazarse con un mensaje claro: %v", err)
	}
}

func TestEsquemaTieneLasTablasDelPlan(t *testing.T) {
	s := nuevo(t)
	filas, err := s.lec.Query(`SELECT name FROM sqlite_master WHERE type IN ('table')`)
	if err != nil {
		t.Fatal(err)
	}
	defer filas.Close()
	got := map[string]bool{}
	for filas.Next() {
		var n string
		_ = filas.Scan(&n)
		got[n] = true
	}
	for _, n := range []string{"sesiones", "turnos", "observaciones", "observaciones_fts", "turnos_fts", "hilos", "temas", "recuperaciones", "enviadas", "avisos", "meta"} {
		if !got[n] {
			t.Errorf("falta la tabla %s", n)
		}
	}
}

func TestMeta(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	if _, ok, _ := s.Meta(ctx, "prueba.ultima"); ok {
		t.Fatal("clave inexistente")
	}
	if err := s.PonerMeta(ctx, "prueba.ultima", "2026-10-12"); err != nil {
		t.Fatal(err)
	}
	if err := s.PonerMeta(ctx, "prueba.ultima", "2026-10-13"); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := s.Meta(ctx, "prueba.ultima"); !ok || v != "2026-10-13" {
		t.Fatalf("meta: %q %v", v, ok)
	}
	if s.PonerMeta(ctx, "version_esquema", "7") == nil || s.PonerMeta(ctx, "", "x") == nil {
		t.Fatal("no se puede tocar la versión de esquema ni usar clave vacía")
	}
}

// ActualizarMeta lee y escribe en una transacción: ve el valor actual (vacío si
// no existe), un error de cambiar no escribe nada y las claves reservadas no valen.
func TestActualizarMeta(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	v, err := s.ActualizarMeta(ctx, "k", func(actual string) (string, error) {
		if actual != "" {
			t.Errorf("la clave nueva llega vacía: %q", actual)
		}
		return "uno", nil
	})
	if err != nil || v != "uno" {
		t.Fatalf("%q %v", v, err)
	}
	if v, err = s.ActualizarMeta(ctx, "k", func(actual string) (string, error) { return actual + "+dos", nil }); err != nil || v != "uno+dos" {
		t.Fatalf("%q %v", v, err)
	}
	boom := errors.New("boom")
	if _, err := s.ActualizarMeta(ctx, "k", func(string) (string, error) { return "otro", boom }); !errors.Is(err, boom) {
		t.Fatalf("el error de cambiar se devuelve: %v", err)
	}
	if got, _, _ := s.Meta(ctx, "k"); got != "uno+dos" {
		t.Fatalf("un error no escribe: %q", got)
	}
	for _, clave := range []string{"", "version_esquema"} {
		if _, err := s.ActualizarMeta(ctx, clave, func(string) (string, error) { return "x", nil }); err == nil {
			t.Fatalf("la clave %q no vale", clave)
		}
	}
}

// ---- sesiones ----

func TestSesionesGuardarLeerYFiltrar(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	completa := ses("s1", func(x *domain.Sesion) {
		x.Host, x.Repo, x.Dir, x.Rama = "ubuntu", "catalogo", "/wt/catalogo", "wf/pagos"
		x.Hilo, x.Tablero, x.Tarjeta, x.Terminal = "h1", "ig", "IG-001", "t1"
		x.ConfigDir, x.Transcript = "/cfg", "/ws/transcripts/s1.jsonl"
		x.Fin, x.Resultado, x.Cierre, x.Resumen = t0.Add(time.Hour), "terminada", domain.CierreHecho, "Se hizo el checkout."
	})
	if err := s.GuardarSesion(ctx, completa); err != nil {
		t.Fatal(err)
	}
	got, err := s.Sesion(ctx, "s1")
	if err != nil || !reflect.DeepEqual(got, completa) {
		t.Fatalf("ida y vuelta:\n got  %+v\n want %+v\n err %v", got, completa, err)
	}

	// Sin tarjeta, hilo ni repo (R1) también es una sesión de primera.
	if err := s.GuardarSesion(ctx, ses("s2", func(x *domain.Sesion) { x.Inicio = t0.Add(2 * time.Hour); x.Repo = "catalogo" })); err != nil {
		t.Fatal(err)
	}
	if err := s.GuardarSesion(ctx, ses("s3", func(x *domain.Sesion) { x.Inicio = t0.Add(3 * time.Hour); x.Origen = domain.OrigenExterna })); err != nil {
		t.Fatal(err)
	}
	if err := s.GuardarSesion(ctx, ses("o1", func(x *domain.Sesion) { x.Workspace = "otro" })); err != nil {
		t.Fatal(err)
	}

	ids := func(f FiltroSesiones) string {
		ss, err := s.ListarSesiones(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var r []string
		for _, x := range ss {
			r = append(r, x.ID)
		}
		return strings.Join(r, ",")
	}
	for nombre, c := range map[string]struct {
		f    FiltroSesiones
		want string
	}{
		"workspace, la más reciente primero": {FiltroSesiones{Workspace: "personal"}, "s3,s2,s1"},
		"otro workspace no se mezcla":        {FiltroSesiones{Workspace: "otro"}, "o1"},
		"repo":                               {FiltroSesiones{Workspace: "personal", Repo: "catalogo"}, "s2,s1"},
		"hilo":                               {FiltroSesiones{Hilo: "h1"}, "s1"},
		"tarjeta":                            {FiltroSesiones{Tablero: "ig", Tarjeta: "IG-001"}, "s1"},
		"origen":                             {FiltroSesiones{Workspace: "personal", Origen: domain.OrigenExterna}, "s3"},
		"solo vivas":                         {FiltroSesiones{Workspace: "personal", SoloVivas: true}, "s3,s2"},
		"límite":                             {FiltroSesiones{Workspace: "personal", Limite: 1}, "s3"},
	} {
		if got := ids(c.f); got != c.want {
			t.Errorf("%s: obtuve %q, quería %q", nombre, got, c.want)
		}
	}

	// Guardar de nuevo reemplaza (retomar la reabre).
	completa.Fin, completa.Resultado = time.Time{}, ""
	if err := s.GuardarSesion(ctx, completa); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Sesion(ctx, "s1"); !x.Viva() || x.Resultado != "" {
		t.Fatalf("reabrir: %+v", x)
	}

	if _, err := s.Sesion(ctx, "nada"); !errors.Is(err, ErrNoEncontrado) {
		t.Fatalf("sesión inexistente: %v", err)
	}
	if err := s.GuardarSesion(ctx, domain.Sesion{ID: "x"}); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("sesión inválida: %v", err)
	}
}

func TestSesionesPorIDsConservaOrdenYOmiteLasQueFaltan(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	for _, id := range []string{"a", "b", "c"} {
		if err := s.GuardarSesion(ctx, ses(id)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.SesionesPorIDs(ctx, []string{"c", "fantasma", "a"})
	if err != nil || len(got) != 2 || got[0].ID != "c" || got[1].ID != "a" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestSembrarSesiones(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	viva := ses("s1", func(x *domain.Sesion) { x.Tablero, x.Tarjeta = "ig", "IG-001" })
	r, err := s.SembrarSesiones(ctx, []domain.Sesion{viva, ses("s2")})
	if err != nil || r.Nuevas != 2 || len(r.Omitidas) != 0 {
		t.Fatalf("primera siembra: %+v %v", r, err)
	}
	// Lo que la memoria ya sabe no se pisa.
	if err := s.GuardarSesion(ctx, ses("s1", func(x *domain.Sesion) {
		x.Tablero, x.Tarjeta, x.Resumen, x.Repo = "ig", "IG-001", "ya resumida", "catalogo"
	})); err != nil {
		t.Fatal(err)
	}
	cerrada := viva
	cerrada.Fin, cerrada.Resultado = t0.Add(time.Hour), "terminada"
	r, err = s.SembrarSesiones(ctx, []domain.Sesion{cerrada, ses("s2")})
	if err != nil || r.Nuevas != 0 {
		t.Fatalf("segunda siembra: %+v %v", r, err)
	}
	got, _ := s.Sesion(ctx, "s1")
	if got.Resumen != "ya resumida" || got.Repo != "catalogo" {
		t.Fatalf("la siembra pisó datos de la memoria: %+v", got)
	}
	if got.Viva() || got.Resultado != "terminada" {
		t.Fatalf("la siembra debía traer el fin: %+v", got)
	}
	// Una vez con fin, no se vuelve a tocar.
	otra := viva
	otra.Fin, otra.Resultado = t0.Add(5*time.Hour), "falló"
	_, _ = s.SembrarSesiones(ctx, []domain.Sesion{otra})
	if got, _ := s.Sesion(ctx, "s1"); got.Resultado != "terminada" {
		t.Fatalf("el fin ya fijado no se cambia: %+v", got)
	}
	// Una sesión heredada inválida se salta y se cuenta; las demás se siembran.
	res, err := s.SembrarSesiones(ctx, []domain.Sesion{
		ses("s9"), {ID: "  "}, ses("s8", func(x *domain.Sesion) { x.Herramienta = "desconocida" }), ses("s7"),
	})
	if err != nil {
		t.Fatalf("una sesión inválida no debe abortar la siembra: %v", err)
	}
	if res.Nuevas != 2 || len(res.Omitidas) != 2 || res.Omitidas[0].ID != "  " || res.Omitidas[1].ID != "s8" ||
		!errors.Is(res.Omitidas[1].Err, domain.ErrMemoriaInvalida) {
		t.Fatalf("siembra con inválidas: %+v", res)
	}
	for _, id := range []string{"s9", "s7"} {
		if _, err := s.Sesion(ctx, id); err != nil {
			t.Errorf("la válida %s debía sembrarse: %v", id, err)
		}
	}
	if _, err := s.Sesion(ctx, "s8"); !errors.Is(err, ErrNoEncontrado) {
		t.Fatal("la inválida no debía escribirse")
	}
	// Con todas inválidas no hay nada que escribir y tampoco es un error.
	if res, err := s.SembrarSesiones(ctx, []domain.Sesion{{ID: ""}}); err != nil || res.Nuevas != 0 || len(res.Omitidas) != 1 {
		t.Fatalf("solo inválidas: %+v %v", res, err)
	}
}

// ---- turnos ----

func TestTurnos(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	_ = s.GuardarSesion(ctx, ses("s1"))
	_ = s.GuardarSesion(ctx, ses("o1", func(x *domain.Sesion) { x.Workspace = "otro" }))

	// Se registra el mensaje y luego se completa con la respuesta (dos escrituras del mismo turno).
	if err := s.GuardarTurno(ctx, domain.Turno{Sesion: "s1", N: 1, TS: t0, Prompt: "Arregla el webhook de pagos"}); err != nil {
		t.Fatal(err)
	}
	if err := s.GuardarTurno(ctx, domain.Turno{Sesion: "s1", N: 1, TS: t0, Prompt: "Arregla el webhook de pagos",
		Respuesta: "Listo: la firma se valida antes de parsear.", Archivos: []string{"pagos/webhook.go"}}); err != nil {
		t.Fatal(err)
	}
	_ = s.GuardarTurno(ctx, domain.Turno{Sesion: "s1", N: 2, TS: t0.Add(time.Minute), Prompt: "Ahora el checkout"})
	_ = s.GuardarTurno(ctx, domain.Turno{Sesion: "o1", N: 1, TS: t0, Prompt: "webhook de otro cliente"})

	tn, err := s.Turnos(ctx, "s1")
	if err != nil || len(tn) != 2 {
		t.Fatalf("turnos: %+v err=%v", tn, err)
	}
	if tn[0].N != 1 || tn[0].Respuesta == "" || !reflect.DeepEqual(tn[0].Archivos, []string{"pagos/webhook.go"}) || !tn[0].TS.Equal(t0) || tn[1].N != 2 {
		t.Fatalf("turnos: %+v", tn)
	}

	// El índice sigue al upsert: lo viejo (sin respuesta) no deja basura y lo nuevo se encuentra.
	rs, err := s.BuscarTurnos(ctx, "personal", "firma parsear", 10)
	if err != nil || len(rs) != 1 || rs[0].Turno.N != 1 {
		t.Fatalf("buscar en respuestas: %+v err=%v", rs, err)
	}
	// Se busca solo en el workspace pedido.
	rs, _ = s.BuscarTurnos(ctx, "personal", "webhook", 10)
	if len(rs) != 1 || rs[0].Turno.Sesion != "s1" {
		t.Fatalf("aislamiento por workspace: %+v", rs)
	}
	if rs, _ := s.BuscarTurnos(ctx, "personal", "  ", 10); len(rs) != 0 {
		t.Fatal("sin texto no hay resultados")
	}
	if s.GuardarTurno(ctx, domain.Turno{Sesion: "s1", N: 0}) == nil {
		t.Fatal("N=0 no es válido")
	}
}

// ---- observaciones y búsqueda ----

func TestObservacionIdaYVuelta(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	in := guardar(t, s, obs("Usar Binance Pay", func(o *domain.Observacion) {
		o.Tipo, o.Tema, o.Repo, o.Tarjeta, o.Hilo, o.Sesion = domain.ObsDecision, "Pagos/Webhook", "catalogo", "IG-001", "h1", "s1"
		o.Texto, o.Archivos, o.Reemplaza = "Por comisión y velocidad.", []string{"a.go", "b.go"}, "vieja"
	}))
	if in.ID == "" || in.Estado != domain.ObsVigente || in.Tema != "pagos/webhook" {
		t.Fatalf("normalizada: %+v", in)
	}
	got, err := s.Observacion(ctx, in.ID)
	if err != nil || !reflect.DeepEqual(got, in) {
		t.Fatalf("ida y vuelta:\n got  %+v\n want %+v\n err %v", got, in, err)
	}
	if _, err := s.Observacion(ctx, "nada"); !errors.Is(err, ErrNoEncontrado) {
		t.Fatalf("%v", err)
	}
	if _, err := s.GuardarObservacion(ctx, domain.Observacion{Workspace: "personal"}); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("observación inválida: %v", err)
	}

	// Guardar con el mismo id reemplaza (y el índice de texto lo sigue).
	in.Titulo, in.Texto = "Usar Stripe", "Cambio de plan."
	guardar(t, s, in)
	if rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "binance"}); len(rs) != 0 {
		t.Fatalf("el texto viejo sigue en el índice: %v", titulos(rs))
	}
	if rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "stripe"}); len(rs) != 1 {
		t.Fatalf("el texto nuevo no está en el índice: %v", titulos(rs))
	}
}

func TestBusquedaEnEspanol(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	guardar(t, s, obs("Decisión de pagos", func(o *domain.Observacion) { o.Texto = "Se usa Binance Pay; la conciliación es diaria." }))
	guardar(t, s, obs("Convención de ramas", func(o *domain.Observacion) { o.Texto = "Las ramas de trabajo salen de main." }))
	guardar(t, s, obs("Problema con CORS", func(o *domain.Observacion) { o.Texto = "El checkout falla en silencio." }))

	casos := map[string]struct {
		q    string
		want []string
	}{
		"sin tilde encuentra con tilde":  {"decision", []string{"Decisión de pagos"}},
		"con tilde encuentra sin tilde":  {"conciliacion", []string{"Decisión de pagos"}},
		"plural encuentra singular":      {"decisiones", []string{"Decisión de pagos"}},
		"singular encuentra plural":      {"rama", []string{"Convención de ramas"}},
		"plural -es":                     {"convenciones", []string{"Convención de ramas"}},
		"dos términos (todos)":           {"checkout cors", []string{"Problema con CORS"}},
		"dos términos que no coinciden":  {"checkout ramas", nil},
		"sin resultados":                 {"kubernetes", nil},
		"solo signos y palabras sueltas": {"? a ¿", nil},
		"mayúsculas":                     {"BINANCE", []string{"Decisión de pagos"}},
	}
	for nombre, c := range casos {
		rs, err := s.Buscar(ctx, Consulta{Workspace: "personal", Q: c.q})
		if err != nil {
			t.Fatalf("%s: %v", nombre, err)
		}
		if got := titulos(rs); !reflect.DeepEqual(got, append([]string{}, c.want...)) {
			t.Errorf("%s: %q → %v, quería %v", nombre, c.q, got, c.want)
		}
	}

	rs, err := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "checkout ramas", Cualquiera: true})
	if err != nil || len(rs) != 2 {
		t.Fatalf("modo cualquiera: %v err=%v", titulos(rs), err)
	}
}

func TestBusquedaNoEjecutaOperadoresDeFTS5(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	guardar(t, s, obs("Nota normal", func(o *domain.Observacion) { o.Texto = "algo de pagos y de ramas" }))
	// Texto con sintaxis de FTS5 o comillas: no debe fallar ni cambiar el significado de la consulta.
	for _, q := range []string{`pagos" OR "x`, `pagos OR`, `NEAR(pagos ramas)`, `titulo:pagos`, `pagos*`, `"sin cerrar`, `-pagos`, `(pagos`, `pagos AND NOT ramas`, `^pagos`, "pagos\x00ramas"} {
		if _, err := s.Buscar(ctx, Consulta{Workspace: "personal", Q: q}); err != nil {
			t.Errorf("consulta %q falló: %v", q, err)
		}
	}
	// «pagos AND NOT ramas» busca las tres palabras (AND/NOT son palabras, no operadores): no halla la nota porque no tiene «and» ni «not».
	if rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "pagos AND NOT ramas"}); len(rs) != 0 {
		t.Fatalf("AND/NOT se trataron como operadores: %v", titulos(rs))
	}
}

func TestConsultaFTS(t *testing.T) {
	for _, c := range []struct {
		in         string
		cualquiera bool
		want       string
	}{
		{"", false, ""},
		{"decisiones", false, `"decision"*`},
		{"pagos webhook", false, `"pago"* AND "webhook"*`},
		{"pagos/webhook", false, `"pago"* AND "webhook"*`},
		{"pagos webhook", true, `"pago"* OR "webhook"*`},
		{"a b", false, ""},
		{"go.mod", false, `"go" AND "mod"*`},
		{"base bases", false, `"base"*`},
		{`x" OR "y`, false, `"or"`},
		{"ñandú", false, `"ñandú"*`},
		{"Checkout CHECKOUT", false, `"checkout"*`},
	} {
		if got := consultaFTS(c.in, c.cualquiera); got != c.want {
			t.Errorf("consultaFTS(%q, %v) = %q, quería %q", c.in, c.cualquiera, got, c.want)
		}
	}
}

func TestBusquedaOrdenaPorPesosYDesempataPorFecha(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	// Con pocas filas bm25 no distingue (el término está en todas y su peso tiende a 0):
	// se agregan filas de relleno para que el término sea raro, como en una memoria real.
	for _, r := range []string{"alfa", "beta", "gamma", "delta", "omega", "sigma", "theta", "kappa"} {
		guardar(t, s, obs("relleno "+r, func(o *domain.Observacion) { o.Texto = "x" }))
	}
	// Mismo término en el tema, el título o el texto: pesa tema 3 > título 2 > texto 1.
	// Los tres documentos miden lo mismo (3 palabras) porque bm25 normaliza por el largo total.
	guardar(t, s, obs("uno", func(o *domain.Observacion) { o.Texto = "x webhook" }))             // en el texto
	guardar(t, s, obs("webhook", func(o *domain.Observacion) { o.Texto = "x y" }))               // en el título
	guardar(t, s, obs("dos", func(o *domain.Observacion) { o.Tema = "webhook"; o.Texto = "x" })) // en el tema
	rs, err := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "webhook"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(titulos(rs), "|"), "dos|webhook|uno"; got != want {
		t.Fatalf("orden por pesos: %q, quería %q (ranks %v)", got, want, rs)
	}
	for i := 1; i < len(rs); i++ {
		if !(rs[i-1].Rank < rs[i].Rank) {
			t.Fatalf("rank debe crecer (más negativo = más relevante): %v", rs)
		}
	}
	if rs[0].Rank >= 0 {
		t.Fatalf("bm25 es negativo: %v", rs[0].Rank)
	}

	// A igual relevancia (mismo contenido), la más reciente primero.
	s2 := nuevo(t)
	guardar(t, s2, obs("pagos", func(o *domain.Observacion) { o.Tema = "pagos"; o.TS = t0 }))
	guardar(t, s2, obs("pagos", func(o *domain.Observacion) { o.Tema = "pagos"; o.TS = t0.Add(time.Hour) }))
	guardar(t, s2, obs("pagos", func(o *domain.Observacion) { o.Tema = "pagos"; o.TS = t0.Add(-time.Hour) }))
	rs, _ = s2.Buscar(ctx, Consulta{Workspace: "personal", Q: "pagos"})
	if len(rs) != 3 || !rs[0].Observacion.TS.Equal(t0.Add(time.Hour)) || !rs[2].Observacion.TS.Equal(t0.Add(-time.Hour)) {
		t.Fatalf("desempate por fecha: %+v", rs)
	}
}

func TestBusquedaFiltros(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	guardar(t, s, obs("D1 pagos", func(o *domain.Observacion) {
		o.Tipo, o.Repo, o.Hilo, o.Tarjeta, o.Sesion, o.TS = domain.ObsDecision, "catalogo", "h1", "IG-1", "s1", t0
	}))
	guardar(t, s, obs("N1 pagos", func(o *domain.Observacion) { o.Tipo, o.Repo, o.TS = domain.ObsNota, "catalogo", t0.Add(24*time.Hour) }))
	guardar(t, s, obs("P1 pagos", func(o *domain.Observacion) {
		o.Tipo, o.Repo, o.Autor, o.TS = domain.ObsProblema, "envios", domain.AutorObsAgente("s9"), t0.Add(48*time.Hour)
	}))
	guardar(t, s, obs("A1 pagos", func(o *domain.Observacion) { o.Estado, o.TS = domain.ObsArchivada, t0.Add(72*time.Hour) }))
	guardar(t, s, obs("X pagos", func(o *domain.Observacion) { o.Workspace = "nimbo" }))

	for nombre, c := range map[string]struct {
		c    Consulta
		want string
	}{
		"todo el workspace, reciente primero (sin texto)": {Consulta{Workspace: "personal"}, "A1 pagos|P1 pagos|N1 pagos|D1 pagos"},
		"otro workspace": {Consulta{Workspace: "nimbo"}, "X pagos"},
		"tipo":           {Consulta{Workspace: "personal", Tipos: []domain.TipoObs{domain.ObsDecision, domain.ObsProblema}}, "P1 pagos|D1 pagos"},
		"estado":         {Consulta{Workspace: "personal", Estados: []domain.EstadoObs{domain.ObsArchivada}}, "A1 pagos"},
		"vigentes":       {Consulta{Workspace: "personal", Estados: []domain.EstadoObs{domain.ObsVigente}}, "P1 pagos|N1 pagos|D1 pagos"},
		"repo":           {Consulta{Workspace: "personal", Repo: "catalogo"}, "N1 pagos|D1 pagos"},
		"hilo":           {Consulta{Workspace: "personal", Hilo: "h1"}, "D1 pagos"},
		"tarjeta":        {Consulta{Workspace: "personal", Tarjeta: "IG-1"}, "D1 pagos"},
		"sesión":         {Consulta{Workspace: "personal", Sesion: "s1"}, "D1 pagos"},
		"autor":          {Consulta{Workspace: "personal", Autor: "agente:s9"}, "P1 pagos"},
		"desde":          {Consulta{Workspace: "personal", Desde: t0.Add(24 * time.Hour)}, "A1 pagos|P1 pagos|N1 pagos"},
		"hasta":          {Consulta{Workspace: "personal", Hasta: t0.Add(24 * time.Hour)}, "N1 pagos|D1 pagos"},
		"rango":          {Consulta{Workspace: "personal", Desde: t0.Add(time.Hour), Hasta: t0.Add(60 * time.Hour)}, "P1 pagos|N1 pagos"},
		"límite":         {Consulta{Workspace: "personal", Limite: 2}, "A1 pagos|P1 pagos"},
	} {
		rs, err := s.Buscar(ctx, c.c)
		if err != nil {
			t.Fatalf("%s: %v", nombre, err)
		}
		if got := strings.Join(titulos(rs), "|"); got != c.want {
			t.Errorf("%s: %q, quería %q", nombre, got, c.want)
		}
	}

	// Los filtros también se combinan con texto.
	rs, err := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "pagos", Tipos: []domain.TipoObs{domain.ObsDecision}, Repo: "catalogo"})
	if err != nil || len(rs) != 1 || rs[0].Observacion.Titulo != "D1 pagos" || rs[0].Rank >= 0 {
		t.Fatalf("texto + filtros: %+v err=%v", rs, err)
	}
	// El workspace de otra memoria no se cuela con texto.
	if rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "X"}); len(rs) != 0 {
		t.Fatalf("aislamiento por workspace: %v", titulos(rs))
	}
	if _, err := s.Buscar(ctx, Consulta{}); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("la consulta sin workspace debe rechazarse: %v", err)
	}
}

func TestCambiarEstadoObservacion(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	o := guardar(t, s, obs("Usar Binance"))
	if err := s.CambiarEstadoObservacion(ctx, o.ID, domain.ObsArchivada); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Observacion(ctx, o.ID)
	if got.Estado != domain.ObsArchivada {
		t.Fatalf("%+v", got)
	}
	// El texto sigue en el índice y se filtra por estado (no se borra: se archiva).
	rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "binance", Estados: []domain.EstadoObs{domain.ObsVigente}})
	if len(rs) != 0 {
		t.Fatal("archivada no debe salir entre las vigentes")
	}
	if rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "binance"}); len(rs) != 1 {
		t.Fatal("sin filtro de estado la archivada sí aparece")
	}
	if err := s.CambiarEstadoObservacion(ctx, o.ID, domain.ObsVigente); err != nil {
		t.Fatal(err)
	}
	if err := s.CambiarEstadoObservacion(ctx, "nada", domain.ObsVigente); !errors.Is(err, ErrNoEncontrado) {
		t.Fatalf("%v", err)
	}
	if err := s.CambiarEstadoObservacion(ctx, o.ID, "borrada"); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("%v", err)
	}
}

// El índice de texto es de contenido externo: si los triggers fallaran, el
// índice quedaría descuadrado. Se comprueba con la verificación integrada de FTS5
// tras altas, cambios y bajas directas.
func TestIndiceFTSQuedaCuadrado(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	a := guardar(t, s, obs("uno", func(o *domain.Observacion) { o.Texto = "alfa beta" }))
	guardar(t, s, obs("dos", func(o *domain.Observacion) { o.Texto = "gamma" }))
	a.Texto = "delta"
	guardar(t, s, a)
	_ = s.GuardarSesion(ctx, ses("s1"))
	_ = s.GuardarTurno(ctx, domain.Turno{Sesion: "s1", N: 1, Prompt: "alfa"})
	_ = s.GuardarTurno(ctx, domain.Turno{Sesion: "s1", N: 1, Prompt: "omega"})
	if _, err := s.esc.Exec(`DELETE FROM observaciones WHERE titulo = 'dos'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.esc.Exec(`DELETE FROM turnos`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO observaciones_fts(observaciones_fts, rank) VALUES ('integrity-check', 1)`,
		`INSERT INTO turnos_fts(turnos_fts, rank) VALUES ('integrity-check', 1)`,
	} {
		if _, err := s.esc.Exec(q); err != nil {
			t.Fatalf("índice descuadrado: %v", err)
		}
	}
	if rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "gamma"}); len(rs) != 0 {
		t.Fatal("la baja debe sacar la fila del índice")
	}
	if rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "alfa"}); len(rs) != 0 {
		t.Fatal("el texto viejo no debe seguir en el índice")
	}
}

// ---- hilos y temas ----

func TestHilos(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	h1 := domain.Hilo{ID: "h1", Workspace: "personal", Nombre: "checkout", Repos: []string{"catalogo", "api"}, Estado: domain.HiloAbierto, Creado: t0}
	h2 := domain.Hilo{ID: "h2", Workspace: "personal", Nombre: "migración", Estado: domain.HiloCerrado, Creado: t0.Add(time.Hour), Cerrado: t0.Add(2 * time.Hour)}
	h3 := domain.Hilo{ID: "h3", Workspace: "otro", Nombre: "x", Estado: domain.HiloAbierto, Creado: t0}
	for _, h := range []domain.Hilo{h1, h2, h3} {
		if err := s.GuardarHilo(ctx, h); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Hilo(ctx, "h1")
	quiero := h1
	quiero.Numero, quiero.Actualizado = 1, t0 // el número lo da el alta; la actividad, el almacén
	if err != nil || !reflect.DeepEqual(got, quiero) {
		t.Fatalf("ida y vuelta: %+v err=%v", got, err)
	}
	if got, _ := s.Hilo(ctx, "h2"); !got.Cerrado.Equal(h2.Cerrado) || got.Repos != nil {
		t.Fatalf("hilo cerrado: %+v", got)
	}
	if _, err := s.Hilo(ctx, "nada"); !errors.Is(err, ErrNoEncontrado) {
		t.Fatalf("%v", err)
	}
	ids := func(estado string) string {
		hs, err := s.ListarHilos(ctx, "personal", estado)
		if err != nil {
			t.Fatal(err)
		}
		var r []string
		for _, h := range hs {
			r = append(r, h.ID)
		}
		return strings.Join(r, ",")
	}
	if ids("") != "h2,h1" || ids(domain.HiloAbierto) != "h1" || ids(domain.HiloCerrado) != "h2" {
		t.Fatalf("listar: todos=%s abiertos=%s cerrados=%s", ids(""), ids(domain.HiloAbierto), ids(domain.HiloCerrado))
	}
	// Cerrar = guardar de nuevo.
	h1.Estado, h1.Cerrado = domain.HiloCerrado, t0.Add(3*time.Hour)
	if err := s.GuardarHilo(ctx, h1); err != nil {
		t.Fatal(err)
	}
	if ids(domain.HiloAbierto) != "" {
		t.Fatal("h1 ya está cerrado")
	}
	if err := s.GuardarHilo(ctx, domain.Hilo{ID: "x"}); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("%v", err)
	}
}

func TestTemas(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	for _, c := range [][3]string{
		{"personal", "Pagos/Webhook", "Cobros"},
		{"personal", "auth", ""},
		{"personal", "pagos/webhook", "Cobros y conciliación"}, // misma clave normalizada: actualiza
		{"otro", "x", ""},
	} {
		if err := s.GuardarTema(ctx, c[0], c[1], c[2]); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Temas(ctx, "personal")
	want := []Tema{{"auth", ""}, {"pagos/webhook", "Cobros y conciliación"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("temas: %+v err=%v", got, err)
	}
	if s.GuardarTema(ctx, "", "x", "") == nil || s.GuardarTema(ctx, "personal", " / ", "") == nil {
		t.Fatal("el tema necesita workspace y clave")
	}
}

func TestTiemposYListasVacias(t *testing.T) {
	if !tiempo(ms(time.Time{})).IsZero() {
		t.Fatal("el instante cero debe ser cero al volver")
	}
	if got := tiempo(ms(t0)); !got.Equal(t0) || got.Location() != time.UTC {
		t.Fatalf("%v", got)
	}
	if listaJSON(nil) != "[]" || jsonLista("[]") != nil || jsonLista("basura") != nil {
		t.Fatal("listas vacías")
	}
	if !reflect.DeepEqual(jsonLista(listaJSON([]string{"a", "b"})), []string{"a", "b"}) {
		t.Fatal("lista")
	}
}

func TestFijarFin(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	se := domain.Sesion{ID: "s1", Workspace: "w", Herramienta: domain.HerramientaClaude, Origen: domain.OrigenExterna, Inicio: time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC)}
	if err := s.GuardarSesion(ctx, se); err != nil {
		t.Fatal(err)
	}
	if err := s.FijarCierre(ctx, "s1", domain.CierreHecho, "resumen"); err != nil {
		t.Fatal(err)
	}
	fin := time.Date(2026, 10, 12, 11, 0, 0, 0, time.UTC)
	if err := s.FijarFin(ctx, "s1", fin, "terminada"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Sesion(ctx, "s1")
	if !got.Fin.Equal(fin) || got.Resultado != "terminada" || got.Cierre != domain.CierreHecho || got.Resumen != "resumen" {
		t.Fatalf("solo cambian el fin y el resultado: %+v", got)
	}
	if err := s.FijarFin(ctx, "s1", time.Time{}, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Sesion(ctx, "s1"); !got.Viva() || got.Resultado != "" {
		t.Fatalf("fin cero reabre la sesión: %+v", got)
	}
	if err := s.FijarFin(ctx, "no-existe", fin, "x"); !errors.Is(err, ErrNoEncontrado) {
		t.Fatalf("sesión inexistente: %v", err)
	}
}

// BorrarMeta quita la clave; borrar una inexistente no es error y la versión de
// esquema no se toca.
func TestBorrarMeta(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	if err := s.PonerMeta(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	if err := s.BorrarMeta(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Meta(ctx, "k"); ok {
		t.Fatal("la clave debe desaparecer")
	}
	if err := s.BorrarMeta(ctx, "k"); err != nil {
		t.Fatalf("borrar una clave que no existe no es error: %v", err)
	}
	if s.BorrarMeta(ctx, "version_esquema") == nil || s.BorrarMeta(ctx, "") == nil {
		t.Fatal("no se puede borrar la versión de esquema ni usar clave vacía")
	}
	if v, ok, _ := s.Meta(ctx, "version_esquema"); !ok || v != strconv.Itoa(versionEsquema) {
		t.Fatalf("la versión de esquema debe seguir: %q %v", v, ok)
	}
}
