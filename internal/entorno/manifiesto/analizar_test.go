package manifiesto

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// repoDe escribe los archivos en una carpeta temporal y devuelve su ruta.
func repoDe(t *testing.T, archivos map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, contenido := range archivos {
		ruta := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ruta, []byte(contenido), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func igual(t *testing.T, que string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %#v, want %#v", que, got, want)
	}
}

func TestFixtureNodeGeneraBorrador(t *testing.T) {
	a := Analizar("testdata/node-next")
	b := a.Borrador
	igual(t, "origen", b.Origen, OrigenNinguno)
	igual(t, "nivel", b.Nivel, NivelProceso)
	igual(t, "stack", b.Stack, "node/next")
	igual(t, "comando", b.Comando, "pnpm run dev")
	igual(t, "tests", b.Tests, "pnpm run test")
	igual(t, "app", b.App, &App{Puerto: 3000})
	igual(t, "stacks", a.Stacks, []string{"node/next"})
	if err := b.Validar(); err != nil {
		t.Errorf("el borrador debe ser válido sin editar: %v", err)
	}
}

func TestFixtureComposeGeneraBorrador(t *testing.T) {
	a := Analizar("testdata/compose")
	b := a.Borrador
	igual(t, "origen", b.Origen, OrigenCompose)
	igual(t, "nivel", b.Nivel, NivelCompose)
	igual(t, "compose", b.Compose, Lista{"compose.yaml"})
	igual(t, "app", b.App, &App{Servicio: "web", PuertoInterno: 8000})
	igual(t, "datos", b.Datos, &Datos{Tipo: DatosPostgres, Servicio: "db"})
	igual(t, "stacks", a.Stacks, []string{"compose"})
	if err := b.Validar(); err != nil {
		t.Errorf("el borrador debe ser válido sin editar: %v", err)
	}

	c := a.Fuentes.Compose
	if c == nil {
		t.Fatal("falta el compose leído")
	}
	var nombres []string
	for _, s := range c.Servicios {
		nombres = append(nombres, s.Nombre)
	}
	igual(t, "servicios en el orden del archivo", nombres, []string{"db", "cache", "mailer", "web"})
	web := c.Servicios[3]
	igual(t, "puerto con variable y valor por defecto", web.Puertos, []Puerto{{Publicado: 8000, Interno: 8000}})
	igual(t, "depends_on en forma de mapa", web.DependeDe, []string{"cache", "db"})
	if !web.Build || web.NombreContenedor != "tienda-web" {
		t.Errorf("web: %+v", web)
	}
	igual(t, "puertos del mailer", c.Servicios[2].Puertos, []Puerto{{Publicado: 8025, Interno: 8025}, {Interno: 1025}})
	igual(t, "redis es de datos", c.Servicios[1].Datos, DatosRedis)

	if !strings.Contains(strings.Join(a.Avisos, "\n"), "container_name") {
		t.Errorf("debe avisar del container_name fijo: %v", a.Avisos)
	}
	// Las variables de entorno del compose no salen por la API.
	j, _ := json.Marshal(a)
	if strings.Contains(string(j), "no-es-un-secreto-real") || strings.Contains(string(j), "POSTGRES_PASSWORD") {
		t.Error("el análisis no debe llevar las variables de entorno del compose")
	}
}

func TestFixtureDevcontainerGeneraBorrador(t *testing.T) {
	a := Analizar("testdata/devcontainer")
	b := a.Borrador
	igual(t, "origen", b.Origen, OrigenDevcontainer)
	igual(t, "nivel", b.Nivel, NivelCompose)
	igual(t, "devcontainer", b.Devcontainer, ".devcontainer/devcontainer.json")
	igual(t, "preparar", b.Preparar, []string{"npm install"})
	igual(t, "puertos", b.Puertos, []int{3000, 5432, 9229})
	igual(t, "app", b.App, &App{Puerto: 3000})
	igual(t, "stacks", a.Stacks, []string{"devcontainer", "node/vite"})
	if len(b.Compose) != 0 {
		t.Errorf("sin dockerComposeFile no hay compose: %v", b.Compose)
	}
	if err := b.Validar(); err != nil {
		t.Errorf("el borrador debe ser válido sin editar: %v", err)
	}

	dc := a.Fuentes.Devcontainer
	if dc == nil {
		t.Fatal("falta el devcontainer leído")
	}
	igual(t, "image", dc.Imagen, "mcr.microsoft.com/devcontainers/typescript-node:20")
	igual(t, "nombre", dc.Nombre, "Mi app")
	igual(t, "forwardPorts", dc.Puertos, []PuertoReenviado{{Puerto: 3000}, {Servicio: "db", Puerto: 5432}, {Puerto: 9229}})
}

func TestFixtureDevcontainerConCompose(t *testing.T) {
	a := Analizar("testdata/devcontainer-compose")
	b := a.Borrador
	igual(t, "origen", b.Origen, OrigenDevcontainer)
	// Las rutas del devcontainer.json son relativas a su carpeta; el borrador las da relativas al repo.
	igual(t, "compose", b.Compose, Lista{"docker-compose.yml", ".devcontainer/docker-compose.extra.yml"})
	igual(t, "preparar (objeto, por orden de clave)", b.Preparar, []string{"composer install", "npm ci"})
	igual(t, "app", b.App, &App{Servicio: "app", Puerto: 8080, PuertoInterno: 80})
	igual(t, "datos", b.Datos, &Datos{Tipo: DatosMySQL, Servicio: "db"})
	igual(t, "stacks", a.Stacks, []string{"compose", "devcontainer"})
	igual(t, "servicio del devcontainer", a.Fuentes.Devcontainer.Servicio, "app")
	igual(t, "runServices", a.Fuentes.Devcontainer.Servicios, []string{"app", "db"})
	// El override se suma al servicio (puertos), no lo reemplaza.
	igual(t, "puertos combinados", a.Fuentes.Compose.Servicios[0].Puertos, []Puerto{{Publicado: 8080, Interno: 80}, {Interno: 3000}})
	if err := b.Validar(); err != nil {
		t.Errorf("el borrador debe ser válido sin editar: %v", err)
	}
}

func TestStacks(t *testing.T) {
	casos := []struct {
		nombre   string
		archivos map[string]string
		stack    string
		comando  string
		tests    string
		puerto   int
		nivel    int
	}{
		{"go en la raíz", map[string]string{"go.mod": "module x", "main.go": "package main"}, "go", "go run .", "go test ./...", 0, 1},
		{"go en cmd", map[string]string{"go.mod": "module x", "cmd/api/main.go": "package main"}, "go", "go run ./cmd/api", "go test ./...", 0, 1},
		{"vite", map[string]string{"package.json": `{"scripts":{"dev":"vite"},"devDependencies":{"vite":"5"}}`}, "node/vite", "npm run dev", "", 5173, 1},
		{"nuxt gana a vite", map[string]string{"package.json": `{"scripts":{"dev":"nuxt dev"},"dependencies":{"nuxt":"3","vite":"5"}}`, "yarn.lock": ""}, "node/nuxt", "yarn run dev", "", 3000, 1},
		{"astro", map[string]string{"package.json": `{"scripts":{"dev":"astro dev"},"dependencies":{"astro":"4"}}`}, "node/astro", "npm run dev", "", 4321, 1},
		{"packageManager manda sobre el lock", map[string]string{"package.json": `{"packageManager":"pnpm@9.1.0","scripts":{"start":"node ."}}`, "package-lock.json": "{}"}, "node", "pnpm run start", "", 0, 1},
		{"bun", map[string]string{"package.json": `{"scripts":{"dev":"bun --hot ."}}`, "bun.lockb": ""}, "node", "bun run dev", "", 0, 1},
		{"next sin script usa el binario", map[string]string{"package.json": `{"dependencies":{"next":"15"}}`, "pnpm-lock.yaml": ""}, "node/next", "pnpm exec next dev", "", 3000, 1},
		{"el test por defecto de npm no cuenta", map[string]string{"package.json": `{"scripts":{"dev":"x","test":"echo \"Error: no test specified\" && exit 1"}}`}, "node", "npm run dev", "", 0, 1},
		{"laravel", map[string]string{"composer.json": `{"require":{"laravel/framework":"^11"}}`, "artisan": "#!/usr/bin/env php"}, "php/laravel", "php artisan serve", "php artisan test", 8000, 1},
		{"php sin framework", map[string]string{"composer.json": `{}`, "public/index.php": "<?php", "phpunit.xml": "<phpunit/>"}, "php", "php -S 127.0.0.1:8000 -t public", "vendor/bin/phpunit", 8000, 1},
		{"django", map[string]string{"manage.py": "", "requirements.txt": "django==5"}, "python/django", "python3 manage.py runserver", "python3 manage.py test", 8000, 1},
		{"fastapi", map[string]string{"requirements.txt": "fastapi\nuvicorn\npytest", "app/main.py": ""}, "python/fastapi", "uvicorn app.main:app --reload", "python3 -m pytest", 8000, 1},
		{"flask", map[string]string{"pyproject.toml": "[project]\ndependencies=[\"flask>=3\"]", "app.py": ""}, "python/flask", "flask --app app run", "", 5000, 1},
		{"python suelto", map[string]string{"requirements.txt": "requests", "main.py": ""}, "python", "python3 main.py", "", 0, 1},
		{"rust", map[string]string{"Cargo.toml": "[package]\nname=\"x\""}, "rust", "cargo run", "cargo test", 0, 1},
		{"flutter", map[string]string{"pubspec.yaml": "name: x\ndependencies:\n  flutter:\n    sdk: flutter\n"}, "flutter", "flutter run -d web-server", "flutter test", 0, 1},
		{"makefile", map[string]string{"Makefile": ".PHONY: dev test\nCC := gcc\ndev:\n\t./run\ntest:\n\t./t\n"}, "make", "make dev", "make test", 0, 1},
		{"un target del Makefile gana a la suposición por el lenguaje", map[string]string{"go.mod": "module x", "main.go": "", "Makefile": "run:\n\tgo run ./cmd/x\n"}, "make", "make run", "go test ./...", 0, 1},
		{"laravel con el package.json de vite que trae el esqueleto", map[string]string{
			"composer.json": `{"require":{"laravel/framework":"^11"}}`, "artisan": "#!/usr/bin/env php",
			"package.json": `{"scripts":{"dev":"vite","build":"vite build"},"devDependencies":{"vite":"^5"}}`,
		}, "php/laravel", "php artisan serve", "php artisan test", 8000, 1},
		{"django con vite para los assets", map[string]string{
			"manage.py": "", "requirements.txt": "django==5",
			"package.json": `{"scripts":{"dev":"vite"},"devDependencies":{"vite":"^5"}}`,
		}, "python/django", "python3 manage.py runserver", "python3 manage.py test", 8000, 1},
		{"los tests son del stack que da el comando", map[string]string{
			"package.json": `{"scripts":{"dev":"vite"},"devDependencies":{"vite":"5"}}`, "go.mod": "module x",
		}, "node/vite", "npm run dev", "go test ./...", 5173, 1}, // node no tiene tests: alternativa
		{"los tests del principal mandan sobre los de otro stack", map[string]string{
			"package.json": `{"scripts":{"dev":"vite","test":"vitest"},"devDependencies":{"vite":"5"}}`, "go.mod": "module x",
		}, "node/vite", "npm run dev", "npm run test", 5173, 1},
		{"varios targets en una línea del Makefile", map[string]string{"Makefile": "dev test:\n\t./run\n"}, "make", "make dev", "make test", 0, 1},
		{"solo reconocido, sin comando", map[string]string{"go.mod": "module x"}, "go", "", "go test ./...", 0, 0},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			a := Analizar(repoDe(t, c.archivos))
			b := a.Borrador
			igual(t, "stack", b.Stack, c.stack)
			igual(t, "comando", b.Comando, c.comando)
			igual(t, "tests", b.Tests, c.tests)
			igual(t, "nivel", b.Nivel, c.nivel)
			igual(t, "origen", b.Origen, OrigenNinguno)
			puerto := 0
			if b.App != nil {
				puerto = b.App.Puerto
			}
			igual(t, "puerto", puerto, c.puerto)
			if err := b.Validar(); err != nil {
				t.Errorf("el borrador debe ser válido: %v", err)
			}
		})
	}
}

