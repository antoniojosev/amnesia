package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/yamlmigra"
)

const workspaceAntiguo = `# Workspace nimbo: la identidad es la distro.
nombre: nimbo
host: h
raiz: /home/a/nimbo
repos:
  gestionados: [vitrina]   # los de trabajo
  contexto: [docs]
identidad: {claude_config_dir: /c, env: {K: /tmp/k}}
worktrees: {ruta: "{repo}/wt/{slug}", rama: "{tipo}/{slug}", base_por_defecto: main}
puertos: {desde: 41000, hasta: 41999}
tablero: {id: nub, prefijo: NUB}
cierre: {modelo: haiku, bloqueante: true}
modelo: sonnet
memoria: {por_mensaje: amplio, paquete_chars: 5000, commits: visible}
integraciones:
  procesos: propio
  secretos:
    cargar: { comando: "op inject -i plantilla.env" }
limpieza: {destruir_dias: 3}
contexto: {carpeta: /home/a/ctx, memoria_compartida: true}
permisos: {destructivos: [kubectl delete]}
prs: {rama_qa: qa}
entorno: {shell: lista, variables: [PATH], excluir: [SECRETO]}
`

func TestCargarMigraWorkspaceAntiguo(t *testing.T) {
	dir := t.TempDir()
	ruta := filepath.Join(dir, "nimbo.yaml")
	os.WriteFile(ruta, []byte(workspaceAntiguo), 0o600)
	wss, err := Cargar(dir)
	if err != nil || len(wss) != 1 {
		t.Fatalf("%v %d", err, len(wss))
	}
	ws := wss[0]
	if ws.Nombre != "nimbo" || ws.Raiz != "/home/a/nimbo" || len(ws.Repos.Gestionados) != 1 || len(ws.Repos.Contexto) != 1 || ws.Identidad.ClaudeConfigDir != "/c" || ws.Identidad.Env["K"] != "/tmp/k" {
		t.Fatalf("%+v", ws)
	}
	if ws.Worktrees.Ruta != "{repo}/wt/{slug}" || ws.Worktrees.Rama != "{tipo}/{slug}" || ws.Worktrees.BasePorDefecto != "main" || ws.Puertos.Desde != 41000 || ws.Puertos.Hasta != 41999 || ws.Tablero.Prefijo != "NUB" {
		t.Fatalf("%+v", ws)
	}
	if ws.Cierre.Modelo != "haiku" || !ws.Cierre.Bloqueante || ws.Modelo != "sonnet" || ws.Memoria.PorMensaje != "amplio" || ws.Memoria.PaqueteChars != 5000 || ws.Memoria.Commits != "visible" {
		t.Fatalf("%+v", ws)
	}
	if ws.Integraciones.Procesos != "propio" || len(ws.Integraciones.Secretos.Cargar.Comando) != 4 || ws.Limpieza.DestruirDias != 3 || ws.Contexto.Carpeta != "/home/a/ctx" || !ws.Contexto.MemoriaCompartida {
		t.Fatalf("%+v", ws)
	}
	if len(ws.Permisos.Destructivos) != 1 || ws.PRs.RamaQA != "qa" || ws.Entorno.Shell != "lista" || len(ws.Entorno.Variables) != 1 || len(ws.Entorno.Excluir) != 1 {
		t.Fatalf("%+v", ws)
	}
	b, _ := os.ReadFile(ruta)
	txt := string(b)
	for _, q := range []string{"# Workspace nimbo", "name: nimbo", "root: /home/a/nimbo", "managed: [vitrina] # los de trabajo", "context: [docs]", "identity:", "worktrees: {path:", "branch:", "default_base: main}", "ports: {from: 41000, to: 41999}", "board: {id: nub, prefix: NUB}", "closing: {model: haiku, blocking: true}", "\nmodel: sonnet", "memory: {per_message: amplio, package_chars: 5000", "integrations:", "processes: propio", "secrets:", "load: {command:", "cleanup: {destroy_days: 3}", "context: {folder: /home/a/ctx, shared_memory: true}", "permissions: {destructive:", "prs: {qa_branch: qa}", "environment: {shell: lista, variables: [PATH], exclude: [SECRETO]}"} {
		if !strings.Contains(txt, q) {
			t.Errorf("falta %q en:\n%s", q, txt)
		}
	}
	for _, viejo := range []string{"nombre:", "raiz:", "gestionados:", "contexto:", "identidad:", "ruta:", "rama:", "base_por_defecto:", "puertos:", "desde:", "hasta:", "tablero:", "prefijo:", "cierre:", "modelo:", "bloqueante:", "memoria:", "por_mensaje:", "paquete_chars:", "integraciones:", "procesos:", "secretos:", "cargar:", "comando:", "limpieza:", "destruir_dias:", "carpeta:", "memoria_compartida:", "permisos:", "destructivos:", "rama_qa:", "entorno:", "excluir:"} {
		if strings.Contains(txt, viejo) {
			t.Errorf("queda %q:\n%s", viejo, txt)
		}
	}
	if r, err := os.ReadFile(ruta + yamlmigra.SufijoRespaldo); err != nil || string(r) != workspaceAntiguo {
		t.Fatalf("respaldo: %v", err)
	}
	// El respaldo no es un workspace más.
	if wss, err := Cargar(dir); err != nil || len(wss) != 1 {
		t.Fatalf("segunda carga: %v %d", err, len(wss))
	}
}

