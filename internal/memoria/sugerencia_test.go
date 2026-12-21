package memoria

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

func conModo(t *testing.T, s *Servicio, ws string, modo domain.ModoMensaje) {
	t.Helper()
	if _, err := s.GuardarConfig(context.Background(), ws, domain.ConfigMemoria{PorMensaje: modo}); err != nil {
		t.Fatal(err)
	}
}

func lineas(texto string) []string {
	if texto == "" {
		return nil
	}
	return strings.Split(texto, "\n")
}

func TestTerminosDePrompt(t *testing.T) {
	casos := []struct {
		prompt string
		quiere []string
	}{
		{"", nil},
		{"hola, ¿cómo estás?", nil}, // todo son palabras de parada
		{"¿Por qué usamos cola en el webhook de pagos?", []string{"usamos", "cola", "webhook", "pagos"}},
		{"Qué DECIDIMOS sobre pagos/webhook y api.go?", []string{"decidimos", "pagos/webhook", "api.go"}},
		{"revisa el checkout-v2 por favor", []string{"revisa", "checkout-v2"}},
		{"la la la tabla tabla Tabla", []string{"tabla"}}, // sin repetidos, en minúsculas
		{"mira https://ejemplo.com/ruta y 12345", []string{}},
		{"snake_case_name y a-b", []string{"snake_case_name"}}, // «a-b» tiene menos de 4 letras
		{"necesito que hagas esto para mañana", []string{"mañana"}},
		{"`config.yaml`, (docker-compose).", []string{"config.yaml", "docker-compose"}},
	}
	for _, c := range casos {
		got := TerminosDePrompt(c.prompt)
		if len(got) == 0 && len(c.quiere) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.quiere) {
			t.Errorf("%q: %v, quiere %v", c.prompt, got, c.quiere)
		}
	}
	var largo []string
	for i := 0; i < 50; i++ {
		largo = append(largo, "palabra"+strconv.Itoa(i)+"x")
	}
	if got := TerminosDePrompt(strings.Join(largo, " ")); len(got) != maxTerminos {
		t.Errorf("tope de términos: %d", len(got))
	}
}

func TestLineaSugerencia(t *testing.T) {
	o := domain.Observacion{Tipo: domain.ObsDecision, Titulo: "Usar cola para el webhook", Texto: "porque\nreintenta   solo"}
	if got := LineaSugerencia(o); got != "decision · Usar cola para el webhook — porque reintenta solo" {
		t.Fatalf("formato: %q", got)
	}
	// El título suele ser el comienzo del texto: no se repite.
	n := domain.Observacion{Tipo: domain.ObsNota, Titulo: "Migración escrita…", Texto: "Migración escrita para los estados nuevos"}
	if got := LineaSugerencia(n); got != "nota · Migración escrita para los estados nuevos" {
		t.Fatalf("título prefijo: %q", got)
	}
	if got := LineaSugerencia(domain.Observacion{Tipo: domain.ObsProblema, Titulo: "Solo título"}); got != "problema · Solo título" {
		t.Fatalf("sin texto: %q", got)
	}
	largo := domain.Observacion{Tipo: domain.ObsConvencion, Titulo: strings.Repeat("ñ", 100), Texto: strings.Repeat("é", 500)}
	got := LineaSugerencia(largo)
	if utf8.RuneCountInString(got) != 160 || !strings.HasSuffix(got, "…") || !utf8.ValidString(got) || strings.Contains(got, "\n") {
		t.Fatalf("recorte a 160: %d %q", utf8.RuneCountInString(got), got)
	}
}

// siembra una memoria con cosas conocidas y devuelve el servicio.
func memoriaConocida(t *testing.T) *Servicio {
	t.Helper()
	s := nuevoServicio(t)
	guardarObs(t, s, "personal", domain.ObsDecision, "Usar cola para el webhook de pagos", "porque reintenta solo si el banco falla", enRepo("api"), ctema("pagos/webhook"))
	guardarObs(t, s, "personal", domain.ObsConvencion, "Errores con errors.Join", "Los errores se unen con errors.Join", enRepo("api"), ctema("errores"))
	guardarObs(t, s, "personal", domain.ObsNota, "Receta de pan", "La masa madre reposa doce horas", enRepo("web"))
	return s
}

