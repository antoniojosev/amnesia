package memoria

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

type reflejoFalso struct {
	llamadas []llamadaReflejo
	err      error
	ignora   bool
}

type llamadaReflejo struct {
	tablero      string
	autor        domain.Autor
	obs          domain.Observacion
	alternativas []string
}

func (r *reflejoFalso) Reflejar(_ context.Context, tablero string, autor domain.Autor, o domain.Observacion, alt []string) (bool, error) {
	r.llamadas = append(r.llamadas, llamadaReflejo{tablero, autor, o, alt})
	return !r.ignora && r.err == nil, r.err
}

func TestObservarGuardaYNormaliza(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	res, err := s.Observar(ctx, Peticion{Observacion: domain.Observacion{
		Workspace: "personal", Autor: domain.AutorObsAgente("s1"), Tipo: domain.ObsDecision,
		Titulo: "  Usar cola para el webhook ", Texto: " porque reintenta ", Tema: " Pagos / Webhook ", Repo: "api",
	}, Alternativas: []string{"síncrono", " ", "cron"}})
	if err != nil {
		t.Fatal(err)
	}
	o := res.Observacion
	if o.ID == "" || o.Estado != domain.ObsVigente || o.TS.IsZero() || o.Tema != "pagos/webhook" || o.Titulo != "Usar cola para el webhook" {
		t.Fatalf("normalización: %+v", o)
	}
	if !strings.Contains(o.Texto, "porque reintenta") || !strings.HasSuffix(o.Texto, "Alternativas descartadas: síncrono; cron") {
		t.Fatalf("las alternativas se guardan al final del texto: %q", o.Texto)
	}
	if res.Reflejada || res.ErrReflejo != nil {
		t.Fatalf("sin tarjeta no se refleja: %+v", res)
	}
	got, err := s.Observacion(ctx, "personal", o.ID)
	if err != nil || !reflect.DeepEqual(got, o) {
		t.Fatalf("lectura: %+v err=%v", got, err)
	}
	// El tema nuevo queda dado de alta para el cierre.
	temas, _ := s.Temas(ctx, "personal")
	if len(temas) != 1 || temas[0].Clave != "pagos/webhook" || len(temas[0].Cadenas) != 1 {
		t.Fatalf("temas: %+v", temas)
	}
}

func TestObservarValidaYRecorta(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	base := domain.Observacion{Workspace: "personal", Autor: domain.AutorObsPersona, Tipo: domain.ObsNota, Titulo: "x"}
	mala := func(mut func(*domain.Observacion)) error {
		o := base
		mut(&o)
		_, err := s.Observar(ctx, Peticion{Observacion: o})
		return err
	}
	for nombre, mut := range map[string]func(*domain.Observacion){
		"sin workspace": func(o *domain.Observacion) { o.Workspace = "" },
		"sin título":    func(o *domain.Observacion) { o.Titulo = " " },
		"tipo raro":     func(o *domain.Observacion) { o.Tipo = "chisme" },
		"autor raro":    func(o *domain.Observacion) { o.Autor = "cualquiera" },
		"tema enorme":   func(o *domain.Observacion) { o.Tema = strings.Repeat("a", MaxTema+1) },
	} {
		if err := mala(mut); !errors.Is(err, domain.ErrMemoriaInvalida) {
			t.Errorf("%s: debería ser ErrMemoriaInvalida: %v", nombre, err)
		}
	}
	if err := mala(func(o *domain.Observacion) { o.Workspace = "../x" }); !errors.Is(err, memstore.ErrWorkspaceInvalido) {
		t.Errorf("un workspace que no sirve de carpeta se rechaza: %v", err)
	}

	largo := base
	largo.Titulo, largo.Texto = strings.Repeat("ñ", MaxTitulo+50), strings.Repeat("é", MaxTextoObs)
	largo.Archivos = make([]string, MaxArchivosObs+10)
	for i := range largo.Archivos {
		largo.Archivos[i] = "f" + string(rune('a'+i%26)) + ".go"
	}
	res, err := s.Observar(ctx, Peticion{Observacion: largo})
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(res.Observacion.Titulo)); n != MaxTitulo+1 || !strings.HasSuffix(res.Observacion.Titulo, "…") {
		t.Errorf("título recortado a %d caracteres: %d", MaxTitulo, n)
	}
	if n := len(res.Observacion.Texto); n > MaxTextoObs+len("…") || !strings.HasSuffix(res.Observacion.Texto, "…") {
		t.Errorf("texto recortado: %d", n)
	}
	if len(res.Observacion.Archivos) != MaxArchivosObs {
		t.Errorf("archivos: %d", len(res.Observacion.Archivos))
	}
}

