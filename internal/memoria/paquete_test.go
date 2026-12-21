package memoria

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// guardarObs escribe una observación del cierre en la memoria del workspace.
func guardarObs(t *testing.T, s *Servicio, ws string, tipo domain.TipoObs, titulo, texto string, mutar ...func(*domain.Observacion)) domain.Observacion {
	t.Helper()
	o := domain.Observacion{Workspace: ws, Autor: domain.AutorObsCierre, Tipo: tipo, Titulo: titulo, Texto: texto}
	for _, m := range mutar {
		m(&o)
	}
	res, err := s.Observar(context.Background(), Peticion{Observacion: o})
	if err != nil {
		t.Fatal(err)
	}
	return res.Observacion
}

func enRepo(r string) func(*domain.Observacion) { return func(o *domain.Observacion) { o.Repo = r } }
func enHilo(h string) func(*domain.Observacion) { return func(o *domain.Observacion) { o.Hilo = h } }
func ctema(x string) func(*domain.Observacion)  { return func(o *domain.Observacion) { o.Tema = x } }
func deSesion(x string) func(*domain.Observacion) {
	return func(o *domain.Observacion) { o.Sesion = x }
}
func deTarjeta(x string) func(*domain.Observacion) {
	return func(o *domain.Observacion) { o.Tarjeta = x }
}

func conPaquete(t *testing.T, s *Servicio, ws string, chars int) {
	t.Helper()
	if _, err := s.GuardarConfig(context.Background(), ws, domain.ConfigMemoria{PaqueteChars: chars}); err != nil {
		t.Fatal(err)
	}
}

func posiciones(t *testing.T, texto string, marcas ...string) []int {
	t.Helper()
	out := make([]int, len(marcas))
	for i, m := range marcas {
		out[i] = strings.Index(texto, m)
		if out[i] < 0 {
			t.Fatalf("falta %q en:\n%s", m, texto)
		}
	}
	return out
}