func TestGoConVariosProgramasAvisa(t *testing.T) {
	a := Analizar(repoDe(t, map[string]string{"go.mod": "module x", "cmd/b/main.go": "", "cmd/a/main.go": ""}))
	igual(t, "comando", a.Borrador.Comando, "go run ./cmd/a")
	if !strings.Contains(strings.Join(a.Avisos, "\n"), "varios programas") {
		t.Errorf("avisos: %v", a.Avisos)
	}
}

func TestRepoSinNadaObservaSolo(t *testing.T) {
	a := Analizar(repoDe(t, map[string]string{"README.md": "hola"}))
	igual(t, "nivel", a.Borrador.Nivel, NivelObservar)
	igual(t, "origen", a.Borrador.Origen, OrigenNinguno)
	if len(a.Stacks) != 0 || len(a.Avisos) == 0 {
		t.Errorf("stacks=%v avisos=%v", a.Stacks, a.Avisos)
	}
}

func TestPrioridadDeFuentes(t *testing.T) {
	compose := "services:\n  web:\n    build: .\n    ports: ['3000:3000']\n"
	dcImagen := `{"image":"node:20"}`
	t.Run("compose de la raíz gana a un devcontainer con imagen", func(t *testing.T) {
		a := Analizar(repoDe(t, map[string]string{"compose.yml": compose, ".devcontainer/devcontainer.json": dcImagen}))
		igual(t, "origen", a.Borrador.Origen, OrigenCompose)
		igual(t, "stacks", a.Stacks, []string{"compose", "devcontainer"})
		if a.Fuentes.Devcontainer == nil {
			t.Error("el devcontainer se informa aunque no mande")
		}
	})
	t.Run("devcontainer con compose gana al compose de la raíz", func(t *testing.T) {
		a := Analizar(repoDe(t, map[string]string{
			"compose.yaml": compose, "otro.yml": "services:\n  api:\n    image: x\n    ports: ['9000']\n",
			".devcontainer/devcontainer.json": `{"dockerComposeFile":"../otro.yml","service":"api"}`,
		}))
		igual(t, "origen", a.Borrador.Origen, OrigenDevcontainer)
		igual(t, "compose", a.Borrador.Compose, Lista{"otro.yml"})
		igual(t, "app", a.Borrador.App.Servicio, "api")
	})
	t.Run("el override de compose se suma", func(t *testing.T) {
		a := Analizar(repoDe(t, map[string]string{
			"docker-compose.yml":          compose,
			"docker-compose.override.yml": "services:\n  web:\n    ports: ['9229']\n",
		}))
		igual(t, "compose", a.Borrador.Compose, Lista{"docker-compose.yml", "docker-compose.override.yml"})
		igual(t, "puertos", a.Fuentes.Compose.Servicios[0].Puertos, []Puerto{{Publicado: 3000, Interno: 3000}, {Interno: 9229}})
	})
	t.Run("compose roto: aviso y se sigue con el stack", func(t *testing.T) {
		a := Analizar(repoDe(t, map[string]string{"compose.yaml": "services: [", "go.mod": "module x", "main.go": ""}))
		igual(t, "origen", a.Borrador.Origen, OrigenNinguno)
		igual(t, "stack", a.Borrador.Stack, "go")
		if !strings.Contains(strings.Join(a.Avisos, "\n"), "compose.yaml") {
			t.Errorf("avisos: %v", a.Avisos)
		}
	})
	t.Run("devcontainer vacío no manda", func(t *testing.T) {
		a := Analizar(repoDe(t, map[string]string{".devcontainer/devcontainer.json": `{"name":"x"}`, "Cargo.toml": "[package]"}))
		igual(t, "stack", a.Borrador.Stack, "rust")
		if a.Fuentes.Devcontainer != nil {
			t.Error("no debe ofrecerse un devcontainer que no dice cómo arrancar")
		}
	})
}

