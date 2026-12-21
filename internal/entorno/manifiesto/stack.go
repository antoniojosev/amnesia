package manifiesto

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// candidato es lo que un detector de stack propone para un repo.
type candidato struct {
	Stack   string
	Comando string
	Tests   string
	Puerto  int
	// Seguro dice que el comando sale de algo que el repo declara (un script de
	// package.json, un target del Makefile) y no de una suposición por el
	// lenguaje: a igualdad de todo lo demás, gana.
	Seguro bool
	// Framework dice que el stack se reconoció por su punto de entrada propio
	// (artisan, manage.py): es más fuerte que un script de assets que otro stack
	// declare en el mismo repo (el «dev: vite» que trae todo Laravel), así que
	// gana incluso a un candidato Seguro.
	Framework bool
	Avisos    []string
}

// rango ordena a los candidatos: 0 un framework por su punto de entrada, 1 un
// comando que el repo declara, 2 una suposición por el lenguaje.
func (c *candidato) rango() int {
	switch {
	case c.Framework:
		return 0
	case c.Seguro:
		return 1
	}
	return 2
}

// Deteccion es lo que se supo del repo por sus archivos.
type Deteccion struct {
	// Stacks son todos los que se reconocieron, el principal primero.
	Stacks []string
	// Principal es el que da el comando del borrador (nil si ninguno lo da).
	Principal *candidato
	// Tests es el comando de pruebas del stack Principal; si ese no tiene, el del
	// primer otro stack que lo tenga (una alternativa, no una certeza).
	Tests  string
	Avisos []string
}

// detectores, por orden de preferencia cuando dos empatan.
var detectores = []func(repo) *candidato{
	detectarNode, detectarPHP, detectarPython, detectarGo, detectarRust, detectarFlutter, detectarMake,
}

// detectarStack mira los archivos de la raíz del repo y reconoce node (con next,
// nuxt, vite o astro), PHP y Laravel, Python (Django, FastAPI, Flask), Go, Rust,
// Flutter y Makefile. Solo mira la raíz: un monorepo se corrige con «dir» en el
// manifiesto propio.
func detectarStack(r repo) Deteccion {
	var cs []*candidato
	for _, d := range detectores {
		if c := d(r); c != nil {
			cs = append(cs, c)
		}
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].rango() < cs[j].rango() })
	var det Deteccion
	for _, c := range cs {
		det.Stacks = append(det.Stacks, c.Stack)
		det.Avisos = append(det.Avisos, c.Avisos...)
		if det.Principal == nil && c.Comando != "" {
			det.Principal = c
		}
	}
	// Los tests salen del mismo candidato que da el comando para que el borrador
	// sea coherente; los de otro stack solo si el principal no tiene.
	if det.Principal != nil {
		det.Tests = det.Principal.Tests
	}
	for _, c := range cs {
		if det.Tests == "" {
			det.Tests = c.Tests
		}
	}
	return det
}

// ---- node ----