func TestPaqueteTrae_LasSeccionesEnOrden(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	guardarObs(t, s, "personal", domain.ObsConvencion, "Tests con testify", "Los tests usan testify y tablas.", enRepo("catalogo"), ctema("tests"))
	guardarObs(t, s, "personal", domain.ObsConvencion, "Commits en español", "Mensajes de commit en español.", ctema("commits")) // todo el workspace
	guardarObs(t, s, "personal", domain.ObsConvencion, "Otra regla", "Regla del repo web.", enRepo("web"))                       // no es de este repo
	guardarObs(t, s, "personal", domain.ObsDecision, "Usar cola para el webhook", "porque reintenta solo", enRepo("catalogo"), ctema("pagos/webhook"))
	guardarObs(t, s, "personal", domain.ObsDecision, "Decisión de web", "no aplica", enRepo("web"))
	guardarObs(t, s, "personal", domain.ObsResumenSesion, "Resumen", "Se migró el checkout a la nueva API.", enRepo("catalogo"), deSesion("anterior"))
	guardarObs(t, s, "personal", domain.ObsProblema, "El stock se desincroniza", "El stock se desincroniza con dos pestañas.", enRepo("catalogo"))

	in := EntradaPaquete{Workspace: "personal", Sesion: "actual", Repo: "catalogo", Tarjeta: "PER-001",
		TextoTarjeta: func(int) string { return "# Tarjeta PER-001: Mapa\nTablero Personal · columna En curso\n" }}
	p, err := s.Paquete(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	pos := posiciones(t, p.Texto, "# Tarjeta PER-001", "## Convenciones vigentes", "## Decisiones vigentes", "## Últimas sesiones", "## Problemas abiertos", "Commits: no escribas ids")
	for i := 1; i < len(pos); i++ {
		if pos[i] <= pos[i-1] {
			t.Fatalf("secciones fuera de orden %v:\n%s", pos, p.Texto)
		}
	}
	for _, quiere := range []string{
		"[tests] Los tests usan testify", "[commits] Mensajes de commit en español", // convenciones del repo y de todo el workspace
		"[pagos/webhook] Usar cola para el webhook. Por qué: porque reintenta solo",
		"· Se migró el checkout", "El stock se desincroniza con dos pestañas",
	} {
		if !strings.Contains(p.Texto, quiere) {
			t.Errorf("falta %q en:\n%s", quiere, p.Texto)
		}
	}
	for _, noQuiere := range []string{"Regla del repo web", "Decisión de web"} {
		if strings.Contains(p.Texto, noQuiere) {
			t.Errorf("no debería estar %q (es de otro repo)", noQuiere)
		}
	}
	if len(p.Secciones) != 5 || p.Secciones[0].Nombre != domain.SeccionTarjeta || p.Secciones[4].Nombre != domain.SeccionProblemas {
		t.Fatalf("secciones: %+v", p.Secciones)
	}
	if len(p.Observaciones) != 5 { // 2 convenciones, 1 decisión, 1 resumen y 1 problema
		t.Fatalf("observaciones del paquete: %v", p.Observaciones)
	}
	if p.Presupuesto != 10000 || p.Chars != utf8.RuneCountInString(p.Texto) {
		t.Fatalf("presupuesto %d, chars %d", p.Presupuesto, p.Chars)
	}
}

func TestPaqueteSinNadaSoloLleva_ElModoDeCommits(t *testing.T) {
	s := nuevoServicio(t)
	p, err := s.Paquete(context.Background(), EntradaPaquete{Workspace: "personal", Repo: "catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Texto != domain.LineaModoCommits(domain.CommitsInvisible, "") || len(p.Observaciones) != 0 {
		t.Fatalf("paquete vacío: %q", p.Texto)
	}
	// En modo visible dice cómo citar la tarjeta.
	if _, err := s.GuardarConfig(context.Background(), "personal", domain.ConfigMemoria{Commits: domain.CommitsVisible}); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Paquete(context.Background(), EntradaPaquete{Workspace: "personal", Tarjeta: "PER-001", TextoTarjeta: func(int) string { return "# T" }})
	if !strings.Contains(p.Texto, "refs PER-001") {
		t.Fatalf("modo visible: %q", p.Texto)
	}
}

func TestPaqueteNoIncluyeLoReemplazadoNiArchivado(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	vieja := guardarObs(t, s, "personal", domain.ObsDecision, "Usar polling", "simple", enRepo("api"), ctema("sync"))
	guardarObs(t, s, "personal", domain.ObsDecision, "Usar webhook en vez de polling", "más barato", enRepo("api"), ctema("sync"))
	arch := guardarObs(t, s, "personal", domain.ObsProblema, "Problema ya resuelto", "x", enRepo("api"))
	if _, err := s.CambiarEstado(ctx, "personal", arch.ID, domain.ObsArchivada); err != nil {
		t.Fatal(err)
	}
	p, err := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Repo: "api"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.Texto, "Usar polling") || strings.Contains(p.Texto, "Problema ya resuelto") || !strings.Contains(p.Texto, "Usar webhook en vez de polling") {
		t.Fatalf("solo lo vigente:\n%s", p.Texto)
	}
	for _, id := range p.Observaciones {
		if id == vieja.ID || id == arch.ID {
			t.Fatalf("lo no vigente no se anota como enviado: %v", p.Observaciones)
		}
	}
}

func TestPaqueteDelHiloAntesQueDelRepo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	guardarObs(t, s, "personal", domain.ObsDecision, "Decisión del repo", "x", enRepo("catalogo"))
	guardarObs(t, s, "personal", domain.ObsDecision, "Decisión del hilo checkout", "y", enRepo("catalogo"), enHilo("h1"))
	guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", "Lunes: se armó el carrito.", enRepo("catalogo"), enHilo("h1"), deSesion("lunes"))
	guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", "Miércoles: se armó el pago.", enRepo("catalogo"), enHilo("h1"), deSesion("miercoles"))
	guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", "Sesión de otro tema del mismo repo.", enRepo("catalogo"), deSesion("otra"))

	p, err := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "viernes", Repo: "catalogo", Hilo: "h1"})
	if err != nil {
		t.Fatal(err)
	}
	// La tercera sesión del hilo recibe los resúmenes de las dos anteriores, y solo esos.
	for _, quiere := range []string{"Lunes: se armó el carrito", "Miércoles: se armó el pago", "Decisión del hilo checkout"} {
		if !strings.Contains(p.Texto, quiere) {
			t.Errorf("falta %q:\n%s", quiere, p.Texto)
		}
	}
	for _, no := range []string{"Sesión de otro tema", "Decisión del repo"} {
		if strings.Contains(p.Texto, no) {
			t.Errorf("con hilo no va %q:\n%s", no, p.Texto)
		}
	}

	// Sin hilo: lo del repo.
	p, _ = s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "viernes", Repo: "catalogo"})
	for _, quiere := range []string{"Sesión de otro tema", "Decisión del repo", "Lunes: se armó el carrito"} {
		if !strings.Contains(p.Texto, quiere) {
			t.Errorf("sin hilo falta %q:\n%s", quiere, p.Texto)
		}
	}
	// Un hilo sin resúmenes ni decisiones todavía cae al repo.
	p, _ = s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "viernes", Repo: "catalogo", Hilo: "nuevo"})
	if !strings.Contains(p.Texto, "Decisión del repo") || !strings.Contains(p.Texto, "Sesión de otro tema") {
		t.Fatalf("hilo vacío cae al repo:\n%s", p.Texto)
	}
}