func TestSugerenciaConservadoraEncuentraElTemaConocido(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	got, err := s.Sugerencia(ctx, "personal", "s1", "api", "¿por qué usamos cola en el webhook de pagos?")
	if err != nil {
		t.Fatal(err)
	}
	ls := lineas(got)
	if len(ls) == 0 || len(ls) > 3 {
		t.Fatalf("entre 1 y 3 líneas: %q", got)
	}
	if !strings.HasPrefix(ls[0], "decision · Usar cola para el webhook de pagos — porque reintenta solo") {
		t.Fatalf("primera línea: %q", ls[0])
	}
	for _, l := range ls {
		if utf8.RuneCountInString(l) > 160 {
			t.Fatalf("línea de más de 160: %q", l)
		}
	}
	// Lo ya enviado en la sesión no se repite.
	if again, _ := s.Sugerencia(ctx, "personal", "s1", "api", "¿por qué usamos cola en el webhook de pagos?"); again != "" {
		t.Fatalf("no se repite en la misma sesión: %q", again)
	}
	// Otra sesión sí lo recibe.
	if otra, _ := s.Sugerencia(ctx, "personal", "s2", "api", "¿por qué usamos cola en el webhook de pagos?"); otra == "" {
		t.Fatal("otra sesión debe recibirla")
	}
}

func TestSugerenciaNoAgregaNadaSinCoincidencia(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	for _, p := range []string{"", "hola", "gracias, perfecto", "¿qué tal el clima en Caracas?", "ok ok ok"} {
		if got, err := s.Sugerencia(ctx, "personal", "s1", "api", p); err != nil || got != "" {
			t.Errorf("%q → %q (%v)", p, got, err)
		}
	}
	// Una memoria vacía tampoco.
	if got, err := nuevoServicio(t).Sugerencia(ctx, "personal", "s1", "api", "webhook de pagos"); err != nil || got != "" {
		t.Errorf("memoria vacía: %q %v", got, err)
	}
}

func TestSugerenciaApagadaNoConsultaNiAnotaNada(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	conModo(t, s, "personal", domain.MensajeApagado)
	if got, err := s.Sugerencia(ctx, "personal", "s1", "api", "¿por qué usamos cola en el webhook de pagos?"); err != nil || got != "" {
		t.Fatalf("apagado: %q %v", got, err)
	}
	mem, _ := s.Almacenes.De("personal")
	if e, _ := mem.Enviadas(ctx, "s1"); len(e) != 0 {
		t.Fatalf("apagado no anota nada: %v", e)
	}
	if _, ok, _ := mem.Meta(ctx, ClaveRangosRecientes); ok {
		t.Fatal("apagado no consulta: no hay rangos recientes")
	}
}

func TestSugerenciaNoRepiteLoQueYaLlevaElPaquete(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	if _, err := s.EntregarPaquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "s1", Repo: "api"}); err != nil {
		t.Fatal(err)
	}
	// La decisión viajó en el paquete de s1: el mensaje no la repite.
	if got, _ := s.Sugerencia(ctx, "personal", "s1", "api", "¿por qué usamos cola en el webhook de pagos?"); got != "" {
		t.Fatalf("ya la tiene: %q", got)
	}
	// Una sesión que no la recibió, sí.
	if got, _ := s.Sugerencia(ctx, "personal", "s2", "api", "¿por qué usamos cola en el webhook de pagos?"); got == "" {
		t.Fatal("s2 no la tenía")
	}
}

func TestSugerenciaConservadoraExigeTituloOTema_AmplioNo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	// La palabra solo aparece en el texto, no en el título ni en el tema.
	guardarObs(t, s, "personal", domain.ObsNota, "Revisión semanal", "Se habló de la facturación electrónica y sus plazos", enRepo("api"))
	p := "dime lo de la facturación electrónica"

	if got, _ := s.Sugerencia(ctx, "personal", "s1", "api", p); got != "" {
		t.Fatalf("conservador exige acierto en título o tema: %q", got)
	}
	conModo(t, s, "personal", domain.MensajeAmplio)
	if got, _ := s.Sugerencia(ctx, "personal", "s1", "api", p); !strings.Contains(got, "Revisión semanal") {
		t.Fatalf("amplio acepta el acierto en el texto: %q", got)
	}
}