func TestDevcontainerBuildYRutasQueEscapan(t *testing.T) {
	a := Analizar(repoDe(t, map[string]string{
		".devcontainer/devcontainer.json": `{"build":{"dockerfile":"Dockerfile","context":".."},"dockerComposeFile":"../../fuera.yml"}`,
	}))
	dc := a.Fuentes.Devcontainer
	igual(t, "dockerfile", dc.Dockerfile, ".devcontainer/Dockerfile")
	igual(t, "contexto", dc.Contexto, ".")
	if len(dc.Compose) != 0 {
		t.Errorf("un compose fuera del repo se descarta: %v", dc.Compose)
	}
	if !strings.Contains(strings.Join(a.Avisos, "\n"), "sale del repo") {
		t.Errorf("avisos: %v", a.Avisos)
	}
	// Forma antigua: dockerFile en la raíz.
	a = Analizar(repoDe(t, map[string]string{".devcontainer.json": `{"dockerFile":"Dockerfile"}`}))
	igual(t, "dockerFile antiguo", a.Fuentes.Devcontainer.Dockerfile, "Dockerfile")
	igual(t, "ruta", a.Fuentes.Devcontainer.Ruta, ".devcontainer.json")
}

func TestDevcontainerEnSubcarpeta(t *testing.T) {
	a := Analizar(repoDe(t, map[string]string{
		".devcontainer/b/devcontainer.json": `{"image":"b"}`,
		".devcontainer/a/devcontainer.json": `{"image":"a"}`,
	}))
	igual(t, "ruta", a.Fuentes.Devcontainer.Ruta, ".devcontainer/a/devcontainer.json")
	if !strings.Contains(strings.Join(a.Avisos, "\n"), "varias configuraciones") {
		t.Errorf("avisos: %v", a.Avisos)
	}
}