func TestPaqueteSoloLasTresUltimasSesionesYSinLaPropia(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	for i := 1; i <= 5; i++ {
		guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", fmt.Sprintf("resumen número %d", i), enRepo("catalogo"), deSesion(fmt.Sprintf("s%d", i)))
	}
	p, _ := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "s5", Repo: "catalogo"})
	// Excluye la propia (5) y toma las 3 más recientes de las demás: 4, 3, 2.
	for _, quiere := range []string{"resumen número 4", "resumen número 3", "resumen número 2"} {
		if !strings.Contains(p.Texto, quiere) {
			t.Errorf("falta %q:\n%s", quiere, p.Texto)
		}
	}
	for _, no := range []string{"resumen número 5", "resumen número 1"} {
		if strings.Contains(p.Texto, no) {
			t.Errorf("sobra %q:\n%s", no, p.Texto)
		}
	}
	if p.Secciones[3].Items != 3 {
		t.Fatalf("sesiones: %+v", p.Secciones[3])
	}
	// Más recientes primero.
	if a, b := strings.Index(p.Texto, "número 4"), strings.Index(p.Texto, "número 3"); a > b {
		t.Fatalf("más reciente primero:\n%s", p.Texto)
	}
}

func TestPaqueteConTarjetaNoRepiteSusDecisiones(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	guardarObs(t, s, "personal", domain.ObsDecision, "Decisión de la tarjeta", "ya sale en su sección", enRepo("api"), deTarjeta("PER-001"))
	guardarObs(t, s, "personal", domain.ObsDecision, "Decisión del repo", "va aquí", enRepo("api"))
	conT := EntradaPaquete{Workspace: "personal", Repo: "api", Tarjeta: "PER-001", TextoTarjeta: func(int) string { return "# Tarjeta PER-001" }}
	p, _ := s.Paquete(ctx, conT)
	if strings.Contains(p.Texto, "Decisión de la tarjeta") || !strings.Contains(p.Texto, "Decisión del repo") {
		t.Fatalf("con tarjeta:\n%s", p.Texto)
	}
	// Sin sección de tarjeta sí se muestran todas.
	p, _ = s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Repo: "api", Tarjeta: "PER-001"})
	if !strings.Contains(p.Texto, "Decisión de la tarjeta") {
		t.Fatalf("sin sección de tarjeta:\n%s", p.Texto)
	}
}