func TestCargarWorkspaceNuevoNoSeToca(t *testing.T) {
	dir := t.TempDir()
	ruta := filepath.Join(dir, "a.yaml")
	nuevo := "name: a\nroot: /x\nrepos: {managed: [r]}\nclosing: {model: haiku}\n"
	os.WriteFile(ruta, []byte(nuevo), 0o600)
	wss, err := Cargar(dir)
	if err != nil || wss[0].Nombre != "a" || wss[0].Cierre.Modelo != "haiku" {
		t.Fatalf("%+v %v", wss, err)
	}
	if b, _ := os.ReadFile(ruta); string(b) != nuevo {
		t.Fatalf("cambió: %q", b)
	}
	if _, err := os.Stat(ruta + yamlmigra.SufijoRespaldo); err == nil {
		t.Fatal("no debía haber respaldo")
	}
}

func TestCargarWorkspaceMezcla(t *testing.T) {
	dir := t.TempDir()
	ruta := filepath.Join(dir, "a.yaml")
	os.WriteFile(ruta, []byte("name: a\nraiz: /x\nrepos: {gestionados: [r], context: [c]}\nclosing: {modelo: haiku}\nworktrees: {path: p, rama: b}\n"), 0o600)
	wss, err := Cargar(dir)
	if err != nil {
		t.Fatal(err)
	}
	ws := wss[0]
	if ws.Nombre != "a" || ws.Raiz != "/x" || len(ws.Repos.Gestionados) != 1 || len(ws.Repos.Contexto) != 1 || ws.Cierre.Modelo != "haiku" || ws.Worktrees.Ruta != "p" || ws.Worktrees.Rama != "b" {
		t.Fatalf("%+v", ws)
	}
	b, _ := os.ReadFile(ruta)
	txt := string(b)
	if strings.Contains(txt, "raiz") || strings.Contains(txt, "gestionados") || strings.Contains(txt, "modelo") || strings.Contains(txt, "rama") || !strings.Contains(txt, "root: /x") {
		t.Fatalf("%s", txt)
	}
}

// Los editores en sitio encuentran el workspace aunque su archivo aún tenga las
// claves antiguas, y lo dejan con las nuevas.
func TestEditoresEnSitioConClavesAntiguas(t *testing.T) {
	dir := t.TempDir()
	ruta := filepath.Join(dir, "acme.yaml")
	os.WriteFile(ruta, []byte("nombre: acme\nraiz: /x\nrepos:\n  gestionados: [a]\n"), 0o600)
	if r, err := RutaDe(dir, "acme"); err != nil || r != ruta {
		t.Fatalf("RutaDe: %q %v", r, err)
	}
	if err := AnadirRepo(dir, "acme", "b", PapelTrabajo); err != nil {
		t.Fatal(err)
	}
	if err := FijarTablero(dir, "acme", Tablero{ID: "acm", Prefijo: "ACM"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(ruta)
	txt := string(b)
	if !strings.Contains(txt, "name: acme") || !strings.Contains(txt, "managed:") || !strings.Contains(txt, "board:") || strings.Contains(txt, "nombre") || strings.Contains(txt, "gestionados") {
		t.Fatalf("%s", txt)
	}
	wss, err := Cargar(dir)
	if err != nil || len(wss[0].Repos.Gestionados) != 2 || wss[0].Tablero.ID != "acm" {
		t.Fatalf("%+v %v", wss, err)
	}
}