func TestSugerenciaTituloYTemaAciertanConPluralYAcentos(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	guardarObs(t, s, "personal", domain.ObsDecision, "Migración de estados", "Se hace en dos pasos", enRepo("api"), ctema("db/migraciones"))
	for i, p := range []string{"cómo van las migraciones?", "qué hacemos con la migracion", "revisa db/migraciones"} {
		if got, _ := s.Sugerencia(ctx, "personal", fmt.Sprintf("s%d", i), "api", p); !strings.Contains(got, "Migración de estados") {
			t.Errorf("%q → %q", p, got)
		}
	}
}

func TestSugerenciaTopeDeLineasPorModo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	for i := 0; i < 10; i++ {
		guardarObs(t, s, "personal", domain.ObsNota, fmt.Sprintf("Cache de sesiones variante %d", i), "cache de sesiones con redis", enRepo("api"))
	}
	p := "cómo funciona la cache de sesiones"
	got, _ := s.Sugerencia(ctx, "personal", "a", "api", p)
	if n := len(lineas(got)); n != 3 {
		t.Fatalf("conservador: 3 líneas, hubo %d:\n%s", n, got)
	}
	conModo(t, s, "personal", domain.MensajeAmplio)
	got, _ = s.Sugerencia(ctx, "personal", "b", "api", p)
	if n := len(lineas(got)); n != 6 {
		t.Fatalf("amplio: 6 líneas, hubo %d:\n%s", n, got)
	}
}

func TestSugerenciaPrefiereElRepoDeLaSesion(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	// La del otro repo coincide mejor (título y tema), pero la sesión es de «api».
	guardarObs(t, s, "personal", domain.ObsDecision, "Cola de pagos con reintentos", "texto", enRepo("web"), ctema("pagos/cola"))
	guardarObs(t, s, "personal", domain.ObsNota, "Cola de pagos con reintentos en el api", "texto", enRepo("api"))
	got, _ := s.Sugerencia(ctx, "personal", "s1", "api", "cola de pagos con reintentos pagos/cola")
	ls := lineas(got)
	if len(ls) != 2 || !strings.HasPrefix(ls[0], "nota · Cola de pagos con reintentos en el api") || !strings.HasPrefix(ls[1], "decision · Cola de pagos") {
		t.Fatalf("primero el repo de la sesión:\n%s", got)
	}
}

func TestSugerenciaSoloVigentesYDelWorkspace(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	vieja := guardarObs(t, s, "personal", domain.ObsDecision, "Usar polling para sincronizar", "simple", enRepo("api"), ctema("sync"))
	guardarObs(t, s, "personal", domain.ObsDecision, "Usar webhook para sincronizar", "más barato", enRepo("api"), ctema("sync"))
	arch := guardarObs(t, s, "personal", domain.ObsNota, "Sincronizar a mano", "ya no", enRepo("api"))
	if _, err := s.CambiarEstado(ctx, "personal", arch.ID, domain.ObsArchivada); err != nil {
		t.Fatal(err)
	}
	guardarObs(t, s, "empresa", domain.ObsDecision, "Sincronizar con la nube de la empresa", "secreto", enRepo("api"))
	got, _ := s.Sugerencia(ctx, "personal", "s1", "api", "cómo sincronizar los datos")
	if !strings.Contains(got, "Usar webhook") || strings.Contains(got, "polling") || strings.Contains(got, "a mano") || strings.Contains(got, "empresa") {
		t.Fatalf("solo lo vigente del workspace:\n%s", got)
	}
	_ = vieja
}

// siembra la ventana de rank recientes del workspace.
func ponerRangos(t *testing.T, s *Servicio, ws string, rangos ...float64) {
	t.Helper()
	partes := make([]string, len(rangos))
	for i, f := range rangos {
		partes[i] = strconv.FormatFloat(f, 'g', -1, 64)
	}
	mem, _ := s.Almacenes.De(ws)
	if err := mem.PonerMeta(context.Background(), ClaveRangosRecientes, strings.Join(partes, ",")); err != nil {
		t.Fatal(err)
	}
}