func TestEntregarPaqueteAnotaLoEnviadoYPaqueteNo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	a := guardarObs(t, s, "personal", domain.ObsConvencion, "Regla", "Una regla", enRepo("api"))
	b := guardarObs(t, s, "personal", domain.ObsProblema, "Pendiente", "Algo pendiente", enRepo("api"))
	mem, _ := s.Almacenes.De("personal")
	in := EntradaPaquete{Workspace: "personal", Sesion: "s1", Repo: "api"}

	if _, err := s.Paquete(ctx, in); err != nil {
		t.Fatal(err)
	}
	if e, _ := mem.Enviadas(ctx, "s1"); len(e) != 0 {
		t.Fatalf("previsualizar no anota nada: %v", e)
	}
	p, err := s.EntregarPaquete(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := mem.Enviadas(ctx, "s1")
	if len(e) != 2 || !e[a.ID] || !e[b.ID] || len(p.Observaciones) != 2 {
		t.Fatalf("enviadas %v, observaciones del paquete %v", e, p.Observaciones)
	}
	// Reenviarlo (SessionStart tras compactar) recalcula el mismo paquete y no duplica filas.
	p2, err := s.EntregarPaquete(ctx, in)
	if err != nil || p2.Texto != p.Texto {
		t.Fatalf("reenviar: mismo paquete (err=%v)", err)
	}
	if e, _ := mem.Enviadas(ctx, "s1"); len(e) != 2 {
		t.Fatalf("idempotente: %v", e)
	}
}

// Lo que no cabe se deja fuera, pero el paquete nunca supera el presupuesto.
func TestPaqueteNuncaSuperaElPresupuesto(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	largo := strings.Repeat("ñandú corre rápido por la pradera. ", 40) // texto con multibyte, ~1400 caracteres
	for i := 0; i < 60; i++ {
		guardarObs(t, s, "personal", domain.ObsConvencion, fmt.Sprintf("Convención %d", i), largo, enRepo("api"))
		guardarObs(t, s, "personal", domain.ObsDecision, fmt.Sprintf("Decisión %d", i), largo, enRepo("api"), ctema(fmt.Sprintf("tema/%d", i)))
		guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", fmt.Sprintf("Sesión %d: %s", i, largo), enRepo("api"), deSesion(fmt.Sprintf("s%d", i)))
		guardarObs(t, s, "personal", domain.ObsProblema, fmt.Sprintf("Problema %d", i), largo, enRepo("api"))
	}
	enorme := strings.Repeat("Tarjeta enorme con ñ y acentos áéí. ", 2000)
	for _, chars := range []int{domain.PaqueteCharsMin, 1500, 2500, 4000, domain.PaqueteCharsDefecto, 30000, domain.PaqueteCharsMax} {
		conPaquete(t, s, "personal", chars)
		for _, conTarjeta := range []bool{false, true} {
			in := EntradaPaquete{Workspace: "personal", Sesion: "nueva", Repo: "api", Tarjeta: "PER-001"}
			if conTarjeta {
				in.TextoTarjeta = func(tope int) string {
					if tope > 0 && utf8.RuneCountInString(enorme) > tope {
						return string([]rune(enorme)[:tope]) // quien llama respeta el tope que le dan
					}
					return enorme
				}
			}
			p, err := s.Paquete(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			if n := utf8.RuneCountInString(p.Texto); n > chars || p.Chars != n || p.Presupuesto != chars {
				t.Fatalf("paquete_chars=%d tarjeta=%v: ocupa %d (chars=%d, presupuesto=%d)", chars, conTarjeta, n, p.Chars, p.Presupuesto)
			}
			if !utf8.ValidString(p.Texto) {
				t.Fatalf("paquete_chars=%d: texto UTF-8 inválido", chars)
			}
			// El modo de commits va siempre, también cuando todo lo demás llena el presupuesto.
			if !strings.HasSuffix(p.Texto, domain.LineaModoCommits(domain.CommitsInvisible, "PER-001")) {
				t.Fatalf("paquete_chars=%d: falta la línea de commits al final:\n...%s", chars, p.Texto[max(0, len(p.Texto)-200):])
			}
			// Y cada sección respeta su tope.
			for _, sc := range p.Secciones {
				if sc.Chars > sc.Tope {
					t.Fatalf("paquete_chars=%d: la sección %s ocupa %d y su tope es %d", chars, sc.Nombre, sc.Chars, sc.Tope)
				}
			}
		}
	}
}

func TestPaqueteTopesPorSeccionSegunLaTabla(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	largo := strings.Repeat("palabra ", 60)
	for i := 0; i < 40; i++ {
		guardarObs(t, s, "personal", domain.ObsConvencion, fmt.Sprintf("C%d", i), largo, enRepo("api"))
		guardarObs(t, s, "personal", domain.ObsDecision, fmt.Sprintf("D%d", i), largo, enRepo("api"))
		guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", strings.Repeat(largo, 4), enRepo("api"), deSesion(fmt.Sprintf("s%d", i)))
		guardarObs(t, s, "personal", domain.ObsProblema, fmt.Sprintf("P%d", i), largo, enRepo("api"))
	}
	conPaquete(t, s, "personal", 10000)
	p, err := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "x", Repo: "api", Tarjeta: "T",
		TextoTarjeta: func(tope int) string {
			t := strings.Repeat("t", 9000)
			if tope > 0 && tope < len(t) {
				return t[:tope]
			}
			return t
		}})
	if err != nil {
		t.Fatal(err)
	}
	// 10 000 menos la línea de commits, repartido 35 / 15 / 20 / 20 / 10 (con las 5 pidiendo de más).
	disponible := 10000 - utf8.RuneCountInString(domain.LineaModoCommits(domain.CommitsInvisible, "T")+"\n")
	quiere := map[string]int{
		domain.SeccionTarjeta: disponible * 35 / 100, domain.SeccionConvenciones: disponible * 15 / 100,
		domain.SeccionDecisiones: disponible * 20 / 100, domain.SeccionUltimasSesion: disponible * 20 / 100, domain.SeccionProblemas: disponible * 10 / 100,
	}
	for _, sc := range p.Secciones {
		if d := sc.Tope - quiere[sc.Nombre]; d < 0 || d > 3 { // el redondeo se reparte entre las que aún piden
			t.Errorf("%s: tope %d, quiere %d", sc.Nombre, sc.Tope, quiere[sc.Nombre])
		}
		if sc.Chars == 0 || sc.Chars > sc.Tope {
			t.Errorf("%s: ocupa %d de %d", sc.Nombre, sc.Chars, sc.Tope)
		}
	}
	if p.Secciones[3].Items != 3 {
		t.Errorf("a lo más 3 sesiones: %+v", p.Secciones[3])
	}
}