func TestObservarReemplazaPorTema(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	dec := func(titulo, repo string) Resultado {
		r, err := s.Observar(ctx, Peticion{Observacion: domain.Observacion{
			Workspace: "personal", Autor: domain.AutorObsPersona, Tipo: domain.ObsDecision, Tema: "pagos/webhook", Repo: repo, Titulo: titulo,
		}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	v1, web := dec("síncrono", "api"), dec("en web", "web")
	v2 := dec("con cola", "api")
	if !reflect.DeepEqual(v2.Reemplazadas, []string{v1.Observacion.ID}) || v2.Observacion.Reemplaza != v1.Observacion.ID {
		t.Fatalf("v2: %+v", v2)
	}
	if o, _ := s.Observacion(ctx, "personal", v1.Observacion.ID); o.Estado != domain.ObsReemplazada {
		t.Fatalf("v1: %+v", o)
	}
	if o, _ := s.Observacion(ctx, "personal", web.Observacion.ID); o.Estado != domain.ObsVigente {
		t.Fatalf("otro repo: %+v", o)
	}
	temas, _ := s.Temas(ctx, "personal")
	if len(temas) != 1 || len(temas[0].Cadenas) != 2 {
		t.Fatalf("una cadena por repo: %+v", temas)
	}
	var api Cadena
	for _, c := range temas[0].Cadenas {
		if c.Repo == "api" {
			api = c
		}
	}
	if len(api.Versiones) != 2 || api.Versiones[0].Titulo != "síncrono" || api.Versiones[0].Estado != domain.ObsReemplazada ||
		api.Versiones[1].Titulo != "con cola" || api.Versiones[1].Reemplaza != v1.Observacion.ID || api.Tipo != domain.ObsDecision {
		t.Fatalf("la cadena v1 → v2: %+v", api)
	}
}

func TestObservarRefleja(t *testing.T) {
	ctx := context.Background()
	s := nuevoServicio(t)
	rf := &reflejoFalso{}
	s.Reflejo = rf
	mem, _ := s.Almacenes.De("personal")
	if err := mem.GuardarSesion(ctx, domain.Sesion{ID: "s1", Workspace: "personal", Herramienta: domain.HerramientaClaude,
		Origen: domain.OrigenAmnesia, Tablero: "per", Tarjeta: "PER-1", Inicio: s.ahora()}); err != nil {
		t.Fatal(err)
	}
	obsTarjeta := domain.Observacion{Workspace: "personal", Autor: domain.AutorObsAgente("s1"), Tipo: domain.ObsDecision,
		Titulo: "Filtrar por estado", Texto: "DEC-032", Tarjeta: "PER-1", Sesion: "s1"}

	// El tablero sale de la sesión si la petición no lo trae.
	res, err := s.Observar(ctx, Peticion{Observacion: obsTarjeta, Alternativas: []string{"radio fijo"}})
	if err != nil || !res.Reflejada || res.ErrReflejo != nil || len(rf.llamadas) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	l := rf.llamadas[0]
	if l.tablero != "per" || l.autor != (domain.Autor{Tipo: domain.AutorAgente, ID: "s1"}) || l.obs.ID != res.Observacion.ID ||
		l.obs.Texto != "DEC-032" || !reflect.DeepEqual(l.alternativas, []string{"radio fijo"}) {
		t.Fatalf("lo que ve el hub (sin las alternativas pegadas al texto): %+v", l)
	}
	if !strings.Contains(res.Observacion.Texto, "radio fijo") {
		t.Fatalf("la memoria sí guarda las alternativas: %q", res.Observacion.Texto)
	}

	// Tablero e autor explícitos ganan.
	explicito := domain.Autor{Tipo: domain.AutorAgente, ID: "s1", Persona: "olga"}
	if _, err := s.Observar(ctx, Peticion{Observacion: obsTarjeta, Tablero: "otro", Autor: explicito}); err != nil {
		t.Fatal(err)
	}
	if l := rf.llamadas[1]; l.tablero != "otro" || l.autor != explicito {
		t.Fatalf("%+v", l)
	}

	// Sin tarjeta no hay reflejo; con tarjeta pero sin tablero conocido tampoco (queda local).
	sinTarjeta := obsTarjeta
	sinTarjeta.Tarjeta = ""
	huerfana := obsTarjeta
	huerfana.Sesion = "desconocida"
	for _, o := range []domain.Observacion{sinTarjeta, huerfana} {
		if r, err := s.Observar(ctx, Peticion{Observacion: o}); err != nil || r.Reflejada || r.ErrReflejo != nil {
			t.Fatalf("%+v %v", r, err)
		}
	}
	if len(rf.llamadas) != 2 {
		t.Fatalf("llamadas: %d", len(rf.llamadas))
	}

	// Un tipo sin equivalente en el hub: se guarda y no se marca como reflejada.
	rf.ignora = true
	if r, err := s.Observar(ctx, Peticion{Observacion: obsTarjeta, Tablero: "per"}); err != nil || r.Reflejada {
		t.Fatalf("%+v %v", r, err)
	}

	// Si el hub falla, la memoria igual guarda: es la fuente.
	rf.ignora, rf.err = false, errors.New("hub caído")
	r, err := s.Observar(ctx, Peticion{Observacion: obsTarjeta, Tablero: "per"})
	if err != nil || r.Reflejada || r.ErrReflejo == nil {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := s.Observacion(ctx, "personal", r.Observacion.ID); err != nil {
		t.Fatalf("debe estar guardada: %v", err)
	}
}

func TestObservarSinReflejoConfiguradoSoloGuarda(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	r, err := s.Observar(ctx, Peticion{Tablero: "per", Observacion: domain.Observacion{
		Workspace: "personal", Autor: domain.AutorObsPersona, Tipo: domain.ObsNota, Titulo: "x", Tarjeta: "PER-1"}})
	if err != nil || r.Reflejada || r.ErrReflejo != nil {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestBuscarConFiltrosYRank(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	obs := func(tipo domain.TipoObs, repo, titulo, texto string) {
		t.Helper()
		if _, err := s.Observar(ctx, Peticion{Observacion: domain.Observacion{Workspace: "personal", Autor: domain.AutorObsPersona,
			Tipo: tipo, Repo: repo, Titulo: titulo, Texto: texto}}); err != nil {
			t.Fatal(err)
		}
	}
	obs(domain.ObsDecision, "api", "Webhook con cola", "reintenta si falla el cobro")
	obs(domain.ObsNota, "api", "Notas sueltas", "algo sobre el webhook de pagos")
	obs(domain.ObsDecision, "web", "Checkout sin login", "menos fricción")
	// Otro workspace: nunca aparece.
	if _, err := s.Observar(ctx, Peticion{Observacion: domain.Observacion{Workspace: "empresa", Autor: domain.AutorObsPersona,
		Tipo: domain.ObsDecision, Titulo: "Webhook secreto de la empresa"}}); err != nil {
		t.Fatal(err)
	}

	rs, err := s.Buscar(ctx, "personal", memstore.Consulta{Q: "webhook"})
	if err != nil || len(rs) != 2 {
		t.Fatalf("webhook: %v err=%v", rs, err)
	}
	if rs[0].Observacion.Titulo != "Webhook con cola" || !(rs[0].Rank < rs[1].Rank) || rs[0].Rank >= 0 {
		t.Fatalf("más relevante primero y rank negativo: %+v", rs)
	}
	for _, r := range rs {
		if r.Observacion.Workspace != "personal" {
			t.Fatalf("aislamiento por workspace: %+v", r)
		}
	}
	rs, _ = s.Buscar(ctx, "personal", memstore.Consulta{Q: "webhook", Tipos: []domain.TipoObs{domain.ObsDecision}, Repo: "api"})
	if len(rs) != 1 || rs[0].Observacion.Titulo != "Webhook con cola" {
		t.Fatalf("filtros: %v", rs)
	}
	// El workspace de la consulta lo fija el llamador, no la consulta.
	rs, _ = s.Buscar(ctx, "empresa", memstore.Consulta{Workspace: "personal", Q: "webhook"})
	if len(rs) != 1 || rs[0].Observacion.Workspace != "empresa" {
		t.Fatalf("workspace de la consulta: %v", rs)
	}
}

func TestCambiarEstadoYAislamientoDeLectura(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	r, _ := s.Observar(ctx, Peticion{Observacion: domain.Observacion{Workspace: "personal", Autor: domain.AutorObsPersona, Tipo: domain.ObsNota, Titulo: "x"}})
	id := r.Observacion.ID
	o, err := s.CambiarEstado(ctx, "personal", id, domain.ObsArchivada)
	if err != nil || o.Estado != domain.ObsArchivada {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := s.CambiarEstado(ctx, "personal", id, "borrada"); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("%v", err)
	}
	// Una observación de un workspace no se lee ni se cambia desde otro.
	if _, err := s.Observacion(ctx, "empresa", id); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Fatalf("%v", err)
	}
	if _, err := s.CambiarEstado(ctx, "empresa", id, domain.ObsVigente); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Fatalf("%v", err)
	}
}

// El hub no tiene tope: lo que llega al tablero es lo que escribió quien
// escribe, no lo recortado que guarda la bitácora.
func TestObservarReflejaSinRecortar(t *testing.T) {
	ctx := context.Background()
	s := nuevoServicio(t)
	rf := &reflejoFalso{}
	s.Reflejo = rf
	largoTitulo := strings.Repeat("ñ", 300)
	largoTexto := strings.Repeat("abcdéfghij", 900) // más de 8000 bytes
	if len(largoTexto) <= MaxTextoObs {
		t.Fatalf("el texto de prueba debe pasar de %d bytes", MaxTextoObs)
	}
	res, err := s.Observar(ctx, Peticion{Tablero: "per", Alternativas: []string{"otra"}, Observacion: domain.Observacion{
		Workspace: "personal", Autor: domain.AutorObsAgente("s1"), Tipo: domain.ObsDecision,
		Titulo: largoTitulo, Texto: largoTexto, Tarjeta: "PER-1"}})
	if err != nil || !res.Reflejada || len(rf.llamadas) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	// La memoria sí recorta...
	if n := len([]rune(res.Observacion.Titulo)); n != MaxTitulo+1 {
		t.Fatalf("título guardado: %d runas", n)
	}
	if len(res.Observacion.Texto) > MaxTextoObs+len("…") {
		t.Fatalf("texto guardado: %d bytes", len(res.Observacion.Texto))
	}
	// ...y el hub recibe todo, sin las alternativas pegadas.
	l := rf.llamadas[0]
	if l.obs.Titulo != largoTitulo || l.obs.Texto != largoTexto || !reflect.DeepEqual(l.alternativas, []string{"otra"}) {
		t.Fatalf("el hub recibió título de %d runas y texto de %d bytes", len([]rune(l.obs.Titulo)), len(l.obs.Texto))
	}
}

// Una observación reemplazada no se revive a mano: quedarían dos vigentes del
// mismo tema. Una archivada sí vuelve, salvo que ya haya otra vigente.
func TestCambiarEstadoNoRevivePorEncimaDeLaVigente(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	nueva := func(titulo string) domain.Observacion {
		r, err := s.Observar(ctx, Peticion{Observacion: domain.Observacion{Workspace: "personal", Autor: domain.AutorObsPersona,
			Tipo: domain.ObsDecision, Titulo: titulo, Tema: "t", Repo: "api"}})
		if err != nil {
			t.Fatal(err)
		}
		return r.Observacion
	}
	v1 := nueva("v1")
	s.Reloj = func() time.Time { return v1.TS.Add(time.Second) }
	v2 := nueva("v2")
	if o, _ := s.Observacion(ctx, "personal", v1.ID); o.Estado != domain.ObsReemplazada {
		t.Fatalf("v1 debe quedar reemplazada: %+v", o)
	}
	for _, e := range []domain.EstadoObs{domain.ObsVigente, domain.ObsArchivada} {
		if _, err := s.CambiarEstado(ctx, "personal", v1.ID, e); !errors.Is(err, domain.ErrMemoriaInvalida) {
			t.Fatalf("desde reemplazada a %s debe fallar: %v", e, err)
		}
	}
	if rs, _ := s.Buscar(ctx, "personal", memstore.Consulta{Tema: "t", Estados: []domain.EstadoObs{domain.ObsVigente}}); len(rs) != 1 || rs[0].Observacion.ID != v2.ID {
		t.Fatalf("debe seguir habiendo una sola vigente (v2): %d", len(rs))
	}

	// Archivar v2 y restaurarla va bien; restaurar una archivada con otra vigente no.
	if _, err := s.CambiarEstado(ctx, "personal", v2.ID, domain.ObsArchivada); err != nil {
		t.Fatal(err)
	}
	s.Reloj = func() time.Time { return v1.TS.Add(2 * time.Second) }
	v3 := nueva("v3")
	if _, err := s.CambiarEstado(ctx, "personal", v2.ID, domain.ObsVigente); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("restaurar v2 con v3 vigente debe fallar: %v", err)
	}
	if _, err := s.CambiarEstado(ctx, "personal", v3.ID, domain.ObsArchivada); err != nil {
		t.Fatal(err)
	}
	if o, err := s.CambiarEstado(ctx, "personal", v2.ID, domain.ObsVigente); err != nil || o.Estado != domain.ObsVigente {
		t.Fatalf("sin otra vigente, v2 vuelve: %+v %v", o, err)
	}
}

// Un reflejo que falló queda pendiente y se puede reintentar; uno que salió bien
// no se vuelve a copiar (ni por Observar ni por ReflejarPendiente).
func TestReflejarPendienteReintentaSoloLoQueFalto(t *testing.T) {
	ctx := context.Background()
	s := nuevoServicio(t)
	rf := &reflejoFalso{err: errors.New("hub caído")}
	s.Reflejo = rf
	o := domain.Observacion{Workspace: "personal", Autor: domain.AutorObsCierre, Tipo: domain.ObsDecision,
		Titulo: "Filtrar por estado", Texto: "DEC-032", Tarjeta: "PER-1"}
	r, err := s.Observar(ctx, Peticion{Observacion: o, Tablero: "per"})
	if err != nil || r.ErrReflejo == nil {
		t.Fatalf("el hub falla pero se guarda: %+v %v", r, err)
	}
	mem, _ := s.Almacenes.De("personal")
	if _, hecho, _ := mem.Meta(ctx, ClaveReflejada(r.Observacion.ID)); hecho {
		t.Fatal("un reflejo fallido no se anota como hecho")
	}

	// Sigue caído: el reintento falla y sigue pendiente.
	if err := s.ReflejarPendiente(ctx, r.Observacion, "per", domain.Autor{Tipo: domain.AutorSistema, ID: "cierre"}, nil); err == nil {
		t.Fatal("con el hub caído, el reintento debe fallar")
	}

	// Vuelve el hub: se copia una vez, con el texto original y las alternativas que se pasen.
	rf.err = nil
	rf.llamadas = nil
	orig := r.Observacion
	orig.Texto = "DEC-032 sin alternativas pegadas"
	if err := s.ReflejarPendiente(ctx, orig, "per", domain.Autor{Tipo: domain.AutorSistema, ID: "cierre"}, []string{"radio fijo"}); err != nil {
		t.Fatal(err)
	}
	if len(rf.llamadas) != 1 || rf.llamadas[0].obs.Texto != "DEC-032 sin alternativas pegadas" || len(rf.llamadas[0].alternativas) != 1 {
		t.Fatalf("llamadas: %+v", rf.llamadas)
	}
	if err := s.ReflejarPendiente(ctx, r.Observacion, "per", domain.Autor{}, nil); err != nil || len(rf.llamadas) != 1 {
		t.Fatalf("ya reflejada: no se copia otra vez (%v, %d llamadas)", err, len(rf.llamadas))
	}

	// Sin tarjeta o sin reflejo no hay nada pendiente.
	sin := r.Observacion
	sin.Tarjeta = ""
	if err := s.ReflejarPendiente(ctx, sin, "per", domain.Autor{}, nil); err != nil || len(rf.llamadas) != 1 {
		t.Fatalf("sin tarjeta: %v", err)
	}
}

func TestTituloYTextoGuardadosCoincidenConLoQueGuardaObservar(t *testing.T) {
	ctx, s := context.Background(), nuevoServicio(t)
	largo := strings.Repeat("ñ", MaxTitulo+50)
	res, err := s.Observar(ctx, Peticion{Observacion: domain.Observacion{
		Workspace: "personal", Autor: domain.AutorObsCierre, Tipo: domain.ObsNota,
		Titulo: "  " + largo + " ", Texto: strings.Repeat("ú", MaxTextoObs),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := TituloGuardado("  " + largo + " "); got != res.Observacion.Titulo {
		t.Errorf("TituloGuardado %q != guardado %q", got, res.Observacion.Titulo)
	}
	if got := TextoGuardado(strings.Repeat("ú", MaxTextoObs)); got != res.Observacion.Texto {
		t.Errorf("TextoGuardado difiere de lo guardado (%d vs %d bytes)", len(got), len(res.Observacion.Texto))
	}
}

// AlObservar recibe cada observación ya guardada (con su id y su fecha), pero no
// las que no se llegaron a guardar.
func TestObservarAvisaAlObservar(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	var vistas []domain.Observacion
	s.AlObservar = func(o domain.Observacion) { vistas = append(vistas, o) }
	res, err := s.Observar(ctx, Peticion{Observacion: domain.Observacion{
		Workspace: "personal", Autor: domain.AutorObsAgente("s1"), Tipo: domain.ObsDecision, Titulo: "Usar cola", Hilo: "checkout-1",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(vistas) != 1 || vistas[0].ID != res.Observacion.ID || vistas[0].Hilo != "checkout-1" || vistas[0].TS.IsZero() {
		t.Fatalf("lo guardado: %+v", vistas)
	}
	if _, err := s.Observar(ctx, Peticion{Observacion: domain.Observacion{Workspace: "personal", Tipo: domain.ObsNota}}); err == nil {
		t.Fatal("una observación sin título no se guarda")
	}
	if len(vistas) != 1 {
		t.Fatalf("lo que no se guardó no se avisa: %+v", vistas)
	}
}