func rangosGuardados(t *testing.T, s *Servicio, ws string) []float64 {
	t.Helper()
	mem, _ := s.Almacenes.De(ws)
	v, _, _ := mem.Meta(context.Background(), ClaveRangosRecientes)
	var out []float64
	for _, p := range strings.Split(v, ",") {
		if f, err := strconv.ParseFloat(p, 64); err == nil {
			out = append(out, f)
		}
	}
	return out
}

func TestSugerenciaUmbralRelativoALaVaraDelWorkspace(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	p := "¿por qué usamos cola en el webhook de pagos?"

	// Un historial de coincidencias enormes deja lo de ahora muy por debajo del 60 %.
	ponerRangos(t, s, "personal", -1000, -1000, -1000, -1000, -1000)
	if got, _ := s.Sugerencia(ctx, "personal", "s1", "api", p); got != "" {
		t.Fatalf("lejos de lo habitual no es fuerte: %q", got)
	}
	if r := rangosGuardados(t, s, "personal"); len(r) != 6 || r[5] > -1e-9 || r[5] < -50 {
		t.Fatalf("la consulta se anota en la ventana (rank por acierto): %v", r)
	}
	// Con un historial flojo, lo de ahora lo supera.
	ponerRangos(t, s, "personal", -0.0000001, -0.0000001, -0.0000001)
	if got, _ := s.Sugerencia(ctx, "personal", "s2", "api", p); got == "" {
		t.Fatal("un resultado que supera lo habitual es fuerte")
	}
}

func TestVaraEsLaMedianaYLaVentanaEsAcotada(t *testing.T) {
	for _, c := range []struct {
		in     []float64
		quiere float64
	}{
		{nil, 0},
		{[]float64{-2}, -2},
		{[]float64{-1.8, -1}, -1.4},
		{[]float64{-9, -1, -2}, -2},
		{[]float64{-100, -1, -1.2, -1.1}, -1.15},
	} {
		if got := varaDe(c.in); math.Abs(got-c.quiere) > 1e-9 {
			t.Errorf("varaDe(%v) = %v, quiere %v", c.in, got, c.quiere)
		}
	}
	s, ctx := memoriaConocida(t), context.Background()
	semilla := make([]float64, ventanaVara+10)
	for i := range semilla {
		semilla[i] = -1
	}
	ponerRangos(t, s, "personal", semilla...)
	if _, err := s.Sugerencia(ctx, "personal", "s1", "api", "¿por qué usamos cola en el webhook de pagos?"); err != nil {
		t.Fatal(err)
	}
	if r := rangosGuardados(t, s, "personal"); len(r) != ventanaVara {
		t.Fatalf("la ventana se acota a %d: %d", ventanaVara, len(r))
	}
	// Un valor dañado o positivo en meta se ignora, no rompe.
	mem, _ := s.Almacenes.De("personal")
	_ = mem.PonerMeta(ctx, ClaveRangosRecientes, "x,3,-1,,")
	if got, err := s.Sugerencia(ctx, "personal", "s2", "api", "¿por qué usamos cola en el webhook de pagos?"); err != nil || got == "" {
		t.Fatalf("meta dañada: %q %v", got, err)
	}
}

func TestAciertosCuentaLosTokensQueAciertanDeVerdad(t *testing.T) {
	o := domain.Observacion{Titulo: "Usar cola para el webhook de pagos", Texto: "Reintenta solo; errors.Join en el api", Tema: "pagos/webhook"}
	casos := []struct {
		q      string
		quiere int
	}{
		{"webhook", 1},
		{"pagos/webhook", 2},               // dos tokens: «pagos» y «webhook»
		{"errors.join", 2},                 // dos tokens que aciertan
		{"revisa webhook hicimos ayer", 1}, // el relleno no acierta
		{"colas pago webhooks", 3},         // plural y prefijo
		{"reintentar", 0},                  // ni «reintenta» entero ni por prefijo de la raíz
		{"decisión", 0},
	}
	for _, c := range casos {
		if got := aciertos(memstore.TokensConsulta(c.q), o); got != c.quiere {
			t.Errorf("%q: %d, quiere %d", c.q, got, c.quiere)
		}
	}
}