type packageJSON struct {
	Scripts         map[string]string `json:"scripts"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
	PackageManager  string            `json:"packageManager"`
}

func (p packageJSON) tiene(dep string) bool {
	_, a := p.Dependencies[dep]
	_, b := p.DevDependencies[dep]
	return a || b
}

// gestorNode elige npm, pnpm, yarn o bun: por «packageManager» y, si falta, por
// el archivo de bloqueo.
func gestorNode(r repo, p packageJSON) string {
	for _, g := range []string{"pnpm", "yarn", "bun"} {
		if strings.HasPrefix(p.PackageManager, g+"@") || p.PackageManager == g {
			return g
		}
	}
	switch {
	case r.existe("pnpm-lock.yaml"):
		return "pnpm"
	case r.existe("yarn.lock"):
		return "yarn"
	case r.existe("bun.lockb") || r.existe("bun.lock"):
		return "bun"
	}
	return "npm"
}

// puertosNode son los puertos por defecto de cada framework.
var puertosNode = map[string]int{"next": 3000, "nuxt": 3000, "vite": 5173, "astro": 4321}

// scriptsArranque son los scripts que arrancan un servidor de desarrollo, por prioridad.
var scriptsArranque = []string{"dev", "start", "serve"}

func detectarNode(r repo) *candidato {
	b, err := r.leer("package.json")
	if err != nil {
		if !errors.Is(err, errNoHay) {
			return &candidato{Stack: "node", Avisos: []string{"package.json no se pudo leer: " + err.Error()}}
		}
		return nil
	}
	var p packageJSON
	if json.Unmarshal(b, &p) != nil {
		return &candidato{Stack: "node", Avisos: []string{"package.json no es un JSON válido."}}
	}
	gestor := gestorNode(r, p)
	ejecutar := func(script string) string { return gestor + " run " + script }

	c := &candidato{Stack: "node"}
	var framework string
	for _, f := range []string{"next", "nuxt", "astro", "vite"} { // nuxt y astro traen vite
		if p.tiene(f) {
			framework = f
			break
		}
	}
	if framework != "" {
		c.Stack = "node/" + framework
		c.Puerto = puertosNode[framework]
	}
	for _, s := range scriptsArranque {
		if strings.TrimSpace(p.Scripts[s]) != "" {
			c.Comando, c.Seguro = ejecutar(s), true
			break
		}
	}
	if c.Comando == "" && framework != "" {
		// Sin script: el binario del framework, que `npx` encuentra en node_modules.
		c.Comando = map[string]string{"next": "npx next dev", "nuxt": "npx nuxt dev", "astro": "npx astro dev", "vite": "npx vite"}[framework]
		if gestor == "pnpm" {
			c.Comando = strings.Replace(c.Comando, "npx ", "pnpm exec ", 1)
		}
	}
	if t := strings.TrimSpace(p.Scripts["test"]); t != "" && !strings.Contains(t, "no test specified") {
		c.Tests = ejecutar("test")
	}
	if c.Comando == "" {
		c.Avisos = append(c.Avisos, "package.json no tiene un script dev, start ni serve.")
	}
	return c
}

// ---- PHP / Laravel ----

func detectarPHP(r repo) *candidato {
	b, err := r.leer("composer.json")
	if err != nil {
		return nil
	}
	if r.existe("artisan") || strings.Contains(string(b), `"laravel/framework"`) {
		artisan := r.existe("artisan")
		return &candidato{
			Stack: "php/laravel", Comando: "php artisan serve", Puerto: 8000, Tests: "php artisan test",
			Seguro: artisan, Framework: artisan,
		}
	}
	c := &candidato{Stack: "php"}
	if r.existe("public/index.php") {
		c.Comando, c.Puerto = "php -S 127.0.0.1:8000 -t public", 8000
	}
	if r.existe("phpunit.xml") || r.existe("phpunit.xml.dist") {
		c.Tests = "vendor/bin/phpunit"
	}
	return c
}

// ---- Python ----

func detectarPython(r repo) *candidato {
	var deps strings.Builder
	hay := false
	for _, f := range []string{"requirements.txt", "pyproject.toml", "Pipfile", "setup.py", "setup.cfg"} {
		if b, err := r.leer(f); err == nil {
			hay = true
			deps.Write(b)
			deps.WriteByte('\n')
		}
	}
	django := r.existe("manage.py")
	if !hay && !django {
		return nil
	}
	texto := strings.ToLower(deps.String())
	usa := func(paquete string) bool {
		return regexp.MustCompile(`(?m)(^|[\s"'\[,])` + paquete + `([\s"'\]\[<>=!~,;]|$)`).MatchString(texto)
	}
	c := &candidato{Stack: "python"}
	if usa("pytest") || r.existeDir("tests") {
		c.Tests = "python3 -m pytest"
	}
	switch {
	case django:
		c.Stack, c.Comando, c.Puerto, c.Tests = "python/django", "python3 manage.py runserver", 8000, "python3 manage.py test"
		c.Seguro, c.Framework = true, true
	case usa("fastapi"):
		c.Stack, c.Puerto = "python/fastapi", 8000
		for _, f := range []string{"main.py", "app/main.py", "src/main.py"} {
			if r.existe(f) {
				c.Comando = "uvicorn " + strings.ReplaceAll(strings.TrimSuffix(f, ".py"), "/", ".") + ":app --reload"
				break
			}
		}
	case usa("flask") && r.existe("app.py"):
		c.Stack, c.Comando, c.Puerto = "python/flask", "flask --app app run", 5000
	default:
		for _, f := range []string{"main.py", "app.py"} {
			if r.existe(f) {
				c.Comando = "python3 " + f
				break
			}
		}
	}
	if c.Comando == "" {
		c.Avisos = append(c.Avisos, "Se reconoció Python pero no un punto de entrada (manage.py, main.py, app.py).")
	}
	return c
}

// ---- Go ----

func detectarGo(r repo) *candidato {
	if !r.existe("go.mod") {
		return nil
	}
	c := &candidato{Stack: "go", Tests: "go test ./..."}
	if r.existe("main.go") {
		c.Comando = "go run ."
		return c
	}
	var bins []string
	for _, d := range r.subdirs("cmd") {
		if r.existe("cmd/" + d + "/main.go") {
			bins = append(bins, d)
		}
	}
	switch len(bins) {
	case 0:
		c.Avisos = append(c.Avisos, "go.mod sin main.go ni cmd/<programa>/main.go: no hay qué arrancar.")
	case 1:
		c.Comando = "go run ./cmd/" + bins[0]
	default:
		c.Comando = "go run ./cmd/" + bins[0]
		c.Avisos = append(c.Avisos, fmt.Sprintf("Hay varios programas en cmd/ (%s); el borrador usa %s.", strings.Join(bins, ", "), bins[0]))
	}
	return c
}

// ---- Rust ----

func detectarRust(r repo) *candidato {
	b, err := r.leer("Cargo.toml")
	if err != nil {
		return nil
	}
	c := &candidato{Stack: "rust", Tests: "cargo test"}
	if !strings.Contains(string(b), "[package]") {
		c.Avisos = append(c.Avisos, "Cargo.toml es un workspace sin [package]: indica qué binario arrancar.")
		return c
	}
	c.Comando = "cargo run"
	return c
}

// ---- Flutter ----

func detectarFlutter(r repo) *candidato {
	b, err := r.leer("pubspec.yaml")
	if err != nil {
		return nil
	}
	var p struct {
		Dependencies map[string]any `yaml:"dependencies"`
	}
	if yaml.Unmarshal(b, &p) != nil {
		return nil
	}
	if _, ok := p.Dependencies["flutter"]; !ok {
		return nil // Dart sin Flutter
	}
	return &candidato{
		Stack: "flutter", Comando: "flutter run -d web-server", Tests: "flutter test",
		Avisos: []string{"Flutter elige el puerto al arrancar; añade --web-port al comando si necesitas uno fijo."},
	}
}

// ---- Makefile ----

// targetMakeRe captura los nombres de una regla («dev test:»), que puede llevar
// varios targets; detectarMake los separa por espacios.
var targetMakeRe = regexp.MustCompile(`(?m)^([A-Za-z0-9][^:=#\t\n]*):([^=]|$)`)

// targetsArranque son los targets que arrancan el proyecto, por prioridad.
var targetsArranque = []string{"dev", "run", "serve", "start", "up"}

func detectarMake(r repo) *candidato {
	var b []byte
	for _, f := range []string{"Makefile", "GNUmakefile", "makefile"} {
		if x, err := r.leer(f); err == nil {
			b = x
			break
		}
	}
	if b == nil {
		return nil
	}
	targets := map[string]bool{}
	for _, m := range targetMakeRe.FindAllSubmatch(b, -1) {
		for _, t := range strings.Fields(string(m[1])) {
			targets[t] = true
		}
	}
	c := &candidato{Stack: "make"}
	for _, t := range targetsArranque {
		if targets[t] {
			c.Comando, c.Seguro = "make "+t, true
			break
		}
	}
	if targets["test"] {
		c.Tests = "make test"
	}
	return c
}
