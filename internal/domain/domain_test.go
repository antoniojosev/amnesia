package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func tableroPrueba(personas ...string) Tablero {
	if len(personas) == 0 {
		personas = []string{"olga", "mateo"}
	}
	return Tablero{ID: "ls", Prefijo: "LS", Nombre: "Estudio", Columnas: ColumnasBase(), Personas: personas}
}

var (
	olga   = Autor{Tipo: AutorPersona, ID: "olga"}
	mateo  = Autor{Tipo: AutorPersona, ID: "mateo"}
	agente = Autor{Tipo: AutorAgente, ID: "sess-1", Persona: "olga"}
	commit = Autor{Tipo: AutorCommit, ID: "abc123", Persona: "olga"}
)

func ev(t *testing.T, tipo TipoEvento, autor Autor, p any) Evento {
	t.Helper()
	e, err := NuevoEvento("ls", tipo, "LS-001", autor, p)
	if err != nil {
		t.Fatal(err)
	}
	e.Ts = time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	return e
}

func tarjetaEn(t *testing.T, tab Tablero, estado string, spec string) *Tarjeta {
	t.Helper()
	tj := &Tarjeta{ID: "LS-001"}
	p := PayloadTarjetaCreada{Titulo: "Mapa", Estado: estado, Responsable: "olga"}
	if spec != "" {
		p.Spec = &SpecEntrada{Que: "hacer mapa", HechoCuando: spec, Origen: Origen{Tipo: "manual"}}
	}
	if err := Aplicar(tab, tj, ev(t, EvTarjetaCreada, olga, p)); err != nil {
		t.Fatal(err)
	}
	return tj
}

func TestTableroValidar(t *testing.T) {
	if err := tableroPrueba().Validar(); err != nil {
		t.Fatalf("tablero base inválido: %v", err)
	}
	mal := tableroPrueba()
	mal.Prefijo = "ls"
	if mal.Validar() == nil {
		t.Error("prefijo en minúsculas debería fallar")
	}
	dos := tableroPrueba()
	dos.Columnas = append(dos.Columnas, Columna{ID: "otro-hecho", Rol: RolHecho})
	if dos.Validar() == nil {
		t.Error("dos columnas con rol hecho deberían fallar")
	}
}

func TestReglasEstado(t *testing.T) {
	tab := tableroPrueba()
	casos := []struct {
		nombre string
		desde  string
		hacia  string
		autor  Autor
		quiere error
	}{
		{"commit avanza", "por-hacer", "en-curso", commit, nil},
		{"commit no retrocede", "revision", "en-curso", commit, ErrRetroceso},
		{"commit no salta a hecho", "en-curso", "hecho", commit, ErrSaltaRevision},
		{"agente no lleva a hecho", "revision", "hecho", agente, ErrSaltaRevision},
		{"responsable no acepta su revisión", "revision", "hecho", olga, ErrRevisionPropia},
		{"otra persona acepta", "revision", "hecho", mateo, nil},
		{"persona devuelve", "revision", "en-curso", mateo, nil},
		{"agente no saca de descartada", "descartada", "por-hacer", agente, ErrSoloPersona},
		{"misma columna", "en-curso", "en-curso", olga, ErrMismaColumna},
		{"columna inexistente", "en-curso", "qa", olga, ErrColumnaNoExiste},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			tj := tarjetaEn(t, tab, c.desde, "")
			_, err := Validar(tab, tj, ev(t, EvEstadoCambiado, c.autor, PayloadEstado{De: c.desde, A: c.hacia}))
			if !errors.Is(err, c.quiere) {
				t.Fatalf("quiere %v, obtuvo %v", c.quiere, err)
			}
		})
	}
}

func TestRevisionTableroUnipersonal(t *testing.T) {
	tab := tableroPrueba("olga")
	tj := tarjetaEn(t, tab, "revision", "")
	if _, err := Validar(tab, tj, ev(t, EvEstadoCambiado, olga, PayloadEstado{A: "hecho"})); err != nil {
		t.Fatalf("en tablero de una persona, ella acepta su revisión: %v", err)
	}
}