func TestEsFuerteUsaElFactorSobreRankNegativo(t *testing.T) {
	// vara = -10: conservador (0,6) exige rank ≤ -6; amplio (0,4) exige rank ≤ -4.
	if !esFuerte(-6, -10, 0.6) || !esFuerte(-9, -10, 0.6) || esFuerte(-5.9, -10, 0.6) {
		t.Fatal("umbral conservador")
	}
	if !esFuerte(-4, -10, 0.4) || esFuerte(-3.9, -10, 0.4) {
		t.Fatal("umbral amplio")
	}
	// Con rank negativo un factor menor es más laxo: amplio no puede exigir más que conservador.
	if reglasAmplio.umbral >= reglasConservador.umbral || reglasAmplio.exigeTituloTema || reglasAmplio.exigeCobertura {
		t.Fatalf("amplio debe ser más laxo que conservador: %+v %+v", reglasConservador, reglasAmplio)
	}
	if reglasConservador.lineas != 3 || reglasConservador.umbral != 0.6 || !reglasConservador.exigeTituloTema || !reglasConservador.exigeCobertura ||
		reglasAmplio.lineas != 6 || reglasAmplio.umbral != 0.4 {
		t.Fatalf("parámetros de §6: %+v %+v", reglasConservador, reglasAmplio)
	}
}

// El contexto por mensaje no puede frenar al agente: sin tiempo, no manda nada.
func TestSugerenciaRespetaElPlazo(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	p := "¿por qué usamos cola en el webhook de pagos?"
	s.PlazoSugerencia = time.Nanosecond
	ini := time.Now()
	got, err := s.Sugerencia(ctx, "personal", "s1", "api", p)
	if err != nil || got != "" {
		t.Fatalf("sin tiempo no se manda nada, y no es un error: %q %v", got, err)
	}
	if d := time.Since(ini); d > 200*time.Millisecond {
		t.Fatalf("no debe esperar de más: %v", d)
	}
	mem, _ := s.Almacenes.De("personal")
	if e, _ := mem.Enviadas(ctx, "s1"); len(e) != 0 {
		t.Fatalf("lo no enviado no se anota: %v", e)
	}

	// Un contexto ya cancelado tampoco manda nada.
	s.PlazoSugerencia = 0
	cancelado, cancelar := context.WithCancel(ctx)
	cancelar()
	if got, err := s.Sugerencia(cancelado, "personal", "s1", "api", p); err != nil || got != "" {
		t.Fatalf("cancelado: %q %v", got, err)
	}
}

