package memoria

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// entornoTranscript prepara un servicio, un CLAUDE_CONFIG_DIR falso y la sesión
// guardada en la memoria del workspace "personal".
type entornoTranscript struct {
	s      *Servicio
	config string
	fuente string // <config>/projects/<cwd>/<id>.jsonl
	id     string
}

func nuevoEntornoTranscript(t *testing.T) *entornoTranscript {
	t.Helper()
	e := &entornoTranscript{s: nuevoServicio(t), config: t.TempDir(), id: "6f1c2d3e-0000-4000-8000-0123456789ab"}
	dir := filepath.Join(e.config, "projects", "-home-x-repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.fuente = filepath.Join(dir, e.id+".jsonl")
	mem, err := e.s.Almacenes.De("personal")
	if err != nil {
		t.Fatal(err)
	}
	err = mem.GuardarSesion(context.Background(), domain.Sesion{ID: e.id, Workspace: "personal", Herramienta: domain.HerramientaClaude,
		Origen: domain.OrigenAmnesia, Inicio: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *entornoTranscript) agregar(t *testing.T, texto string) {
	t.Helper()
	f, err := os.OpenFile(e.fuente, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(texto); err != nil {
		t.Fatal(err)
	}
}

func (e *entornoTranscript) fte() FuenteTranscript { return FuenteTranscript{ConfigDir: e.config} }

func (e *entornoTranscript) copia(t *testing.T) string {
	t.Helper()
	d, _ := e.s.Almacenes.DirTranscripts("personal")
	return filepath.Join(d, e.id+".jsonl")
}

func (e *entornoTranscript) leer(t *testing.T) string {
	t.Helper()
	r, err := e.s.AbrirTranscript("personal", e.id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (e *entornoTranscript) rutaGuardada(t *testing.T) string {
	t.Helper()
	mem, _ := e.s.Almacenes.De("personal")
	se, err := mem.Sesion(context.Background(), e.id)
	if err != nil {
		t.Fatal(err)
	}
	return se.Transcript
}

func TestCopiaIncremental(t *testing.T) {
	e, ctx := nuevoEntornoTranscript(t), context.Background()
	e.agregar(t, `{"type":"user","n":1}`+"\n")
	ruta, err := e.s.CopiarTranscript(ctx, "personal", e.id, e.fte())
	if err != nil || ruta != e.copia(t) {
		t.Fatalf("primera copia: %q %v", ruta, err)
	}
	if e.leer(t) != `{"type":"user","n":1}`+"\n" {
		t.Fatalf("contenido: %q", e.leer(t))
	}
	if e.rutaGuardada(t) != ruta {
		t.Fatalf("la sesión debe apuntar a la copia: %q", e.rutaGuardada(t))
	}
	if st, _ := os.Stat(ruta); st.Mode().Perm() != 0o600 {
		t.Fatalf("permisos de la copia: %v", st.Mode().Perm())
	}
	// Más líneas: solo se anexa lo nuevo (se prueba mutando lo ya copiado: no se toca).
	if err := os.WriteFile(ruta, []byte(`{"type":"user","n":X}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.agregar(t, `{"type":"assistant","n":2}`+"\n")
	if _, err := e.s.CopiarTranscript(ctx, "personal", e.id, e.fte()); err != nil {
		t.Fatal(err)
	}
	if got := e.leer(t); got != `{"type":"user","n":X}`+"\n"+`{"type":"assistant","n":2}`+"\n" {
		t.Fatalf("solo debía anexar lo nuevo: %q", got)
	}
}

func TestCopiaSigueUnaLineaPartida(t *testing.T) {
	e, ctx := nuevoEntornoTranscript(t), context.Background()
	e.agregar(t, `{"a":1}`+"\n"+`{"b":`) // Claude estaba escribiendo
	_, _ = e.s.CopiarTranscript(ctx, "personal", e.id, e.fte())
	e.agregar(t, `2}`+"\n")
	_, _ = e.s.CopiarTranscript(ctx, "personal", e.id, e.fte())
	if got := e.leer(t); got != `{"a":1}`+"\n"+`{"b":2}`+"\n" {
		t.Fatalf("%q", got)
	}
}

func TestCopiaSeRehaceSiElOriginalEsMasCorto(t *testing.T) {
	e, ctx := nuevoEntornoTranscript(t), context.Background()
	e.agregar(t, strings.Repeat("viejo\n", 10))
	_, _ = e.s.CopiarTranscript(ctx, "personal", e.id, e.fte())
	if err := os.WriteFile(e.fuente, []byte("nuevo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = e.s.CopiarTranscript(ctx, "personal", e.id, e.fte())
	if got := e.leer(t); got != "nuevo\n" {
		t.Fatalf("%q", got)
	}
}

func TestCerrarComprimeYEsIdempotente(t *testing.T) {
	e, ctx := nuevoEntornoTranscript(t), context.Background()
	e.agregar(t, "uno\ndos\n")
	_, _ = e.s.CopiarTranscript(ctx, "personal", e.id, e.fte())
	e.agregar(t, "tres\n") // llegó después del último Stop
	gz, err := e.s.CerrarTranscript(ctx, "personal", e.id, e.fte())
	if err != nil || gz != e.copia(t)+".gz" {
		t.Fatalf("cerrar: %q %v", gz, err)
	}
	if _, err := os.Stat(e.copia(t)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("el .jsonl debe desaparecer al comprimir: %v", err)
	}
	if st, err := os.Stat(gz); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("gz: %v %v", st, err)
	}
	if _, err := os.Stat(gz + ".tmp"); err == nil {
		t.Fatal("no debe quedar el temporal")
	}
	if e.rutaGuardada(t) != gz {
		t.Fatalf("la sesión apunta al gz: %q", e.rutaGuardada(t))
	}
	if got := e.leer(t); got != "uno\ndos\ntres\n" {
		t.Fatalf("lectura del gz: %q", got)
	}
	// Segundo aviso de fin (SessionEnd y salida del proceso): no cambia nada.
	antes, _ := os.Stat(gz)
	if _, err := e.s.CerrarTranscript(ctx, "personal", e.id, e.fte()); err != nil {
		t.Fatal(err)
	}
	despues, _ := os.Stat(gz)
	if !despues.ModTime().Equal(antes.ModTime()) || despues.Size() != antes.Size() {
		t.Fatal("cerrar dos veces no debe recomprimir")
	}
	if _, err := os.Stat(e.copia(t)); err == nil {
		t.Fatal("cerrar dos veces no debe restaurar el .jsonl")
	}
	// Un Stop tardío sobre una sesión ya comprimida tampoco la toca.
	if _, err := e.s.CopiarTranscript(ctx, "personal", e.id, e.fte()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.copia(t)); err == nil {
		t.Fatal("un Stop sin cambios no debe descomprimir")
	}
}

func TestRetomarUnaSesionComprimida(t *testing.T) {
	e, ctx := nuevoEntornoTranscript(t), context.Background()
	e.agregar(t, "uno\n")
	if _, err := e.s.CerrarTranscript(ctx, "personal", e.id, e.fte()); err != nil {
		t.Fatal(err)
	}
	e.agregar(t, "dos (tras --resume)\n")
	ruta, err := e.s.CopiarTranscript(ctx, "personal", e.id, e.fte())
	if err != nil || ruta != e.copia(t) {
		t.Fatalf("copiar: %q %v", ruta, err)
	}
	if _, err := os.Stat(e.copia(t) + ".gz"); err == nil {
		t.Fatal("al restaurar no debe quedar el .gz viejo")
	}
	if got := e.leer(t); got != "uno\ndos (tras --resume)\n" {
		t.Fatalf("%q", got)
	}
	if _, err := e.s.CerrarTranscript(ctx, "personal", e.id, e.fte()); err != nil {
		t.Fatal(err)
	}
	if got := e.leer(t); got != "uno\ndos (tras --resume)\n" {
		t.Fatalf("tras recomprimir: %q", got)
	}
}

func TestCerrarSinOriginalComprimeLaCopia(t *testing.T) {
	e, ctx := nuevoEntornoTranscript(t), context.Background()
	e.agregar(t, "uno\n")
	_, _ = e.s.CopiarTranscript(ctx, "personal", e.id, e.fte())
	if err := os.Remove(e.fuente); err != nil { // Claude lo limpió
		t.Fatal(err)
	}
	if _, err := e.s.CopiarTranscript(ctx, "personal", e.id, e.fte()); !errors.Is(err, ErrSinTranscript) {
		t.Fatalf("copiar sin original: %v", err)
	}
	if got := e.leer(t); got != "uno\n" {
		t.Fatalf("la copia sigue valiendo: %q", got)
	}
	gz, err := e.s.CerrarTranscript(ctx, "personal", e.id, e.fte())
	if err != nil || !strings.HasSuffix(gz, ".jsonl.gz") {
		t.Fatalf("cerrar sin original: %q %v", gz, err)
	}
	if got := e.leer(t); got != "uno\n" {
		t.Fatalf("%q", got)
	}
}

func TestSinTranscript(t *testing.T) {
	e, ctx := nuevoEntornoTranscript(t), context.Background()
	if _, err := e.s.CopiarTranscript(ctx, "personal", e.id, e.fte()); !errors.Is(err, ErrSinTranscript) {
		t.Fatalf("copiar: %v", err)
	}
	if _, err := e.s.CerrarTranscript(ctx, "personal", e.id, e.fte()); !errors.Is(err, ErrSinTranscript) {
		t.Fatalf("cerrar: %v", err)
	}
	if _, err := e.s.AbrirTranscript("personal", e.id); !errors.Is(err, ErrSinTranscript) {
		t.Fatalf("abrir: %v", err)
	}
	if d, _ := e.s.Almacenes.DirTranscripts("personal"); dirExiste(d) {
		t.Fatal("sin original no se crea la carpeta de transcripts")
	}
}

func dirExiste(d string) bool { st, err := os.Stat(d); return err == nil && st.IsDir() }

func TestLaRutaSugeridaSoloValeDentroDeProjects(t *testing.T) {
	e, ctx := nuevoEntornoTranscript(t), context.Background()
	e.agregar(t, "bueno\n")

	// Un archivo cualquiera con el nombre esperado, fuera de projects/.
	fuera := filepath.Join(t.TempDir(), e.id+".jsonl")
	if err := os.WriteFile(fuera, []byte("SECRETO\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := FuenteTranscript{ConfigDir: e.config, Sugerida: fuera}
	if _, err := e.s.CopiarTranscript(ctx, "personal", e.id, f); err != nil {
		t.Fatal(err)
	}
	if got := e.leer(t); got != "bueno\n" {
		t.Fatalf("se copió un archivo de fuera de projects: %q", got)
	}

	// Un enlace simbólico dentro de projects que apunta fuera tampoco vale.
	otraSesion := "11111111-2222-4333-8444-555555555555"
	enlace := filepath.Join(e.config, "projects", "-home-x-repo", otraSesion+".jsonl")
	if err := os.Symlink(fuera, enlace); err != nil {
		t.Skip("sin enlaces simbólicos:", err)
	}
	mem, _ := e.s.Almacenes.De("personal")
	_ = mem.GuardarSesion(ctx, domain.Sesion{ID: otraSesion, Workspace: "personal", Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: time.Now()})
	if _, err := e.s.CopiarTranscript(ctx, "personal", otraSesion, FuenteTranscript{ConfigDir: e.config, Sugerida: enlace}); !errors.Is(err, ErrSinTranscript) {
		t.Fatalf("un enlace hacia fuera no debe copiarse: %v", err)
	}

	// La sugerida válida se usa aunque esté en otra carpeta de proyecto.
	otra := filepath.Join(e.config, "projects", "-otro-cwd")
	_ = os.MkdirAll(otra, 0o755)
	if err := os.Rename(e.fuente, filepath.Join(otra, e.id+".jsonl")); err != nil {
		t.Fatal(err)
	}
	f = FuenteTranscript{ConfigDir: e.config, Sugerida: filepath.Join(otra, e.id+".jsonl")}
	if _, err := e.s.CopiarTranscript(ctx, "personal", e.id, f); err != nil {
		t.Fatal(err)
	}
}

func TestIDDeSesionInvalidoParaArchivo(t *testing.T) {
	e, ctx := nuevoEntornoTranscript(t), context.Background()
	for _, id := range []string{"../x", "a/b", "engram:1", "", ".."} {
		if _, err := e.s.CopiarTranscript(ctx, "personal", id, e.fte()); !errors.Is(err, ErrSinTranscript) {
			t.Errorf("id %q: %v", id, err)
		}
		if _, err := e.s.AbrirTranscript("personal", id); !errors.Is(err, ErrSinTranscript) {
			t.Errorf("abrir id %q: %v", id, err)
		}
	}
}

func TestTamanoDescomprimido(t *testing.T) {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	_, _ = zw.Write([]byte(strings.Repeat("abc", 1000)))
	_ = zw.Close()
	ruta := filepath.Join(t.TempDir(), "x.gz")
	_ = os.WriteFile(ruta, b.Bytes(), 0o600)
	if n, err := tamanoDescomprimido(ruta); err != nil || n != 3000 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	_ = os.WriteFile(ruta, []byte("ab"), 0o600)
	if _, err := tamanoDescomprimido(ruta); err == nil {
		t.Fatal("un gz de 2 bytes no es válido")
	}
}