func TestPaqueteReparteLoQueUnaSeccionNoLlena(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	largo := strings.Repeat("regla ", 50)
	for i := 0; i < 80; i++ { // solo decisiones: nada más pide espacio
		guardarObs(t, s, "personal", domain.ObsDecision, fmt.Sprintf("D%d", i), largo, enRepo("api"))
	}
	conPaquete(t, s, "personal", 10000)
	p, err := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Repo: "api"})
	if err != nil {
		t.Fatal(err)
	}
	dec := p.Secciones[2]
	if dec.Tope <= 2000 || dec.Chars <= 2000 {
		t.Fatalf("la sección de decisiones recibe lo que las demás no usan, no solo su 20%%: %+v", dec)
	}
	if p.Chars < 9000 {
		t.Fatalf("el presupuesto se aprovecha cuando hay material: %d", p.Chars)
	}
	// Más recientes primero.
	if a, b := strings.Index(p.Texto, "D79"), strings.Index(p.Texto, "D78"); a < 0 || a > b {
		t.Fatalf("lo más reciente primero:\n%s", p.Texto[:300])
	}
}

func TestPaqueteUnElementoGrandeSeCorta_NoSeOmite(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	guardarObs(t, s, "personal", domain.ObsProblema, "Problema", strings.Repeat("x", 5000), enRepo("api"))
	conPaquete(t, s, "personal", domain.PaqueteCharsMin)
	p, _ := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Repo: "api"})
	if !strings.Contains(p.Texto, "## Problemas abiertos") || p.Secciones[4].Items != 1 {
		t.Fatalf("el problema entra, cortado a la línea máxima:\n%s", p.Texto)
	}
	if !strings.Contains(p.Texto, "…") {
		t.Fatalf("lo cortado se marca:\n%s", p.Texto)
	}
}