func TestSugerenciaEsRapidaConUnaMemoriaGrande(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	mem, _ := s.Almacenes.De("personal")
	for i := 0; i < 600; i++ {
		_, err := mem.GuardarObservacion(ctx, domain.Observacion{
			Workspace: "personal", Autor: domain.AutorObsCierre, Tipo: domain.ObsNota, Repo: "api", TS: time.Now(),
			Titulo: fmt.Sprintf("Nota %d sobre el módulo %d", i, i%17), Texto: strings.Repeat("contenido de relleno del módulo ", 20),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	guardarObs(t, s, "personal", domain.ObsDecision, "Usar cola para el webhook de pagos", "reintenta", enRepo("api"), ctema("pagos/webhook"))
	// El plazo es de 50 ms: con una base de 600 observaciones debe caber con holgura
	// (se toma el mejor de varios intentos para no depender de un tropiezo del sistema).
	mejor := time.Hour
	var got string
	for i := 0; i < 5; i++ {
		ini := time.Now()
		got, _ = s.Sugerencia(ctx, "personal", fmt.Sprintf("s%d", i), "api", "qué decidimos sobre el webhook de pagos")
		mejor = min(mejor, time.Since(ini))
		if got == "" {
			t.Fatalf("intento %d: debió encontrar la decisión", i)
		}
	}
	if mejor > PlazoSugerencia {
		t.Fatalf("la sugerencia tardó %v, más que el plazo de %v", mejor, PlazoSugerencia)
	}
}

// Regresión: la vara del mejor rank no puede ser un trinquete que solo baja por
// culpa de un mensaje largo. La consulta es una O de hasta 16 términos y su bm25
// es la suma de los aciertos: un mensaje largo que acierta muchos términos dejaba
// en meta un rank muy negativo, y desde ahí ninguna pregunta normal volvía a
// pasar el 0,6 en todo el workspace. El rank se normaliza por términos acertados.
func TestSugerenciaUnMensajeLargoNoSubeLaVaraParaSiempre(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	palabras := []string{"alfombra", "bufanda", "cascada", "dinamo", "escalera", "faro", "glaciar", "hamaca", "isla", "jirafa", "kiosco", "laguna", "molino"}
	guardarObs(t, s, "personal", domain.ObsNota, strings.Join(palabras, " "), strings.Join(palabras, " ")+" "+strings.Join(palabras, " "), enRepo("api"), ctema(strings.Join(palabras[:4], "-")))
	largo := "revisa " + strings.Join(palabras, " ") + " completo"
	if got, _ := s.Sugerencia(ctx, "personal", "largo", "api", largo); got == "" {
		t.Fatal("el mensaje largo debía encontrar su nota")
	}
	// Preguntar después por un tema conocido sigue funcionando.
	got, _ := s.Sugerencia(ctx, "personal", "normal", "api", "¿por qué usamos cola en el webhook de pagos?")
	if !strings.HasPrefix(got, "decision · Usar cola para el webhook de pagos") {
		t.Fatalf("tras un mensaje largo, la pregunta normal debe seguir pasando: %q", got)
	}
	// Y lo que se guarda es el rank por acierto, no la suma.
	for _, f := range rangosGuardados(t, s, "personal") {
		if f > -1e-9 || f < -5 {
			t.Fatalf("se guarda el rank por acierto, no la suma: %v", f)
		}
	}
}

// Regresión (revisión de M1.6): normalizar por los términos del mensaje no
// quitaba el trinquete. «errors.join» es un solo término del mensaje pero dos
// tokens de FTS, y las palabras de relleno que pasan el filtro («usamos»,
// «revisa», «hicimos», «ayer») diluían el rank de cualquier pregunta natural.
// Tras una consulta de identificador, la pregunta canónica devolvía "" para
// siempre en el workspace.
func TestSugerenciaTrasUnIdentificadorLaPreguntaCanonicaSigueFuncionando(t *testing.T) {
	for _, ident := range []string{"errors.join", "pagos/webhook", "errores/errors.join"} {
		s, ctx := memoriaConocida(t), context.Background()
		if got, err := s.Sugerencia(ctx, "personal", "ident", "api", ident); err != nil || got == "" {
			t.Fatalf("%s: la consulta de identificador debía encontrar algo: %q %v", ident, got, err)
		}
		got, _ := s.Sugerencia(ctx, "personal", "canonica", "api", "¿por qué usamos cola en el webhook de pagos?")
		if !strings.HasPrefix(got, "decision · Usar cola para el webhook de pagos") {
			t.Fatalf("tras %q la pregunta canónica debe pasar: %q", ident, got)
		}
		// Y una con relleno, de otra sesión.
		got, _ = s.Sugerencia(ctx, "personal", "relleno", "api", "oye revisa cómo quedó lo del webhook de pagos que hicimos ayer")
		if !strings.HasPrefix(got, "decision · Usar cola para el webhook de pagos") {
			t.Fatalf("tras %q una pregunta con relleno debe pasar: %q", ident, got)
		}
	}
}

// Regresión: una consulta de una palabra rara que acierta muy fuerte no deja una
// vara inalcanzable para una pregunta con relleno.
func TestSugerenciaTrasUnaPalabraRaraUnaPreguntaConRellenoSigueFuncionando(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	guardarObs(t, s, "personal", domain.ObsNota, "Zarzuela", "zarzuela zarzuela zarzuela", enRepo("api"), ctema("zarzuela"))
	if got, _ := s.Sugerencia(ctx, "personal", "rara", "api", "zarzuela"); !strings.Contains(got, "Zarzuela") {
		t.Fatalf("la palabra rara debía encontrar su nota: %q", got)
	}
	for i, p := range []string{
		"¿por qué usamos cola en el webhook de pagos?",
		"oye revisa cómo quedó lo del webhook de pagos que hicimos ayer",
		"necesitamos revisar mañana el webhook de pagos que usamos",
	} {
		got, _ := s.Sugerencia(ctx, "personal", fmt.Sprintf("n%d", i), "api", p)
		if !strings.HasPrefix(got, "decision · Usar cola para el webhook de pagos") {
			t.Errorf("%q tras la palabra rara: %q", p, got)
		}
	}
}

// Pasar muchas veces por consultas muy fuertes no deja la vara pegada: la
// ventana se renueva y lo normal vuelve a pasar.
func TestSugerenciaLaVaraSeRecuperaDeUnaRachaDeConsultasFuertes(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	ponerRangos(t, s, "personal", -50, -50, -50)
	var got string
	for i := 0; i < 2*ventanaVara && got == ""; i++ {
		got, _ = s.Sugerencia(ctx, "personal", fmt.Sprintf("s%d", i), "api", "¿por qué usamos cola en el webhook de pagos?")
	}
	if got == "" {
		t.Fatal("la vara debía recuperarse al renovarse la ventana")
	}
}

// «Anotado» implica «entregado»: si el plazo vence justo después de anotar lo
// enviado, no se manda nada y la anotación se deshace; esa sesión lo recibe luego.
func TestSugerenciaQueVenceTrasAnotarNoDejaObservacionesPerdidas(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	p := "¿por qué usamos cola en el webhook de pagos?"
	s.PlazoSugerencia = 200 * time.Millisecond
	s.trasAnotarEnviadas = func() { time.Sleep(250 * time.Millisecond) }
	if got, err := s.Sugerencia(ctx, "personal", "s1", "api", p); err != nil || got != "" {
		t.Fatalf("vencido tras anotar no manda nada: %q %v", got, err)
	}
	mem, _ := s.Almacenes.De("personal")
	if e, _ := mem.Enviadas(ctx, "s1"); len(e) != 0 {
		t.Fatalf("lo no entregado no queda anotado: %v", e)
	}
	// Con tiempo, la misma sesión sí la recibe (no se perdió).
	s.trasAnotarEnviadas = nil
	if got, _ := s.Sugerencia(ctx, "personal", "s1", "api", p); !strings.HasPrefix(got, "decision · Usar cola") {
		t.Fatalf("la sesión aún debe recibirla: %q", got)
	}
	if e, _ := mem.Enviadas(ctx, "s1"); len(e) != 1 {
		t.Fatalf("entregado queda anotado: %v", e)
	}
}

// rankPorAciertoDe es el rank por acierto que tendría la mejor coincidencia del
// mensaje en el workspace, tal como lo mide Sugerir.
func rankPorAciertoDe(t *testing.T, s *Servicio, ws, prompt string) float64 {
	t.Helper()
	terminos := TerminosDePrompt(prompt)
	tokens := memstore.TokensConsulta(strings.Join(terminos, " "))
	mem, _ := s.Almacenes.De(ws)
	rs, err := mem.Buscar(context.Background(), memstore.Consulta{
		Workspace: ws, Q: strings.Join(terminos, " "), Cualquiera: true,
		Estados: []domain.EstadoObs{domain.ObsVigente}, Limite: candidatosSug,
	})
	if err != nil || len(rs) == 0 {
		t.Fatalf("sin resultados para %q: %v", prompt, err)
	}
	return rs[0].Rank / float64(max(1, aciertos(tokens, rs[0].Observacion)))
}

// Regresión (revisión de M1.6): con rank negativo, `rank ≤ umbral × vara` con
// 0,8 pedía más que con 0,6, así que «amplio» devolvía menos que «conservador»
// con los mismos datos. Todo lo que devuelve conservador lo devuelve amplio, para
// cualquier vara y cualquier mensaje.
func TestSugerenciaAmplioContieneLoDeConservador(t *testing.T) {
	prompts := []string{
		"¿por qué usamos cola en el webhook de pagos?",
		"oye revisa cómo quedó lo del webhook de pagos que hicimos ayer",
		"los pagos de mañana se hacen manual",
		"cómo van los errores con errors.join",
		"dime lo de la masa madre",
	}
	devuelveConservador := 0
	for _, p := range prompts {
		base := rankPorAciertoDe(t, memoriaConocida(t), "personal", p)
		for _, f := range []float64{0.3, 0.5, 0.6, 0.7, 0.8, 0.9, 1, 1.5, 3} {
			s, ctx := memoriaConocida(t), context.Background()
			semilla := make([]float64, ventanaVara)
			for i := range semilla {
				semilla[i] = base / f
			}
			ponerRangos(t, s, "personal", semilla...)
			cons, _ := s.Sugerencia(ctx, "personal", "c", "api", p)
			conModo(t, s, "personal", domain.MensajeAmplio)
			ponerRangos(t, s, "personal", semilla...)
			amp, _ := s.Sugerencia(ctx, "personal", "a", "api", p)
			enAmplio := map[string]bool{}
			for _, l := range lineas(amp) {
				enAmplio[l] = true
			}
			for _, l := range lineas(cons) {
				devuelveConservador++
				if !enAmplio[l] {
					t.Errorf("%q con la vara = rank/%v: conservador devuelve %q y amplio no (amplio: %q)", p, f, l, amp)
				}
			}
		}
	}
	if devuelveConservador == 0 {
		t.Fatal("la prueba no ejercita nada: conservador nunca devolvió líneas")
	}
}

// Con tope de líneas, lo de conservador sigue dentro de lo de amplio: amplio
// pone primero lo que pasaría en conservador.
func TestSugerenciaAmplioConservaLasLineasDeConservadorConTope(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	// Tres del repo de otra sesión que pasan conservador, y muchas del repo de la
	// sesión que pasan solo amplio (acierto en el texto, no en título ni tema).
	for i := 0; i < 3; i++ {
		guardarObs(t, s, "personal", domain.ObsDecision, fmt.Sprintf("Facturación electrónica regla %d", i), "plazos de la facturación electrónica", enRepo("web"))
	}
	for i := 0; i < 8; i++ {
		guardarObs(t, s, "personal", domain.ObsNota, fmt.Sprintf("Reunión semanal %d", i), "se habló de facturación electrónica y de plazos", enRepo("api"))
	}
	p := "facturación electrónica plazos"
	cons, _ := s.Sugerencia(ctx, "personal", "c", "api", p)
	conModo(t, s, "personal", domain.MensajeAmplio)
	amp, _ := s.Sugerencia(ctx, "personal", "a", "api", p)
	if len(lineas(cons)) != 3 {
		t.Fatalf("conservador debía dar 3 líneas: %q", cons)
	}
	enAmplio := map[string]bool{}
	for _, l := range lineas(amp) {
		enAmplio[l] = true
	}
	for _, l := range lineas(cons) {
		if !enAmplio[l] {
			t.Errorf("conservador devuelve %q y amplio no:\n%s", l, amp)
		}
	}
}

// Regresión (revisión de M1.6): «coincidencia fuerte» era «una palabra no común
// del mensaje aparece en el título o el tema». Tras una racha de consultas
// canónicas fuertes, un mensaje con una sola palabra incidental en el título
// inyectaba una observación sin relación. Conservador pide cobertura de la
// consulta: al menos 2 aciertos (1 si la consulta tiene solo uno o dos tokens).
func TestSugerenciaConservadorNoSugiereConUnaSolaPalabraIncidental(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	for i := 0; i < 12; i++ {
		got, _ := s.Sugerencia(ctx, "personal", fmt.Sprintf("racha%d", i), "api", "¿por qué usamos cola en el webhook de pagos?")
		if got == "" {
			t.Fatalf("la consulta canónica %d debía sugerir", i)
		}
	}
	for i, p := range []string{"arregla el error del botón", "los pagos de mañana se hacen manual"} {
		if got, _ := s.Sugerencia(ctx, "personal", fmt.Sprintf("inc%d", i), "api", p); got != "" {
			t.Errorf("%q: una palabra incidental en el título no es coincidencia fuerte: %q", p, got)
		}
	}
	// Y la pregunta canónica de otra sesión sigue pasando.
	if got, _ := s.Sugerencia(ctx, "personal", "otra", "api", "¿por qué usamos cola en el webhook de pagos?"); got == "" {
		t.Fatal("la cobertura no debe cerrar la pregunta canónica")
	}
}

func TestAciertosMinimos(t *testing.T) {
	for n, quiere := range map[int]int{0: 0, 1: 1, 2: 1, 3: 2, 4: 2, 10: 2} {
		if got := aciertosMinimos(n); got != quiere {
			t.Errorf("aciertosMinimos(%d) = %d, quiere %d", n, got, quiere)
		}
	}
}
