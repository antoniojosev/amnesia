package app

import (
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestResumenEntornoCuentaLoQueSirveYNadaSecreto(t *testing.T) {
	en := domain.Entorno{
		Slug: "nub-144", Repo: "api", Estado: domain.EntornoCaido, Motivo: "el proceso salió con código 1",
		URL: "http://nub-144.localhost:9810", App: &domain.App{Puerto: 41234, URL: "http://localhost:41234"},
		Lanzados:   []domain.Lanzado{{Nombre: "nub-144", Tipo: "proceso", Puertos: []int{41234}}},
		Observados: []domain.Miembro{{Tipo: domain.MiembroProceso, PID: 99, Nombre: "node", Puertos: []int{5173}}, {Tipo: domain.MiembroContenedor, Nombre: "postgres", Puertos: []int{5432}}},
		Acciones:   []string{"sembrar"},
		Errores:    &domain.ErroresEntorno{Proveedor: "trapline", Panel: "http://127.0.0.1:42000/p/1", DSN: "http://clave-secreta@127.0.0.1:42000/1"},
		Snapshots:  []domain.Snapshot{{ID: "a"}, {ID: "b"}},
		Avisos:     []string{"sin Docker"},
	}
	got := ResumenEntorno(en)
	for _, quiere := range []string{
		"Entorno nub-144 (repo api): caido", "Motivo: el proceso salió con código 1",
		"URL: http://nub-144.localhost:9810", "App directa: http://localhost:41234",
		"Lanzado por amnesia: nub-144 [proceso] puertos 41234", "Observado: pid 99 node puertos 5173",
		"Observado: contenedor postgres puertos 5432", "Acciones (env_action): sembrar",
		"Errores: trapline · panel http://127.0.0.1:42000/p/1", "Snapshots: 2", "Aviso: sin Docker",
	} {
		if !strings.Contains(got, quiere) {
			t.Errorf("falta %q en:\n%s", quiere, got)
		}
	}
	if strings.Contains(got, "clave-secreta") {
		t.Errorf("el DSN no debe salir en el resumen:\n%s", got)
	}

	// Un entorno sin nada se dice vacío, y los observados de más se cuentan.
	if got := ResumenEntorno(domain.Entorno{}); !strings.HasPrefix(got, "Entorno: vacio") {
		t.Errorf("vacío: %q", got)
	}
	var muchos []domain.Miembro
	for i := 0; i < 12; i++ {
		muchos = append(muchos, domain.Miembro{Tipo: domain.MiembroProceso, PID: i + 1, Nombre: "p"})
	}
	if got := ResumenEntorno(domain.Entorno{Estado: domain.EntornoObservado, Observados: muchos}); !strings.Contains(got, "y 4 más") || strings.Count(got, "Observado: pid") != 8 {
		t.Errorf("observados acotados: %q", got)
	}
}

// El contexto de arranque (SessionStart) de una sesión con tarjeta solo habla del
// entorno si hay algo que decir; sin tarjeta o sin entornos en este daemon, nunca.
// (Los casos de la señal están en senal_entorno_test.go.)
func TestInicioSoloHablaDelEntornoDeUnaTarjetaConEntornos(t *testing.T) {
	s, ctx := servicio(t)
	tj, err := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa por estado"})
	if err != nil {
		t.Fatal(err)
	}
	tr := &Trabajo{Svc: s}
	tr.Entornos = &Entornos{Trabajo: tr}
	c := Contextos{Svc: s, Trabajo: tr}
	ses := agente.Sesion{ID: "s1", Tablero: "ls", Tarjeta: tj.ID, Workspace: "personal"}

	// Un entorno vacío (o sano) no suma nada: la tarjeta sola.
	texto, _, err := c.Inicio(ses)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(texto, "# Tarjeta "+tj.ID) || strings.Contains(texto, "## Entorno") || strings.Contains(texto, "env_") {
		t.Errorf("sin nada que decir no hay sección de entorno:\n%s", texto)
	}

	// Caído, la señal va al final del contexto, con cómo pedir el detalle.
	if _, err := s.publicar(ctx, "ls", domain.EvEntornoCambiado, tj.ID, agenteA, domain.PayloadEntorno{Entorno: domain.Entorno{
		Slug: strings.ToLower(tj.ID), Estado: domain.EntornoCaido, Motivo: "el proceso terminó", URL: "http://x.localhost:9810", Repo: "api",
	}}); err != nil {
		t.Fatal(err)
	}
	texto, _, _ = c.Inicio(ses)
	for _, quiere := range []string{"## Entorno de la tarjeta", "Entorno caído: el proceso terminó.", "Detalle: herramienta env_status."} {
		if !strings.Contains(texto, quiere) {
			t.Errorf("falta %q en el contexto de arranque:\n%s", quiere, texto)
		}
	}
	if strings.Index(texto, "## Entorno de la tarjeta") < strings.Index(texto, "# Tarjeta") {
		t.Error("el entorno va al final del contexto")
	}
	if strings.Contains(texto, "x.localhost") || strings.Contains(texto, "9810") {
		t.Errorf("la URL no entra en el contexto:\n%s", texto)
	}

	// Sin tarjeta, o sin entornos en este daemon, no hay sección de entorno.
	if texto, _, _ := c.Inicio(agente.Sesion{ID: "s2", Workspace: "personal"}); strings.Contains(texto, "## Entorno") {
		t.Errorf("una sesión sin tarjeta no tiene entorno:\n%s", texto)
	}
	sinEntornos := Contextos{Svc: s, Trabajo: &Trabajo{Svc: s}}
	if texto, _, _ := sinEntornos.Inicio(ses); strings.Contains(texto, "## Entorno") || !strings.Contains(texto, "# Tarjeta") {
		t.Errorf("sin Entornos no se suma la sección:\n%s", texto)
	}
	if texto, _, _ := (Contextos{Svc: s}).Inicio(ses); strings.Contains(texto, "## Entorno") {
		t.Errorf("sin Trabajo no se suma la sección:\n%s", texto)
	}
}
