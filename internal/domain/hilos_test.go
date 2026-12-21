package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNuevoHilo(t *testing.T) {
	ahora := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	h, err := NuevoHilo("personal", "  Checkout del cliente Ñandú  ", []string{"catalogo", " catalogo ", "", "api"}, ahora)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h.ID, "checkout-del-cliente-nandu-") || len(h.ID) != len("checkout-del-cliente-nandu-")+4 {
		t.Errorf("id legible con sufijo: %q", h.ID)
	}
	if h.Nombre != "Checkout del cliente Ñandú" || h.Estado != HiloAbierto || !h.Creado.Equal(ahora) || !h.Cerrado.IsZero() {
		t.Errorf("hilo mal armado: %+v", h)
	}
	if len(h.Repos) != 2 || h.Repos[0] != "catalogo" || h.Repos[1] != "api" {
		t.Errorf("repos sin vacíos ni repetidos: %v", h.Repos)
	}

	for _, malo := range []struct{ ws, nombre string }{{"", "x"}, {"personal", "   "}, {"personal", strings.Repeat("a", MaxNombreHilo+1)}} {
		if _, err := NuevoHilo(malo.ws, malo.nombre, nil, ahora); !errors.Is(err, ErrMemoriaInvalida) {
			t.Errorf("NuevoHilo(%q, %d) debía ser inválido: %v", malo.ws, len(malo.nombre), err)
		}
	}
	muchos := make([]string, MaxReposHilo+1)
	for i := range muchos {
		muchos[i] = "r" + string(rune('a'+i))
	}
	if _, err := NuevoHilo("personal", "x", muchos, ahora); !errors.Is(err, ErrMemoriaInvalida) {
		t.Errorf("demasiados repos: %v", err)
	}
	// Un nombre sin letras ni dígitos igual tiene id.
	if h, err := NuevoHilo("personal", "¿¿??", nil, ahora); err != nil || !strings.HasPrefix(h.ID, "hilo-") {
		t.Errorf("nombre solo de signos: %+v %v", h, err)
	}
}

func TestSlugHilo(t *testing.T) {
	casos := map[string]string{
		"Checkout":                "checkout",
		"  Pagos / Webhook  ":     "pagos-webhook",
		"Migración a Postgres 16": "migracion-a-postgres-16",
		"???":                     "",
		strings.Repeat("ab ", 30): strings.Trim(strings.Repeat("ab-", 30)[:40], "-"),
	}
	for in, quiero := range casos {
		if got := SlugHilo(in); got != quiero {
			t.Errorf("SlugHilo(%q) = %q, quiero %q", in, got, quiero)
		}
	}
}

func TestMismoNombreDeHilo(t *testing.T) {
	if !MismoNombreDeHilo("Checkout  del Cliente", " checkout del cliente") || !MismoNombreDeHilo("Migración", "migracion") {
		t.Error("mayúsculas, acentos y espacios no distinguen")
	}
	if MismoNombreDeHilo("checkout", "checkouts") {
		t.Error("nombres distintos")
	}
}

func TestHiloAplicaARepoYCierre(t *testing.T) {
	general := Hilo{ID: "g", Workspace: "w", Nombre: "g", Estado: HiloAbierto}
	deRepo := Hilo{ID: "r", Workspace: "w", Nombre: "r", Estado: HiloAbierto, Repos: []string{"catalogo", "api"}}
	if !general.AplicaARepo("lo-que-sea") || !general.AplicaARepo("") {
		t.Error("un hilo sin repos aplica a todo")
	}
	if !deRepo.AplicaARepo("api") || deRepo.AplicaARepo("web") || deRepo.AplicaARepo("") {
		t.Error("un hilo con repos aplica solo a esos")
	}

	t0 := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	c := deRepo.CerradoEn(t0)
	if c.Estado != HiloCerrado || !c.Cerrado.Equal(t0) || c.Abierto() || !deRepo.Abierto() {
		t.Errorf("cerrar no toca el original: %+v / %+v", c, deRepo)
	}
	if c2 := c.CerradoEn(t0.Add(time.Hour)); !c2.Cerrado.Equal(t0) {
		t.Error("cerrar uno cerrado conserva su fecha de cierre")
	}
	if err := c.Validar(); err != nil {
		t.Errorf("un hilo cerrado es válido: %v", err)
	}
}

func TestAdmiteSugerenciaDeHilo(t *testing.T) {
	if !(Sesion{}).AdmiteSugerenciaDeHilo() {
		t.Error("una sesión suelta admite sugerencia")
	}
	if (Sesion{Hilo: "h"}).AdmiteSugerenciaDeHilo() || (Sesion{Tablero: "t", Tarjeta: "T-1"}).AdmiteSugerenciaDeHilo() {
		t.Error("con hilo o con tarjeta no se sugiere")
	}
}

func TestHilosSugeridos(t *testing.T) {
	t0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	h := func(id string, dias int, estado string) Hilo {
		return Hilo{ID: id, Estado: estado, Creado: t0.AddDate(0, 0, dias)}
	}
	cands := []CandidatoHilo{
		{Hilo: h("flojo", 1, HiloAbierto), EnContenido: 1},               // 1: no llega
		{Hilo: h("nombre", 2, HiloAbierto), EnNombre: 1},                 // 2
		{Hilo: h("contenido", 3, HiloAbierto), EnContenido: 2},           // 2, más reciente
		{Hilo: h("fuerte", 0, HiloAbierto), EnNombre: 2, EnContenido: 1}, // 5
		{Hilo: h("cerrado", 4, HiloCerrado), EnNombre: 3},                // cerrado: no
	}
	got := HilosSugeridos(cands, 0)
	ids := make([]string, len(got))
	for i, c := range got {
		ids[i] = c.Hilo.ID
	}
	if strings.Join(ids, ",") != "fuerte,contenido,nombre" {
		t.Fatalf("orden por puntaje y luego por reciente: %v", ids)
	}
	if got := HilosSugeridos(cands, 2); len(got) != 2 || got[0].Hilo.ID != "fuerte" {
		t.Errorf("tope de 2: %+v", got)
	}
	if got := HilosSugeridos(nil, 3); len(got) != 0 {
		t.Errorf("sin candidatos: %+v", got)
	}
	if (CandidatoHilo{EnNombre: 2, EnContenido: 3}).Puntaje() != 7 {
		t.Error("el nombre vale 2 y el contenido 1")
	}
}