func TestHechoConCasillasAvisa(t *testing.T) {
	tab := tableroPrueba()
	tj := tarjetaEn(t, tab, "revision", "- [ ] uno\n- [x] dos\n- [ ] tres")
	avisos, err := Validar(tab, tj, ev(t, EvEstadoCambiado, mateo, PayloadEstado{A: "hecho"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(avisos) != 1 {
		t.Fatalf("quiere 1 aviso, obtuvo %v", avisos)
	}
}

func TestSpecVersionadaArrastraMarcas(t *testing.T) {
	tab := tableroPrueba()
	tj := tarjetaEn(t, tab, "en-curso", "- [ ] login\n- [ ] mapa")
	if err := Aplicar(tab, tj, ev(t, EvCasillaMarcada, agente, PayloadCasilla{Indice: 0, Valor: true})); err != nil {
		t.Fatal(err)
	}
	nueva := SpecEntrada{Que: "hacer mapa v2", HechoCuando: "- [ ] Login\n- [ ] mapa por estado\n• exportar", Origen: Origen{Tipo: "notion"}}
	if err := Aplicar(tab, tj, ev(t, EvSpecActualizada, olga, nueva)); err != nil {
		t.Fatal(err)
	}
	s, _ := tj.SpecVigente()
	if s.Version != 2 || len(s.HechoCuando) != 3 {
		t.Fatalf("spec vigente inesperada: %+v", s)
	}
	if !s.HechoCuando[0].Marcada || s.HechoCuando[1].Marcada || s.HechoCuando[2].Marcada {
		t.Fatalf("marcas mal arrastradas: %+v", s.HechoCuando)
	}
	if s.Motivo != "" {
		t.Fatal("motivo debería quedar pendiente")
	}
	if err := Aplicar(tab, tj, ev(t, EvSpecMotivo, agente, PayloadMotivo{Version: 2, Motivo: "PM pidió exportar"})); err != nil {
		t.Fatal(err)
	}
	if tj.Spec[1].Motivo != "PM pidió exportar" || tj.Spec[0].Motivo != "" {
		t.Fatal("motivo aplicado a la versión equivocada")
	}
	if _, err := Validar(tab, tj, ev(t, EvSpecMotivo, agente, PayloadMotivo{Version: 3})); !errors.Is(err, ErrVersionNoExiste) {
		t.Fatalf("versión 3 no existe: %v", err)
	}
}

func TestCampoYRepos(t *testing.T) {
	tab := tableroPrueba()
	tj := tarjetaEn(t, tab, "en-curso", "")
	repos, _ := json.Marshal([]RepoTrabajo{{Repo: "server", Rama: "fix/mapa", Base: "main", PRs: PRs{QA: 12}}})
	e := ev(t, EvTarjetaCampo, agente, PayloadCampo{Campo: "repos", Valor: repos})
	if _, err := Validar(tab, tj, e); err != nil {
		t.Fatal(err)
	}
	if err := Aplicar(tab, tj, e); err != nil {
		t.Fatal(err)
	}
	if len(tj.Repos) != 1 || tj.Repos[0].PRs.QA != 12 {
		t.Fatalf("repos no aplicados: %+v", tj.Repos)
	}
	// Reemplazar el campo vacía los subcampos omitidos (rama vacía = sin worktree).
	sinRama, _ := json.Marshal([]RepoTrabajo{{Repo: "server", Worktree: "h:/r"}})
	if err := Aplicar(tab, tj, ev(t, EvTarjetaCampo, agente, PayloadCampo{Campo: "repos", Valor: sinRama})); err != nil {
		t.Fatal(err)
	}
	if r := tj.Repos[0]; r.Rama != "" || r.Base != "" || r.PRs.QA != 0 || r.Worktree != "h:/r" {
		t.Fatalf("subcampos viejos sobrevivieron: %+v", r)
	}
	estado, _ := json.Marshal("hecho")
	if _, err := Validar(tab, tj, ev(t, EvTarjetaCampo, agente, PayloadCampo{Campo: "estado", Valor: estado})); !errors.Is(err, ErrCampoNoEditable) {
		t.Fatalf("estado no se edita como campo: %v", err)
	}
	quien, _ := json.Marshal("pedro")
	if _, err := Validar(tab, tj, ev(t, EvTarjetaCampo, olga, PayloadCampo{Campo: "responsable", Valor: quien})); !errors.Is(err, ErrPersonaNoExiste) {
		t.Fatalf("responsable fuera del tablero: %v", err)
	}
}

func TestSesionesYBloqueo(t *testing.T) {
	tab := tableroPrueba()
	tj := tarjetaEn(t, tab, "en-curso", "")
	_ = Aplicar(tab, tj, ev(t, EvSesionIniciada, agente, PayloadSesion{Agente: "claude", SesionID: "s1"}))
	_ = Aplicar(tab, tj, ev(t, EvSesionIniciada, agente, PayloadSesion{Agente: "claude", SesionID: "s2"}))
	_ = Aplicar(tab, tj, ev(t, EvSesionTerminada, agente, PayloadSesion{SesionID: "s2", Resultado: "terminada"}))
	if s, ok := tj.SesionViva(); !ok || s.ID != "s1" {
		t.Fatalf("sesión viva debería ser s1: %+v", s)
	}
	_ = Aplicar(tab, tj, ev(t, EvSesionIniciada, agente, PayloadSesion{Agente: "claude", SesionID: "s2"}))
	if len(tj.Sesiones) != 2 || !tj.Sesiones[1].Fin.IsZero() {
		t.Fatalf("retomar s2 la reabre sin duplicar: %+v", tj.Sesiones)
	}
	if len(tj.SesionIDs) != 2 || tj.SesionIDs[0] != "s1" || tj.SesionIDs[1] != "s2" {
		t.Fatalf("la proyección guarda los ids sin duplicar al retomar: %v", tj.SesionIDs)
	}
	_ = Aplicar(tab, tj, ev(t, EvMarcaBloqueada, olga, PayloadBloqueada{Valor: true, EsperaA: []string{"LS-011"}}))
	if !tj.Bloqueada || tj.Estado != "en-curso" {
		t.Fatal("bloqueada es una marca, no cambia la columna")
	}
	_ = Aplicar(tab, tj, ev(t, EvMarcaBloqueada, olga, PayloadBloqueada{Valor: false}))
	if tj.Bloqueada || tj.EsperaA != nil {
		t.Fatal("desbloquear limpia la espera")
	}
}

func TestParsearCasillas(t *testing.T) {
	cs := ParsearCasillas("- [ ] a\n- [x] b\n\n* c\n   \n")
	if len(cs) != 3 || cs[0].Marcada || !cs[1].Marcada || cs[2].Texto != "c" {
		t.Fatalf("parseo inesperado: %+v", cs)
	}
}

func TestValidarIDTarjeta(t *testing.T) {
	for id, ok := range map[string]bool{"BE-001": true, "HUB-3": true, "A1-22": true, "be-001": false, "BE-": false, "BE001": false, "1A-1": false, "": false, "BE-1x": false} {
		if got := ValidarIDTarjeta(id) == nil; got != ok {
			t.Errorf("%q: got %v, want %v", id, got, ok)
		}
	}
}

// Una spec sin «Hecho cuando» sale con casillas [] (no null): la interfaz las recorre.
func TestSpecSinCasillasSaleVacia(t *testing.T) {
	tab := tableroPrueba()
	tj := tarjetaEn(t, tab, "en-curso", "")
	if err := Aplicar(tab, tj, ev(t, EvSpecActualizada, olga, SpecEntrada{Que: "sólo para ver", Origen: Origen{Tipo: "manual"}})); err != nil {
		t.Fatal(err)
	}
	s, _ := tj.SpecVigente()
	b, _ := json.Marshal(s)
	if s.HechoCuando == nil || !strings.Contains(string(b), `"hecho_cuando":[]`) {
		t.Fatalf("casillas: %s", b)
	}
}

func TestCampoModeloDeLaTarjeta(t *testing.T) {
	tab := tableroPrueba()
	tj := tarjetaEn(t, tab, "en-curso", "")
	campo := func(v string) Evento {
		b, _ := json.Marshal(v)
		return ev(t, EvTarjetaCampo, olga, PayloadCampo{Campo: "modelo", Valor: b})
	}
	e := campo("opus[1m]")
	if _, err := Validar(tab, tj, e); err != nil {
		t.Fatal(err)
	}
	if err := Aplicar(tab, tj, e); err != nil || tj.Modelo != "opus[1m]" {
		t.Fatalf("modelo no aplicado: %v %q", err, tj.Modelo)
	}
	// Vacío quita el modelo; uno que pueda pasar por opción de claude no se acepta.
	if err := Aplicar(tab, tj, campo("")); err != nil || tj.Modelo != "" {
		t.Fatalf("quitar el modelo: %v %q", err, tj.Modelo)
	}
	if _, err := Validar(tab, tj, campo("")); err != nil {
		t.Errorf("vacío es válido: %v", err)
	}
	for _, malo := range []string{"--dangerously-skip-permissions", "-x", "dos palabras", "a;b"} {
		if _, err := Validar(tab, tj, campo(malo)); err == nil {
			t.Errorf("el modelo %q no debía validar", malo)
		}
	}
	if ModeloValido("") || !ModeloValido("opusplan") || !ModeloValido("claude-sonnet-4-5") {
		t.Error("ModeloValido")
	}
}

// sesion_ids sale como lista vacía, no como null, también en una tarjeta sin
// sesiones y tanto por valor como por puntero.
func TestTarjetaSerializaSesionIDsVacios(t *testing.T) {
	for nombre, v := range map[string]any{"valor": Tarjeta{ID: "LS-001"}, "puntero": &Tarjeta{ID: "LS-001"}} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if got := string(m["sesion_ids"]); got != "[]" {
			t.Errorf("%s: sesion_ids = %s, quiero []", nombre, got)
		}
	}
	b, _ := json.Marshal(Tarjeta{ID: "LS-001", SesionIDs: []string{"s1"}})
	if !strings.Contains(string(b), `"sesion_ids":["s1"]`) {
		t.Errorf("con sesiones debe conservarlas: %s", b)
	}
}

func TestInstalaGanchoDeCommitSoloEnVisible(t *testing.T) {
	for modo, quiere := range map[string]bool{CommitsVisible: true, CommitsInvisible: false, "": false, "otro": false} {
		if got := InstalaGanchoDeCommit(modo); got != quiere {
			t.Errorf("InstalaGanchoDeCommit(%q) = %v, quiere %v", modo, got, quiere)
		}
	}
}

func TestAvanceDePrimerCommit(t *testing.T) {
	tab := Tablero{ID: "ls", Prefijo: "LS", Personas: []string{"a"}, Columnas: ColumnasBase()}
	casos := []struct {
		estado string
		quiere string
	}{
		{"backlog", "en-curso"},
		{"por-hacer", "en-curso"},
		{"en-curso", ""},   // ya está
		{"revision", ""},   // más adelante: un commit solo avanza
		{"hecho", ""},      // ídem
		{"descartada", ""}, // fuera del flujo
		{"inventada", ""},  // columna desconocida
	}
	for _, c := range casos {
		got, ok := tab.AvanceDePrimerCommit(c.estado)
		if got != c.quiere || ok != (c.quiere != "") {
			t.Errorf("AvanceDePrimerCommit(%q) = %q, %v; quiere %q", c.estado, got, ok, c.quiere)
		}
	}
	// Un tablero sin columna en-curso no avanza a ningún lado.
	sin := Tablero{ID: "x", Prefijo: "XX", Personas: []string{"a"}, Columnas: []Columna{{ID: "abierta"}, {ID: "cerrada", Rol: RolHecho}}}
	if d, ok := sin.AvanceDePrimerCommit("abierta"); ok || d != "" {
		t.Errorf("sin en-curso no hay avance: %q %v", d, ok)
	}
}

func TestValidarPadre(t *testing.T) {
	ts := map[string]*Tarjeta{
		"LS-001": {ID: "LS-001"},
		"LS-002": {ID: "LS-002", Padre: "LS-001"},
		"LS-003": {ID: "LS-003", Padre: "LS-002"},
		"LS-009": {ID: "LS-009", Padre: "LS-010"}, // ancestra que ya no existe
	}
	buscar := func(id string) *Tarjeta { return ts[id] }
	casos := []struct {
		nombre, id, padre string
		quiere            error
	}{
		{"sin madre", "LS-001", "", nil},
		{"madre válida", "LS-004", "LS-001", nil},
		{"madre inexistente", "LS-004", "LS-099", ErrPadreNoExiste},
		{"de sí misma", "LS-001", "LS-001", ErrPadreCiclo},
		{"de su hija", "LS-001", "LS-002", ErrPadreCiclo},
		{"de su nieta", "LS-001", "LS-003", ErrPadreCiclo},
		{"hermana como madre", "LS-003", "LS-001", nil},
		{"ancestra perdida", "LS-004", "LS-009", nil},
	}
	for _, c := range casos {
		if err := ValidarPadre(buscar, c.id, c.padre); !errors.Is(err, c.quiere) {
			t.Errorf("%s: %v, quiero %v", c.nombre, err, c.quiere)
		}
	}
	// Un ciclo ya existente en los datos no cuelga la validación.
	ts["LS-005"] = &Tarjeta{ID: "LS-005", Padre: "LS-006"}
	ts["LS-006"] = &Tarjeta{ID: "LS-006", Padre: "LS-005"}
	if err := ValidarPadre(buscar, "LS-007", "LS-005"); !errors.Is(err, ErrPadreCiclo) {
		t.Errorf("ciclo previo: %v", err)
	}
}

func TestPadreSeProyectaYViajaEnElJSON(t *testing.T) {
	tab := tableroPrueba()
	tj := &Tarjeta{ID: "LS-002"}
	if err := Aplicar(tab, tj, ev(t, EvTarjetaCreada, olga, PayloadTarjetaCreada{Titulo: "Hija", Padre: "LS-001"})); err != nil {
		t.Fatal(err)
	}
	if tj.Padre != "LS-001" {
		t.Fatalf("padre al crear: %+v", tj)
	}
	if err := Aplicar(tab, tj, ev(t, EvTarjetaPadre, olga, PayloadPadre{Padre: "LS-003"})); err != nil || tj.Padre != "LS-003" {
		t.Fatalf("tarjeta.padre: %v %+v", err, tj)
	}
	b, _ := json.Marshal(tj)
	if !strings.Contains(string(b), `"padre":"LS-003"`) {
		t.Fatalf("el JSON de la tarjeta lleva el padre: %s", b)
	}
	// Una tarjeta de primer nivel no lo serializa.
	b, _ = json.Marshal(tarjetaEn(t, tab, "", ""))
	if strings.Contains(string(b), `"padre"`) {
		t.Fatalf("sin madre no hay campo: %s", b)
	}
	// Validar rechaza de plano ser madre de sí misma.
	if _, err := Validar(tab, tj, ev(t, EvTarjetaPadre, olga, PayloadPadre{Padre: "LS-002"})); !errors.Is(err, ErrPadreCiclo) {
		t.Fatalf("de sí misma: %v", err)
	}
	if _, err := Validar(tab, tj, ev(t, EvTarjetaPadre, olga, PayloadPadre{Padre: "no es un id"})); !errors.Is(err, ErrIDTarjeta) {
		t.Fatalf("id mal formado: %v", err)
	}
}