func TestPaqueteRespetaLaConfigDelWorkspaceYNoSeMezclanWorkspaces(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	for i := 0; i < 30; i++ {
		guardarObs(t, s, "personal", domain.ObsDecision, fmt.Sprintf("Decisión personal %d", i), strings.Repeat("a ", 200), enRepo("api"))
	}
	guardarObs(t, s, "empresa", domain.ObsDecision, "Decisión de la empresa", "no debe cruzar", enRepo("api"))
	conPaquete(t, s, "personal", 2000)
	p, _ := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Repo: "api"})
	if p.Chars > 2000 || p.Presupuesto != 2000 {
		t.Fatalf("config del workspace: %d de %d", p.Chars, p.Presupuesto)
	}
	if strings.Contains(p.Texto, "empresa") {
		t.Fatalf("lo de otro workspace no se cruza:\n%s", p.Texto)
	}
	// El otro workspace conserva su propio defecto.
	if q, _ := s.Paquete(ctx, EntradaPaquete{Workspace: "empresa", Repo: "api"}); q.Presupuesto != 10000 || !strings.Contains(q.Texto, "Decisión de la empresa") {
		t.Fatalf("empresa: %+v", q)
	}
}

func TestConfigMemoriaGuardaYValida(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	c, err := s.Config(ctx, "personal")
	if err != nil || c.PorMensaje != domain.MensajeConservador || c.PaqueteChars != 10000 || c.Commits != domain.CommitsInvisible {
		t.Fatalf("defectos: %+v %v", c, err)
	}
	got, err := s.GuardarConfig(ctx, "personal", domain.ConfigMemoria{PorMensaje: domain.MensajeAmplio, PaqueteChars: 5000})
	if err != nil || got.Commits != domain.CommitsInvisible {
		t.Fatalf("guardar: %+v %v", got, err)
	}
	if c, _ = s.Config(ctx, "personal"); c.PorMensaje != domain.MensajeAmplio || c.PaqueteChars != 5000 {
		t.Fatalf("se lee lo guardado: %+v", c)
	}
	if _, err := s.GuardarConfig(ctx, "personal", domain.ConfigMemoria{PaqueteChars: 5}); err == nil {
		t.Fatal("paquete_chars fuera de rango debe fallar")
	}
	if c, _ = s.Config(ctx, "personal"); c.PaqueteChars != 5000 {
		t.Fatalf("un guardado inválido no pisa lo anterior: %+v", c)
	}
	// Otro workspace no se ve afectado.
	if c, _ = s.Config(ctx, "empresa"); c.PorMensaje != domain.MensajeConservador {
		t.Fatalf("empresa: %+v", c)
	}
	// Una configuración dañada en disco se avisa, no se ignora en silencio.
	mem, _ := s.Almacenes.De("personal")
	if err := mem.PonerMeta(ctx, ClaveConfig, "{no es json"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config(ctx, "personal"); err == nil {
		t.Fatal("la configuración dañada debe dar error")
	}
}

func TestAcomodarCortaSinRomperUTF8YRespetaElTope(t *testing.T) {
	items := []elemento{{texto: strings.Repeat("ñ", 400)}, {texto: "segundo"}}
	for tope := 0; tope < 700; tope += 7 {
		texto, usados, _ := acomodar("Título", items, tope, false)
		if utf8.RuneCountInString(texto) > tope || !utf8.ValidString(texto) {
			t.Fatalf("tope %d: ocupa %d", tope, utf8.RuneCountInString(texto))
		}
		if (texto == "") != (len(usados) == 0) {
			t.Fatalf("tope %d: texto %q con %d usados", tope, texto, len(usados))
		}
		texto, _, _ = acomodar("Título", items, tope, true)
		if utf8.RuneCountInString(texto) > tope {
			t.Fatalf("equitativo, tope %d: ocupa %d", tope, utf8.RuneCountInString(texto))
		}
	}
	if texto, _, demanda := acomodar("Vacío", nil, 100, false); texto != "" || demanda != 0 {
		t.Fatal("sin elementos no hay sección")
	}
}

// Una sesión sin repo recibe solo lo que vale para todo el workspace, en todas
// las secciones (convenciones, decisiones, sesiones previas y problemas): lo de
// cada repo no le concierne. Una sesión de un repo recibe lo suyo y lo del
// workspace entero, nunca lo de otro repo.
func TestPaqueteDeUnaSesionSinRepoSoloTraeLoDelWorkspaceEntero(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	for _, r := range []string{"api", ""} {
		suf := " " + r
		if r == "" {
			suf = " (workspace)"
		}
		guardarObs(t, s, "personal", domain.ObsConvencion, "Convención"+suf, "Convención"+suf, enRepo(r))
		guardarObs(t, s, "personal", domain.ObsDecision, "Decisión"+suf, "porque"+suf, enRepo(r))
		guardarObs(t, s, "personal", domain.ObsProblema, "Problema"+suf, "Problema"+suf, enRepo(r))
		guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", "Resumen de sesión"+suf, enRepo(r), deSesion("ant"+suf))
	}

	sinRepo, err := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "nueva"})
	if err != nil {
		t.Fatal(err)
	}
	for _, quiere := range []string{"Convención (workspace)", "Decisión (workspace)", "Problema (workspace)", "Resumen de sesión (workspace)"} {
		if !strings.Contains(sinRepo.Texto, quiere) {
			t.Errorf("sin repo debe traer %q:\n%s", quiere, sinRepo.Texto)
		}
	}
	if strings.Contains(sinRepo.Texto, " api") {
		t.Errorf("sin repo no trae lo de un repo:\n%s", sinRepo.Texto)
	}

	enApi, err := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "nueva", Repo: "api"})
	if err != nil {
		t.Fatal(err)
	}
	for _, quiere := range []string{"Convención api", "Convención (workspace)", "Decisión api", "Decisión (workspace)", "Problema api", "Problema (workspace)", "Resumen de sesión api"} {
		if !strings.Contains(enApi.Texto, quiere) {
			t.Errorf("en api debe traer %q:\n%s", quiere, enApi.Texto)
		}
	}
}