func TestDevcontainerInvalidoEsAvisoSinContenido(t *testing.T) {
	a := Analizar(repoDe(t, map[string]string{".devcontainer/devcontainer.json": `{"image": "x", "secreto": hunter2}`}))
	igual(t, "origen", a.Borrador.Origen, OrigenNinguno)
	j := strings.Join(a.Avisos, "\n")
	if !strings.Contains(j, "devcontainer.json") || strings.Contains(j, "hunter2") {
		t.Errorf("avisos: %v", a.Avisos)
	}
}

func TestUnEnlaceFueraDelRepoNoSeLee(t *testing.T) {
	fuera := repoDe(t, map[string]string{"compose.yaml": "services:\n  web:\n    image: x\n    ports: ['80']\n"})
	dir := repoDe(t, map[string]string{"README.md": "x"})
	if err := os.Symlink(filepath.Join(fuera, "compose.yaml"), filepath.Join(dir, "compose.yaml")); err != nil {
		t.Skip("sin symlinks:", err)
	}
	a := Analizar(dir)
	igual(t, "origen", a.Borrador.Origen, OrigenNinguno)
	if a.Fuentes.Compose != nil {
		t.Error("un compose.yaml que apunta fuera del repo no se lee")
	}
}

func TestArchivoGrandeNoSeLee(t *testing.T) {
	a := Analizar(repoDe(t, map[string]string{"compose.yaml": "services:\n" + strings.Repeat("# relleno\n", 120_000)}))
	igual(t, "origen", a.Borrador.Origen, OrigenNinguno)
	if !strings.Contains(strings.Join(a.Avisos, "\n"), "pesa más de") {
		t.Errorf("avisos: %v", a.Avisos)
	}
}

