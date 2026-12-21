package memoria

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/engram"
	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// La fixture reducida (sin contenido real) vive junto al lector.
const fixtureEngram = "../adapters/engram/testdata/export-reducido.json"

func exportReducido(t *testing.T) engram.Exportacion {
	t.Helper()
	e, err := engram.LeerArchivo(fixtureEngram)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func mapaPrueba(t *testing.T) MapaEngram {
	t.Helper()
	m, err := ParsearMapaEngram([]string{"mi-proyecto=personal:mi-proyecto,servidor-audio=audio:servidor", "=personal"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestParsearMapaEngram(t *testing.T) {
	m, err := ParsearMapaEngram([]string{" mi-proyecto = personal : mi-proyecto , flutter=personal ", "=otro:repo", ""})
	if err != nil {
		t.Fatal(err)
	}
	quiero := MapaEngram{
		"mi-proyecto": {Workspace: "personal", Repo: "mi-proyecto"},
		"flutter":     {Workspace: "personal"},
		"":            {Workspace: "otro", Repo: "repo"},
	}
	if !reflect.DeepEqual(m, quiero) {
		t.Fatalf("mapa: %+v", m)
	}
	if ws := m.Workspaces(); !reflect.DeepEqual(ws, []string{"otro", "personal"}) {
		t.Fatalf("workspaces: %v", ws)
	}
	for nombre, entradas := range map[string][]string{
		"sin igual":       {"mi-proyecto"},
		"sin workspace":   {"mi-proyecto="},
		"solo repo":       {"mi-proyecto=:repo"},
		"proyecto doble":  {"a=x,a=y"},
		"vacío":           nil,
		"solo separador":  {" , "},
		"entrada sin '='": {"a=x", "b"},
	} {
		if _, err := ParsearMapaEngram(entradas); !errors.Is(err, ErrMapaEngram) {
			t.Errorf("%s: esperaba ErrMapaEngram, vino %v", nombre, err)
		}
	}
}

func TestTipoDeEngram(t *testing.T) {
	for engram, quiero := range map[string]domain.TipoObs{
		"decision": domain.ObsDecision, "architecture": domain.ObsDecision, "Decision": domain.ObsDecision,
		"convention": domain.ObsConvencion, "pattern": domain.ObsConvencion, "preference": domain.ObsConvencion,
		"bugfix": domain.ObsHecho, "bug_fix": domain.ObsHecho, "bug-fix": domain.ObsHecho,
		"session_summary": domain.ObsResumenSesion,
		"discovery":       domain.ObsNota, "manual": domain.ObsNota, "project": domain.ObsNota, "reference": domain.ObsNota,
		"": domain.ObsNota, "algo-nuevo": domain.ObsNota,
	} {
		if got := TipoDeEngram(engram); got != quiero {
			t.Errorf("%q → %q, quería %q", engram, got, quiero)
		}
	}
}

func TestImportarEngramVuelcaObservacionesSesionesYPrompts(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	inf, err := s.ImportarEngram(ctx, exportReducido(t), mapaPrueba(t), false)
	if err != nil {
		t.Fatal(err)
	}

	// Informe: 14 observaciones, 1 borrada, 1 de flutter sin mapeo, 12 nuevas.
	if o := inf.Observaciones; o.Total != 14 || o.Nuevas != 12 || o.Borradas != 1 || o.SinMapeo != 1 || o.Existentes != 0 || o.Invalidas != 0 {
		t.Fatalf("observaciones: %+v", o)
	}
	// 6 sesiones del export + 1 implícita (hay un prompt de una sesión no listada); flutter queda fuera.
	if se := inf.Sesiones; se.Total != 7 || se.Nuevas != 6 || se.SinMapeo != 1 || se.Existentes != 0 {
		t.Fatalf("sesiones: %+v", se)
	}
	// 11 prompts: 1 en blanco, 2 de flutter, 8 nuevos.
	if p := inf.Prompts; p.Total != 11 || p.Nuevas != 8 || p.SinMapeo != 2 || p.Invalidas != 1 {
		t.Fatalf("prompts: %+v", p)
	}
	if !reflect.DeepEqual(inf.SinMapeo, []ProyectoSinMapeo{{Proyecto: "flutter", Observaciones: 1, Sesiones: 1, Prompts: 2}}) {
		t.Fatalf("sin mapeo: %+v", inf.SinMapeo)
	}
	porTipo := map[string]int{}
	for _, x := range inf.PorTipo {
		porTipo[x.Engram+"→"+string(x.Tipo)] = x.N
	}
	quiero := map[string]int{
		"decision→decision": 3, "architecture→decision": 1, "bugfix→hecho": 1, "bug_fix→hecho": 1,
		"convention→convencion": 1, "discovery→nota": 1, "manual→nota": 2, "session_summary→resumen-sesion": 1, "tipo-raro→nota": 1,
	}
	if !reflect.DeepEqual(porTipo, quiero) {
		t.Fatalf("por tipo: %v", porTipo)
	}
	for i := 1; i < len(inf.PorTipo); i++ {
		if inf.PorTipo[i-1].N < inf.PorTipo[i].N {
			t.Fatalf("el informe va de más a menos: %+v", inf.PorTipo)
		}
	}

	// Observaciones: autor import, fecha original, tipo y tema.
	// Igual que mem_search: solo vigentes, con las palabras de la consulta.
	rs, err := s.Buscar(ctx, "personal", memstore.Consulta{Q: "webhook pagos", Estados: []domain.EstadoObs{domain.ObsVigente}, Tipos: []domain.TipoObs{domain.ObsDecision}, Limite: 8})
	if err != nil || len(rs) == 0 {
		t.Fatalf("buscar webhook: %v %v", rs, err)
	}
	o := rs[0].Observacion
	if o.Autor != domain.AutorObsImport || o.Tipo != domain.ObsDecision || o.Estado != domain.ObsVigente || o.Repo != "mi-proyecto" ||
		o.Tema != "pagos/webhook" || o.Titulo != "Usar cola para el webhook de pagos" || o.Sesion != "engram:11111111-aaaa" ||
		!o.TS.Equal(time.Date(2026, 7, 22, 22, 30, 14, 0, time.UTC)) {
		t.Fatalf("decisión importada: %+v", o)
	}
	if !strings.Contains(o.Texto, "procesarlos de forma síncrona") {
		t.Fatalf("texto: %q", o.Texto)
	}

	mem, _ := s.Almacenes.De("personal")
	todas, err := mem.Buscar(ctx, memstore.Consulta{Workspace: "personal", Limite: 100})
	if err != nil || len(todas) != 11 { // 12 menos la de audio
		t.Fatalf("observaciones de personal: %d %v", len(todas), err)
	}
	for _, r := range todas {
		if r.Observacion.Autor != domain.AutorObsImport {
			t.Fatalf("todo lo importado lleva autor import: %+v", r.Observacion)
		}
		if strings.Contains(r.Observacion.Texto, "se borró en engram") {
			t.Fatalf("una borrada se importó: %+v", r.Observacion)
		}
	}
	// Sin título: la primera línea del contenido; sin proyecto: cae en el workspace sin repo.
	sinTitulo, _ := s.Buscar(ctx, "personal", memstore.Consulta{Q: "detalle", Limite: 5})
	if len(sinTitulo) != 1 || sinTitulo[0].Observacion.Titulo != "Sin título: la primera línea hace de título." {
		t.Fatalf("sin título: %+v", sinTitulo)
	}
	sinProyecto, _ := s.Buscar(ctx, "personal", memstore.Consulta{Q: "ningún proyecto", Limite: 5})
	if len(sinProyecto) != 1 || sinProyecto[0].Observacion.Repo != "" {
		t.Fatalf("sin proyecto: %+v", sinProyecto)
	}
	// El tema entra a la lista de temas (de ahí elige el cierre).
	if temas, _ := mem.Temas(ctx, "personal"); len(temas) != 3 { // pagos/webhook, arquitectura/backend, convencion/commits
		t.Fatalf("temas: %+v", temas)
	}

	// Cada workspace guarda lo suyo.
	ls, _ := s.Buscar(ctx, "audio", memstore.Consulta{Limite: 10})
	if len(ls) != 1 || ls[0].Observacion.Repo != "servidor" || ls[0].Observacion.Sesion != "engram:33333333-cccc" {
		t.Fatalf("audio: %+v", ls)
	}

	// Sesiones: origen import, terminadas, con el fin que dice engram o el último rastro.
	ses, _ := mem.ListarSesiones(ctx, memstore.FiltroSesiones{Workspace: "personal", Limite: 50})
	if len(ses) != 5 { // s1, s2, manual-save, s6 y la implícita
		t.Fatalf("sesiones de personal: %d", len(ses))
	}
	por := map[string]domain.Sesion{}
	for _, x := range ses {
		if x.Origen != domain.OrigenImport || x.Fin.IsZero() || x.Resultado != ResultadoExterna || x.Cierre != domain.CierreNinguno ||
			x.Herramienta != domain.HerramientaOtra || x.Dir != "" || !strings.HasPrefix(x.ID, "engram:") {
			t.Fatalf("sesión importada: %+v", x)
		}
		por[x.ID] = x
	}
	s1 := por["engram:11111111-aaaa"]
	if !s1.Inicio.Equal(time.Date(2026, 7, 20, 21, 46, 7, 0, time.UTC)) || !s1.Fin.Equal(time.Date(2026, 7, 23, 4, 2, 33, 0, time.UTC)) || s1.Repo != "mi-proyecto" {
		t.Fatalf("s1: %+v", s1)
	}
	// s2 no trae fin: es lo último que se sabe de ella (su observación del 29).
	if s2 := por["engram:22222222-bbbb"]; !s2.Fin.Equal(time.Date(2026, 7, 29, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("s2: %+v", s2)
	}
	if s6 := por["engram:55555555-eeee"]; !s6.Fin.Equal(s6.Inicio) {
		t.Fatalf("una sesión sin rastro termina donde empezó: %+v", s6)
	}
	// La implícita toma su inicio del prompt.
	if im := por["engram:99999999-zzzz"]; !im.Inicio.Equal(time.Date(2026, 9, 5, 12, 0, 0, 0, time.UTC)) || !im.Fin.Equal(im.Inicio) {
		t.Fatalf("implícita: %+v", im)
	}
	if viv, _ := mem.ListarSesiones(ctx, memstore.FiltroSesiones{Workspace: "personal", SoloVivas: true}); len(viv) != 0 {
		t.Fatalf("una sesión importada no está viva: %+v", viv)
	}

	// Prompts como turnos sin respuesta, en orden y con su fecha.
	ts, _ := s.Turnos(ctx, "personal", "engram:11111111-aaaa")
	if len(ts) != 3 { // el prompt en blanco no entra
		t.Fatalf("turnos de s1: %+v", ts)
	}
	for i, tr := range ts {
		if tr.N != i+1 || tr.Respuesta != "" || tr.Sesion != "engram:11111111-aaaa" {
			t.Fatalf("turno %d: %+v", i, tr)
		}
	}
	if ts[0].Prompt != "¿cómo manejamos los webhooks de pagos?" || !ts[0].TS.Equal(time.Date(2026, 7, 20, 21, 47, 0, 0, time.UTC)) || ts[2].Prompt != "gracias, ahora el resumen" {
		t.Fatalf("turnos de s1: %+v", ts)
	}
	// Los prompts también se encuentran por texto.
	if r, err := mem.BuscarTurnos(ctx, "personal", "redondeo", 5); err != nil || len(r) != 1 {
		t.Fatalf("buscar prompts: %v %v", r, err)
	}
	// Lo de flutter no entró a ningún workspace.
	if _, err := mem.Sesion(ctx, "engram:44444444-dddd"); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Fatalf("la sesión de flutter no debía importarse: %v", err)
	}
}

func TestImportarEngramEsIdempotenteYNoPisaCambios(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	exp, mapa := exportReducido(t), mapaPrueba(t)
	if _, err := s.ImportarEngram(ctx, exp, mapa, false); err != nil {
		t.Fatal(err)
	}
	mem, _ := s.Almacenes.De("personal")
	antes, _ := mem.Buscar(ctx, memstore.Consulta{Workspace: "personal", Estados: []domain.EstadoObs{domain.ObsVigente, domain.ObsArchivada, domain.ObsReemplazada}, Limite: 100})

	// La persona archiva una importada y el cierre le pone resumen a una sesión.
	archivada := antes[0].Observacion.ID
	if err := mem.CambiarEstadoObservacion(ctx, archivada, domain.ObsArchivada); err != nil {
		t.Fatal(err)
	}
	if err := mem.FijarCierre(ctx, "engram:11111111-aaaa", domain.CierreHecho, "resumen propio"); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		inf, err := s.ImportarEngram(ctx, exp, mapa, false)
		if err != nil {
			t.Fatal(err)
		}
		if o := inf.Observaciones; o.Nuevas != 0 || o.Existentes != 12 {
			t.Fatalf("pasada %d, observaciones: %+v", i, o)
		}
		if se := inf.Sesiones; se.Nuevas != 0 || se.Existentes != 6 {
			t.Fatalf("pasada %d, sesiones: %+v", i, se)
		}
		if p := inf.Prompts; p.Nuevas != 0 || p.Existentes != 8 {
			t.Fatalf("pasada %d, prompts: %+v", i, p)
		}
	}
	despues, _ := mem.Buscar(ctx, memstore.Consulta{Workspace: "personal", Estados: []domain.EstadoObs{domain.ObsVigente, domain.ObsArchivada, domain.ObsReemplazada}, Limite: 100})
	if len(despues) != len(antes) {
		t.Fatalf("reimportar duplicó: %d → %d", len(antes), len(despues))
	}
	got, _ := mem.Observacion(ctx, archivada)
	if got.Estado != domain.ObsArchivada {
		t.Fatalf("una archivada sigue archivada: %+v", got)
	}
	if se, _ := mem.Sesion(ctx, "engram:11111111-aaaa"); se.Cierre != domain.CierreHecho || se.Resumen != "resumen propio" {
		t.Fatalf("no se pisa el cierre: %+v", se)
	}
	if ts, _ := s.Turnos(ctx, "personal", "engram:11111111-aaaa"); len(ts) != 3 {
		t.Fatalf("turnos duplicados: %d", len(ts))
	}
}

func TestImportarEngramConUnExportMasNuevoSoloAnadeLoNuevo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	exp, mapa := exportReducido(t), mapaPrueba(t)
	if _, err := s.ImportarEngram(ctx, exp, mapa, false); err != nil {
		t.Fatal(err)
	}
	obsNueva := engram.Observacion{ID: 99, SyncID: "obs-nueva", SesionID: "22222222-bbbb", Tipo: "decision", Titulo: "Una decisión posterior",
		Contenido: "se añadió después", Creada: "2026-10-01 10:00:00"}
	proy := "mi-proyecto"
	obsNueva.Proyecto = &proy
	exp.Observaciones = append(exp.Observaciones, obsNueva)
	exp.Prompts = append(exp.Prompts, engram.Prompt{ID: 50, SesionID: "11111111-aaaa", Contenido: "un prompt posterior", Proyecto: "mi-proyecto", Creado: "2026-07-30 10:00:00"})

	inf, err := s.ImportarEngram(ctx, exp, mapa, false)
	if err != nil {
		t.Fatal(err)
	}
	if inf.Observaciones.Nuevas != 1 || inf.Observaciones.Existentes != 12 || inf.Prompts.Nuevas != 1 || inf.Prompts.Existentes != 8 || inf.Sesiones.Nuevas != 0 {
		t.Fatalf("informe: %+v", inf)
	}
	ts, _ := s.Turnos(ctx, "personal", "engram:11111111-aaaa")
	if len(ts) != 4 || ts[3].N != 4 || ts[3].Prompt != "un prompt posterior" {
		t.Fatalf("turnos: %+v", ts)
	}
}

func TestImportarEngramSimulacionNoEscribeNada(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	exp, mapa := exportReducido(t), mapaPrueba(t)
	sim, err := s.ImportarEngram(ctx, exp, mapa, true)
	if err != nil {
		t.Fatal(err)
	}
	if !sim.Simulacion || sim.Observaciones.Nuevas != 12 || sim.Sesiones.Nuevas != 6 || sim.Prompts.Nuevas != 8 {
		t.Fatalf("simulación: %+v", sim)
	}
	mem, _ := s.Almacenes.De("personal")
	if rs, _ := mem.Buscar(ctx, memstore.Consulta{Workspace: "personal", Limite: 10}); len(rs) != 0 {
		t.Fatalf("la simulación escribió observaciones: %d", len(rs))
	}
	if ses, _ := mem.ListarSesiones(ctx, memstore.FiltroSesiones{Workspace: "personal"}); len(ses) != 0 {
		t.Fatalf("la simulación escribió sesiones: %d", len(ses))
	}
	// El informe de la simulación coincide con el del import real.
	real, err := s.ImportarEngram(ctx, exp, mapa, false)
	if err != nil {
		t.Fatal(err)
	}
	sim.Simulacion = false
	if !reflect.DeepEqual(sim, real) {
		t.Fatalf("simulación %+v ≠ real %+v", sim, real)
	}
}

func TestImportarEngramSinMapaFalla(t *testing.T) {
	s := nuevoServicio(t)
	if _, err := s.ImportarEngram(context.Background(), exportReducido(t), nil, false); !errors.Is(err, ErrMapaEngram) {
		t.Fatalf("esperaba ErrMapaEngram: %v", err)
	}
}

func TestImportarEngramDatosInvalidos(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	proy := "p"
	exp := engram.Exportacion{
		Sesiones:      []engram.Sesion{{ID: ""}, {ID: "sin-fecha", Proyecto: "p"}},
		Observaciones: []engram.Observacion{{ID: 1, Tipo: "decision", Titulo: "sin fecha", Proyecto: &proy}},
		Prompts:       []engram.Prompt{{ID: 1, SesionID: "otra", Contenido: "hola", Proyecto: "p", Creado: "no es fecha"}, {ID: 2, SesionID: "", Contenido: "huérfano"}},
	}
	inf, err := s.ImportarEngram(ctx, exp, MapaEngram{"p": {Workspace: "ws"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if inf.Observaciones.Invalidas != 1 || inf.Observaciones.Nuevas != 0 || inf.Prompts.Invalidas != 2 || inf.Sesiones.Invalidas != 2 || inf.Sesiones.Nuevas != 0 {
		t.Fatalf("informe: %+v", inf)
	}
	if len(inf.Avisos) == 0 {
		t.Fatal("los datos inválidos se avisan")
	}
}

// Un export más nuevo con prompts posteriores alarga el fin de la sesión
// importada: ningún turno queda después de su Fin.
func TestImportarEngramConPromptsPosterioresAlargaElFinDeLaSesion(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	exp, mapa := exportReducido(t), mapaPrueba(t)
	if _, err := s.ImportarEngram(ctx, exp, mapa, false); err != nil {
		t.Fatal(err)
	}
	mem, _ := s.Almacenes.De("personal")
	// 22222222-bbbb no trae «ended_at»: su fin es lo último que se sabía de ella.
	antes, err := mem.Sesion(ctx, "engram:22222222-bbbb")
	if err != nil {
		t.Fatal(err)
	}
	posterior := time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)
	exp.Prompts = append(exp.Prompts, engram.Prompt{ID: 60, SesionID: "22222222-bbbb", Contenido: "volví a esto", Proyecto: "mi-proyecto", Creado: "2026-10-05 09:00:00"})

	// La simulación no escribe.
	if _, err := s.ImportarEngram(ctx, exp, mapa, true); err != nil {
		t.Fatal(err)
	}
	if se, _ := mem.Sesion(ctx, "engram:22222222-bbbb"); !se.Fin.Equal(antes.Fin) {
		t.Fatalf("la simulación no cambia el fin: %v → %v", antes.Fin, se.Fin)
	}
	if _, err := s.ImportarEngram(ctx, exp, mapa, false); err != nil {
		t.Fatal(err)
	}
	se, _ := mem.Sesion(ctx, "engram:22222222-bbbb")
	if !se.Fin.Equal(posterior) || se.Cierre != domain.CierreNinguno || se.Viva() {
		t.Fatalf("el fin debía subir al último prompt: %+v", se)
	}
	ts, _ := mem.Turnos(ctx, "engram:22222222-bbbb")
	for _, tr := range ts {
		if tr.TS.After(se.Fin) {
			t.Errorf("el turno %d (%v) queda después del fin %v", tr.N, tr.TS, se.Fin)
		}
	}

	// Una sesión que ya tiene cierre no se toca.
	if err := mem.FijarCierre(ctx, "engram:11111111-aaaa", domain.CierreHecho, "resumen propio"); err != nil {
		t.Fatal(err)
	}
	cerrada, _ := mem.Sesion(ctx, "engram:11111111-aaaa")
	exp.Prompts = append(exp.Prompts, engram.Prompt{ID: 61, SesionID: "11111111-aaaa", Contenido: "otro más", Proyecto: "mi-proyecto", Creado: "2026-10-06 09:00:00"})
	if _, err := s.ImportarEngram(ctx, exp, mapa, false); err != nil {
		t.Fatal(err)
	}
	if despues, _ := mem.Sesion(ctx, "engram:11111111-aaaa"); !despues.Fin.Equal(cerrada.Fin) || despues.Resumen != "resumen propio" {
		t.Fatalf("una sesión cerrada conserva su fin: %+v → %+v", cerrada, despues)
	}
}

// Límite conocido: un prompt más antiguo que el último ya importado (llega en
// un export posterior) se numera al final, aunque su fecha sea anterior.
func TestImportarEngramPromptAntiguoLlegaTardeSeNumeraAlFinal(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	exp, mapa := exportReducido(t), mapaPrueba(t)
	if _, err := s.ImportarEngram(ctx, exp, mapa, false); err != nil {
		t.Fatal(err)
	}
	exp.Prompts = append(exp.Prompts, engram.Prompt{ID: 70, SesionID: "11111111-aaaa", Contenido: "un prompt rezagado", Proyecto: "mi-proyecto", Creado: "2026-07-20 22:00:00"})
	if _, err := s.ImportarEngram(ctx, exp, mapa, false); err != nil {
		t.Fatal(err)
	}
	ts, _ := s.Turnos(ctx, "personal", "engram:11111111-aaaa")
	ultimo := ts[len(ts)-1]
	if len(ts) != 4 || ultimo.N != 4 || ultimo.Prompt != "un prompt rezagado" || !ultimo.TS.Before(ts[len(ts)-2].TS) {
		t.Fatalf("el rezagado va al final con el número siguiente: %+v", ts)
	}
}

// Los totales del informe cuadran: cada elemento del export cae en una columna.
func TestInformeEngramCuadraConsigoMismo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	exp := exportReducido(t)
	// Un id de sesión repetido en el export y un prompt de una sesión que ya
	// existe pero no es un import.
	exp.Sesiones = append(exp.Sesiones, exp.Sesiones[0])
	mem, _ := s.Almacenes.De("personal")
	if err := mem.GuardarSesion(ctx, domain.Sesion{ID: "engram:55555555-eeee", Workspace: "personal", Herramienta: domain.HerramientaClaude,
		Origen: domain.OrigenExterna, Inicio: time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC), Fin: time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	exp.Prompts = append(exp.Prompts, engram.Prompt{ID: 80, SesionID: "55555555-eeee", Contenido: "uno", Proyecto: "mi-proyecto", Creado: "2026-09-01 08:05:00"})

	inf, err := s.ImportarEngram(ctx, exp, mapaPrueba(t), false)
	if err != nil {
		t.Fatal(err)
	}
	if inf.Sesiones.Omitidas != 2 || inf.Prompts.Omitidas < 1 {
		t.Fatalf("lo repetido y la sesión ajena (con sus prompts) se cuentan como omitido: sesiones %+v, prompts %+v", inf.Sesiones, inf.Prompts)
	}
	for nombre, c := range map[string]ConteoEngram{"observaciones": inf.Observaciones, "sesiones": inf.Sesiones, "prompts": inf.Prompts} {
		if suma := c.Nuevas + c.Existentes + c.Borradas + c.SinMapeo + c.Invalidas + c.Omitidas; suma != c.Total {
			t.Errorf("%s: las columnas suman %d y el total es %d (%+v)", nombre, suma, c.Total, c)
		}
	}
}