// La configuración tiene tres capas: defectos de amnesia < `memoria:` del yaml
// del workspace < lo guardado por la API, campo a campo.
func TestConfigMemoriaSuperponeYamlYLoGuardado(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	s.Defectos = func(ws string) domain.ConfigMemoria {
		if ws == "personal" {
			return domain.ConfigMemoria{PaqueteChars: 4000, Commits: domain.CommitsVisible}
		}
		return domain.ConfigMemoria{}
	}
	c, err := s.Config(ctx, "personal")
	if err != nil || c.PaqueteChars != 4000 || c.Commits != domain.CommitsVisible || c.PorMensaje != domain.MensajeConservador {
		t.Fatalf("yaml sobre los defectos: %+v %v", c, err)
	}
	if c, _ = s.Config(ctx, "empresa"); c.PaqueteChars != domain.PaqueteCharsDefecto || c.Commits != domain.CommitsInvisible {
		t.Fatalf("otro workspace no hereda el yaml de este: %+v", c)
	}
	// Lo guardado manda solo en los campos que fija; el resto sigue al yaml.
	got, err := s.GuardarConfig(ctx, "personal", domain.ConfigMemoria{PorMensaje: domain.MensajeAmplio, Commits: domain.CommitsInvisible})
	if err != nil || got.PorMensaje != domain.MensajeAmplio || got.Commits != domain.CommitsInvisible || got.PaqueteChars != 4000 {
		t.Fatalf("guardar: %+v %v", got, err)
	}
	// Si el yaml cambia, lo que la persona no fijó lo sigue.
	s.Defectos = func(string) domain.ConfigMemoria { return domain.ConfigMemoria{PaqueteChars: 7000} }
	if c, _ = s.Config(ctx, "personal"); c.PaqueteChars != 7000 || c.PorMensaje != domain.MensajeAmplio {
		t.Fatalf("lo no fijado sigue al yaml: %+v", c)
	}
	// Un yaml inválido no deja pasar un guardado: se valida el resultado efectivo.
	s.Defectos = func(string) domain.ConfigMemoria { return domain.ConfigMemoria{PaqueteChars: 5} }
	if _, err := s.GuardarConfig(ctx, "empresa", domain.ConfigMemoria{PorMensaje: domain.MensajeAmplio}); err == nil {
		t.Fatal("la configuración efectiva inválida debe fallar")
	}
}