func TestQuitarJSONC(t *testing.T) {
	entrada := "\xef\xbb\xbf// cabecera\n{\n  \"url\": \"https://x.test/a//b\", /* bloque */\n  \"a\": [1, 2,],\n  \"s\": \"coma, }\\\" y // no\",\n}\n"
	var v struct {
		URL string `json:"url"`
		A   []int  `json:"a"`
		S   string `json:"s"`
	}
	if err := json.Unmarshal(quitarJSONC([]byte(entrada)), &v); err != nil {
		t.Fatal(err)
	}
	igual(t, "url", v.URL, "https://x.test/a//b")
	igual(t, "lista", v.A, []int{1, 2})
	igual(t, "cadena con comentario y llave", v.S, "coma, }\" y // no")
	// Un comentario sin cerrar no cuelga ni desborda.
	_ = quitarJSONC([]byte(`{"a": 1 /* sin cerrar`))
	_ = quitarJSONC([]byte(`{"a": 1 //`))
}

func TestPuertosDeCompose(t *testing.T) {
	casos := []struct {
		in   any
		want Puerto
		ok   bool
	}{
		{3000, Puerto{Interno: 3000}, true},
		{"3000", Puerto{Interno: 3000}, true},
		{"8080:80", Puerto{Publicado: 8080, Interno: 80}, true},
		{"127.0.0.1:8080:80/tcp", Puerto{Publicado: 8080, Interno: 80}, true},
		{"[::1]:8080:80", Puerto{Publicado: 8080, Interno: 80}, true},
		{"5353:53/udp", Puerto{Publicado: 5353, Interno: 53, Protocolo: "udp"}, true},
		{"8000-8010:9000-9010", Puerto{Publicado: 8000, Interno: 9000, Rango: true}, true},
		{"${PUERTO:-4000}:80", Puerto{Publicado: 4000, Interno: 80}, true},
		{"${PUERTO}:80", Puerto{Interno: 80}, true},
		{map[string]any{"target": 80, "published": "8081", "protocol": "tcp"}, Puerto{Publicado: 8081, Interno: 80}, true},
		{map[string]any{"target": 80, "published": 8081, "protocol": "udp"}, Puerto{Publicado: 8081, Interno: 80, Protocolo: "udp"}, true},
		{"nada", Puerto{}, false},
		{"1:2:3:4", Puerto{}, false},
		{"0", Puerto{}, false},
	}
	for _, c := range casos {
		got, ok := puertoCompose(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%v: got %+v %v, want %+v %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestTipoDatos(t *testing.T) {
	for imagen, want := range map[string]string{
		"postgres:16": DatosPostgres, "postgis/postgis:16-3.4": DatosPostgres, "bitnami/postgresql": DatosPostgres,
		"timescale/timescaledb:latest-pg16": DatosPostgres, "mysql:8": DatosMySQL, "mariadb": DatosMySQL,
		"redis:7-alpine": DatosRedis, "docker.io/library/redis@sha256:abc": DatosRedis, "mongo:7": DatosMongo,
		"mongo-express": "", "redis-commander": "", "nginx": "", "": "", "pgadmin4": "",
	} {
		if got := tipoDatos(imagen); got != want {
			t.Errorf("%q: got %q, want %q", imagen, got, want)
		}
	}
}

func TestComandosDeUnaListaVuelvenAPartirseIgual(t *testing.T) {
	// Es el contrato con integraciones.Dividir, que parte la línea sin shell.
	args := []string{"sh", "-c", "echo 'hola mundo' && ls", "", `a"b`, `c\d`}
	got, err := integraciones.Dividir(unirArgs(args))
	if err != nil {
		t.Fatal(err)
	}
	igual(t, "argumentos", got, args)
}

func TestComposeEnContenedorNoHeredaTestsDelHost(t *testing.T) {
	a := Analizar(repoDe(t, map[string]string{
		"compose.yaml": "services:\n  web:\n    build: .\n    ports: ['3000:3000']\n",
		"package.json": `{"scripts":{"dev":"vite","test":"vitest"},"devDependencies":{"vite":"5"}}`,
	}))
	igual(t, "origen", a.Borrador.Origen, OrigenCompose)
	igual(t, "tests", a.Borrador.Tests, "")
	if !strings.Contains(strings.Join(a.Avisos, "\n"), "npm run test") {
		t.Errorf("debe avisar del comando de pruebas que no se usó: %v", a.Avisos)
	}
	if err := a.Borrador.Validar(); err != nil {
		t.Error(err)
	}
}

func TestDevcontainerConComposeUsaElServicioDelDevcontainer(t *testing.T) {
	a := Analizar(repoDe(t, map[string]string{
		".devcontainer/devcontainer.json":  `{"dockerComposeFile":"docker-compose.yml","service":"app","forwardPorts":[3000]}`,
		".devcontainer/docker-compose.yml": "services:\n  app:\n    build: .\n    command: sleep infinity\n  db:\n    image: postgres:16\n",
	}))
	b := a.Borrador
	igual(t, "origen", b.Origen, OrigenDevcontainer)
	igual(t, "app", b.App, &App{Servicio: "app", Puerto: 3000, PuertoInterno: 3000})
	igual(t, "datos", b.Datos, &Datos{Tipo: DatosPostgres, Servicio: "db"})
	if strings.Contains(strings.Join(a.Avisos, "\n"), "Ningún servicio de compose publica puertos") {
		t.Errorf("forwardPorts declara el 3000: no debe avisar de que no hay app: %v", a.Avisos)
	}
	if err := b.Validar(); err != nil {
		t.Error(err)
	}
	// Sin forwardPorts ni puertos publicados el aviso sí corresponde.
	a = Analizar(repoDe(t, map[string]string{
		"compose.yaml": "services:\n  app:\n    image: x\n",
	}))
	if !strings.Contains(strings.Join(a.Avisos, "\n"), "Ningún servicio de compose publica puertos") {
		t.Errorf("avisos: %v", a.Avisos)
	}
}

// devcontainerCompose arma un repo con un devcontainer.json sobre compose cuyo
// servicio de desarrollo es «dev» (service) y el compose dado.
func devcontainerCompose(t *testing.T, devcontainer, compose string) Analisis {
	t.Helper()
	return Analizar(repoDe(t, map[string]string{
		".devcontainer/devcontainer.json":  devcontainer,
		".devcontainer/docker-compose.yml": compose,
	}))
}

const composeDevYWeb = "services:\n  dev:\n    build: .\n    command: sleep infinity\n  web:\n    image: nginx\n    ports: ['8080:80']\n  db:\n    image: postgres:16\n"

// Si forwardPorts apunta de forma explícita a otro servicio y a ninguno del
// contenedor de desarrollo, la app es ese servicio (E1.1, deuda de revisión).
func TestForwardPortsHaciaOtroServicioEligeEseComoApp(t *testing.T) {
	a := devcontainerCompose(t,
		`{"dockerComposeFile":"docker-compose.yml","service":"dev","forwardPorts":["web:8080"]}`, composeDevYWeb)
	igual(t, "app", a.Borrador.App, &App{Servicio: "web", Puerto: 8080, PuertoInterno: 80})
	if err := a.Borrador.Validar(); err != nil {
		t.Error(err)
	}

	// Un puerto del propio contenedor de desarrollo (sin servicio o con el suyo)
	// manda aunque haya otro reenviado a otro servicio.
	for _, fp := range []string{`[3000, "web:8080"]`, `["dev:3000", "web:8080"]`} {
		a = devcontainerCompose(t,
			`{"dockerComposeFile":"docker-compose.yml","service":"dev","forwardPorts":`+fp+`}`, composeDevYWeb)
		igual(t, "app con "+fp, a.Borrador.App, &App{Servicio: "dev", Puerto: 3000, PuertoInterno: 3000})
	}

	// Un servicio de datos reenviado («db:5432») no es la app.
	a = devcontainerCompose(t,
		`{"dockerComposeFile":"docker-compose.yml","service":"dev","forwardPorts":["db:5432"]}`, composeDevYWeb)
	igual(t, "app con solo db", a.Borrador.App, &App{Servicio: "dev"})

	// Un servicio que no existe en el compose tampoco.
	a = devcontainerCompose(t,
		`{"dockerComposeFile":"docker-compose.yml","service":"dev","forwardPorts":["fantasma:8080"]}`, composeDevYWeb)
	igual(t, "app con servicio inexistente", a.Borrador.App, &App{Servicio: "dev"})
}

// Si el service del devcontainer no existe en el compose y la app sale de otro
// servicio, el forwardPorts del contenedor de desarrollo no es su puerto (E1.1).
func TestServicioDelDevcontainerInexistenteNoHeredaSuPuerto(t *testing.T) {
	a := devcontainerCompose(t,
		`{"dockerComposeFile":"docker-compose.yml","service":"nada","forwardPorts":[3000]}`, composeDevYWeb)
	igual(t, "app", a.Borrador.App, &App{Servicio: "web", PuertoInterno: 80})
	if j := strings.Join(a.Avisos, "\n"); !strings.Contains(j, `"nada"`) {
		t.Errorf("debe avisar de que el service no existe en el compose: %v", a.Avisos)
	}
	if err := a.Borrador.Validar(); err != nil {
		t.Error(err)
	}
}

func TestComposeConUnCampoDeTipoMalDicePorQueYDonde(t *testing.T) {
	a := Analizar(repoDe(t, map[string]string{
		"compose.yaml": "services:\n  web:\n    image: x\n    profiles: dev-secreto\n",
	}))
	j := strings.Join(a.Avisos, "\n")
	if !strings.Contains(j, "line 4") || !strings.Contains(j, "cannot unmarshal") {
		t.Errorf("el aviso debe decir la línea y el tipo: %v", a.Avisos)
	}
	if strings.Contains(j, "dev-secreto") {
		t.Errorf("el aviso no debe citar el valor: %v", a.Avisos)
	}
}

// yaml.v3 cita el valor entre acentos graves; si el valor lleva uno, el aviso
// no debe conservar ninguna parte (E1.1).
func TestYamlMotivoNoCitaUnValorConAcentoGrave(t *testing.T) {
	for _, valor := range []string{"ab`cdefghijk", "`secreto-largo`", "a` into b`"} {
		a := Analizar(repoDe(t, map[string]string{
			"compose.yaml": "services:\n  web:\n    image: x\n    profiles: \"" + valor + "\"\n",
		}))
		j := strings.Join(a.Avisos, "\n")
		if !strings.Contains(j, "cannot unmarshal !!str into []string") {
			t.Errorf("%q: el aviso debe decir el tipo sin el valor: %v", valor, a.Avisos)
		}
		for _, trozo := range []string{"cdef", "secre", "b`"} {
			if strings.Contains(j, trozo) {
				t.Errorf("%q: el aviso cita parte del valor (%q): %v", valor, trozo, a.Avisos)
			}
		}
	}
}

// Los errores salen siempre en el mismo orden (el de los campos), no en el de
// recorrer un mapa (E1.2).
func TestValidarDaLosErroresDeSenalesEnOrden(t *testing.T) {
	m := Manifiesto{Nivel: NivelProceso, Comando: "x", App: &App{Puerto: 70000, PuertoInterno: -1, ListoLog: "(", Falla: "["}}
	primero := m.Validar().Error()
	for _, campo := range [][2]string{{"app.puerto:", "app.puerto_interno:"}, {"app.puerto_interno:", "app.listo_log:"}, {"app.listo_log:", "app.falla:"}} {
		if strings.Index(primero, campo[0]) < 0 || strings.Index(primero, campo[0]) > strings.Index(primero, campo[1]) {
			t.Fatalf("%s debe ir antes que %s:\n%s", campo[0], campo[1], primero)
		}
	}
	for i := 0; i < 50; i++ {
		if got := m.Validar().Error(); got != primero {
			t.Fatalf("el orden cambió entre corridas:\n%s\n---\n%s", primero, got)
		}
	}
}

// El manifiesto valida lo que readiness va a usar: la ruta de salud y las dos
// expresiones regulares (E1.2).
func TestValidarSenalesDeListo(t *testing.T) {
	base := func(a App) Manifiesto { return Manifiesto{Nivel: NivelProceso, Comando: "npm run dev", App: &a} }
	for _, a := range []App{{Listo: "/health"}, {Listo: "/a/b?x=1"}, {ListoLog: `ready in \d+ ms`}, {Falla: `(?i)fatal`}, {}} {
		if err := base(a).Validar(); err != nil {
			t.Errorf("%+v: %v", a, err)
		}
	}
	for _, a := range []App{{Listo: "health"}, {Listo: "//otro/x"}, {Listo: "/a b"}, {ListoLog: "("}, {Falla: "[a-"}} {
		err := base(a).Validar()
		if !errors.Is(err, ErrInvalido) {
			t.Errorf("%+v debería ser inválido: %v", a, err)
		}
	}
}