func TestArchivadoDeHilo(t *testing.T) {
	t0 := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	h := Hilo{ID: "h", Workspace: "w", Nombre: "h", Estado: HiloAbierto, Creado: t0}
	if !h.Activo() || h.EstaArchivado() {
		t.Fatal("un hilo abierto nuevo está a la vista")
	}
	a := h.ArchivadoEn(t0.Add(time.Hour))
	if !a.EstaArchivado() || a.Activo() || !a.Abierto() || h.EstaArchivado() {
		t.Fatalf("archivar no toca el original y deja el hilo abierto: %+v", a)
	}
	if a2 := a.ArchivadoEn(t0.Add(2 * time.Hour)); !a2.Archivado.Equal(a.Archivado) {
		t.Error("archivar uno archivado conserva la fecha")
	}
	if r := a.Reactivado(); r.EstaArchivado() || !r.Activo() {
		t.Errorf("reactivar lo devuelve a la vista: %+v", r)
	}
	// Cerrar un archivado lo saca del archivo; un cerrado no se archiva.
	c := a.CerradoEn(t0.Add(3 * time.Hour))
	if c.EstaArchivado() || c.Abierto() || c.Validar() != nil {
		t.Errorf("cerrado: %+v", c)
	}
	if c.ArchivadoEn(t0).EstaArchivado() {
		t.Error("un hilo cerrado no se archiva")
	}
	if (Hilo{ID: "h", Workspace: "w", Nombre: "h", Estado: HiloCerrado, Archivado: t0}).Validar() == nil {
		t.Error("cerrado y archivado a la vez es inválido")
	}
	// El plazo: 14 días por defecto, o los indicados.
	if got := ArchivarAntesDe(t0, 0); !got.Equal(t0.AddDate(0, 0, -14)) {
		t.Errorf("por defecto: %v", got)
	}
	if got := ArchivarAntesDe(t0, 30); !got.Equal(t0.AddDate(0, 0, -30)) {
		t.Errorf("30 días: %v", got)
	}
}

func TestNombreSugeridoDeHilo(t *testing.T) {
	casos := []struct {
		prompt, carpeta, repo, quiero string
		delMensaje                    bool
	}{
		{"  Arregla el login\ny revisa los tests ", "/work/acme/web", "web", "Arregla el login", true},
		{"", "/work/acme/web/", "web", "web", false},
		{"   ", "", "api", "api", false},
		{"", "", "", "Sesión suelta", false},
		{"", "/", "", "Sesión suelta", false},
		{strings.Repeat("palabra ", 20), "/x", "", strings.TrimSpace(strings.Repeat("palabra ", 20)[:MaxNombreSugeridoHilo]) + "…", true},
	}
	for _, c := range casos {
		got, del := NombreSugeridoDeHilo(c.prompt, c.carpeta, c.repo)
		if got != c.quiero || del != c.delMensaje {
			t.Errorf("NombreSugeridoDeHilo(%q, %q, %q) = %q, %v; quiero %q, %v", c.prompt, c.carpeta, c.repo, got, del, c.quiero, c.delMensaje)
		}
	}
}

func TestNombreLibreDeHiloYCarpetas(t *testing.T) {
	hs := []Hilo{{Nombre: "web"}, {Nombre: "Web (2)"}}
	if got := NombreLibreDeHilo("api", hs); got != "api" {
		t.Errorf("libre: %q", got)
	}
	if got := NombreLibreDeHilo("WEB", hs); got != "WEB (3)" {
		t.Errorf("repetido (sin importar mayúsculas): %q", got)
	}
	if !MismaCarpeta("/work/acme/", "/work/acme") || MismaCarpeta("/work/a", "/work/b") || MismaCarpeta("", "") || MismaCarpeta("/work", "") {
		t.Error("MismaCarpeta")
	}
	if CarpetaDeSesion(Sesion{Dir: " /work/acme/../acme/web/ "}) != "/work/acme/web" || CarpetaDeSesion(Sesion{}) != "" {
		t.Error("CarpetaDeSesion")
	}
}

func TestCandidatoPorCarpetaBastaParaSugerir(t *testing.T) {
	ab := Hilo{ID: "a", Estado: HiloAbierto, Creado: time.Now()}
	porCarpeta := CandidatoHilo{Hilo: ab, MismaCarpeta: true}
	if porCarpeta.Puntaje() < PuntajeMinimoHilo {
		t.Fatalf("misma carpeta debe alcanzar el mínimo: %d", porCarpeta.Puntaje())
	}
	archivado := ab.ArchivadoEn(time.Now())
	got := HilosSugeridos([]CandidatoHilo{porCarpeta, {Hilo: archivado, MismaCarpeta: true}, {Hilo: ab}}, 0)
	if len(got) != 1 || got[0].Hilo.ID != "a" || !got[0].MismaCarpeta {
		t.Fatalf("solo el activo con carpeta: %+v", got)
	}
}
