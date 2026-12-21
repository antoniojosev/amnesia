package canal

import (
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestClasificarArchivos(t *testing.T) {
	for nombre, c := range map[string]struct {
		rutas  []string
		quiero Actividad
	}{
		"sin archivos":                 {nil, ActividadDesconocida},
		"go":                           {[]string{"internal/api/pagos.go"}, ActividadBackend},
		"sql":                          {[]string{"db/migraciones/001.sql"}, ActividadBackend},
		"ts en carpeta de servidor":    {[]string{"src/server/routes/pagos.ts"}, ActividadBackend},
		"ts suelto es interfaz":        {[]string{"src/componentes/boton.ts"}, ActividadFrontend},
		"tsx":                          {[]string{"web/src/App.tsx"}, ActividadFrontend},
		"css":                          {[]string{"web/estilos.css"}, ActividadFrontend},
		"compose":                      {[]string{"docker-compose.yml"}, ActividadConfig},
		"dockerfile":                   {[]string{"Dockerfile"}, ActividadConfig},
		"markdown":                     {[]string{"docs/guia.md"}, ActividadDocs},
		"readme":                       {[]string{"README"}, ActividadDocs},
		"carpeta docs sin extensión":   {[]string{"docs/LEEME"}, ActividadDocs},
		"solo documentación":           {[]string{"README.md", "docs/uso.md", "CHANGELOG.md"}, ActividadDocs},
		"backend gana a documentación": {[]string{"docs/uso.md", "cmd/app/main.go"}, ActividadBackend},
		"interfaz gana a docs":         {[]string{"README.md", "web/a.tsx"}, ActividadFrontend},
		"imagen":                       {[]string{"assets/logo.png"}, ActividadOtra},
		"ruta de windows":              {[]string{`internal\api\x.go`}, ActividadBackend},
		"mayúsculas":                   {[]string{"Internal/API/X.GO"}, ActividadBackend},
		"vacía se ignora":              {[]string{"", "docs/a.md"}, ActividadDocs},
	} {
		if got := ClasificarArchivos(c.rutas); got != c.quiero {
			t.Errorf("%s: %v, quiero %v", nombre, got, c.quiero)
		}
	}
}

func TestPedido(t *testing.T) {
	for _, c := range []struct {
		b       Bloque
		mensaje string
		quiero  bool
	}{
		{BloqueEntorno, "prueba el login", true},
		{BloqueEntorno, "Pruébalo con la tarjeta de prueba", true},
		{BloqueEntorno, "¿puedes probarlo?", true},
		{BloqueEntorno, "levanta el entorno", true},
		{BloqueEntorno, "LEVANTA la app y dime", true},
		{BloqueEntorno, "no conecta a la base", true},
		{BloqueEntorno, "la app no se conecta", true},
		{BloqueEntorno, "refactoriza el módulo de pagos", false},
		{BloqueEntorno, "hay un problema con la prueba..", true}, // «prueba» como palabra suelta
		{BloqueEntorno, "es probable que falle", false},          // «probable» no es «probar»
		{BloqueEntorno, "no conectado todavía", false},
		{BloqueEntorno, "", false},
		{BloqueEntorno, "   ", false},
		{BloqueTerminales, "mira la otra terminal", true},
		{BloqueTerminales, "prueba el login", false},
		{BloqueRelevo, "retoma donde quedamos", true},
		{BloqueMemoria, "¿recuerdas lo que decidimos?", true},
		{BloqueMemoria, "levanta el entorno", false},
		{"inventado", "prueba", false},
	} {
		if got := Pedido(c.b, c.mensaje); got != c.quiero {
			t.Errorf("Pedido(%s, %q) = %v, quiero %v", c.b, c.mensaje, got, c.quiero)
		}
	}
}

func entornoCaido() map[Bloque]Hecho {
	return map[Bloque]Hecho{BloqueEntorno: {Mal: true, Senal: "Entorno caído desde las 10:42."}}
}

func bloques(os []Oferta) []Bloque {
	var out []Bloque
	for _, o := range os {
		out = append(out, o.Bloque)
	}
	return out
}

// Regla del plan: una sesión que edita código de backend recibe la señal del
// entorno; una de documentación no.
func TestSesionDeBackendRecibeLaSenalDelEntornoYLaDeDocumentacionNo(t *testing.T) {
	backend := Elegir(Situacion{Archivos: []string{"internal/api/pagos.go", "internal/api/pagos_test.go"}, Hechos: entornoCaido()})
	if len(backend) != 1 || backend[0].Bloque != BloqueEntorno {
		t.Fatalf("backend: %+v", backend)
	}
	o := backend[0]
	if o.Prioridad != domain.PrioridadNormal || !strings.Contains(o.Motivo, "algo está mal") || !strings.Contains(o.Motivo, "backend") {
		t.Fatalf("oferta de backend: %+v", o)
	}
	if o.Senal != "Entorno caído desde las 10:42." || o.Detalle.Nombre != "env_status" || o.Detalle.Via != domain.UsoHerramienta {
		t.Fatalf("señal y detalle: %+v", o)
	}
	if l := o.Linea(); !strings.Contains(l, "Entorno caído desde las 10:42.") || !strings.Contains(l, "herramienta env_status") || strings.Contains(l, "\n") {
		t.Fatalf("línea: %q", l)
	}

	docs := Elegir(Situacion{Archivos: []string{"README.md", "docs/guia.md"}, Hechos: entornoCaido()})
	if len(docs) != 0 {
		t.Fatalf("una sesión de documentación no recibe el entorno: %+v", docs)
	}
	mixta := Elegir(Situacion{Archivos: []string{"docs/guia.md", "cmd/app/main.go"}, Hechos: entornoCaido()})
	if len(mixta) != 1 {
		t.Fatalf("si toca también backend, sí: %+v", mixta)
	}
}

// Regla del plan: un mensaje con «prueba», «levanta» o «no conecta» sube la
// prioridad del entorno.
func TestMensajeConPruebaLevantaONoConectaSubeLaPrioridadDelEntorno(t *testing.T) {
	archivos := []string{"internal/api/pagos.go"}
	sin := Elegir(Situacion{Mensaje: "refactoriza esto", Archivos: archivos, Hechos: entornoCaido()})
	if len(sin) != 1 || sin[0].Prioridad != domain.PrioridadNormal {
		t.Fatalf("sin pedido: %+v", sin)
	}
	for _, msg := range []string{"prueba el cobro", "levanta el entorno", "no conecta a la base"} {
		con := Elegir(Situacion{Mensaje: msg, Archivos: archivos, Hechos: entornoCaido()})
		if len(con) != 1 || con[0].Prioridad != domain.PrioridadAlta || !strings.Contains(con[0].Motivo, "la persona lo pidió") {
			t.Fatalf("%q debe subir a alta: %+v", msg, con)
		}
	}
	// Sube un nivel, no salta a alta sin más: con solo un cambio (info) pasa a normal.
	cambio := map[Bloque]Hecho{BloqueEntorno: {Cambio: true, Senal: "El entorno volvió a estar listo."}}
	if o := Elegir(Situacion{Archivos: archivos, Hechos: cambio}); len(o) != 1 || o[0].Prioridad != domain.PrioridadInfo {
		t.Fatalf("un cambio solo es info: %+v", o)
	}
	if o := Elegir(Situacion{Mensaje: "prueba", Archivos: archivos, Hechos: cambio}); len(o) != 1 || o[0].Prioridad != domain.PrioridadNormal {
		t.Fatalf("un cambio pedido sube a normal: %+v", o)
	}
}

func TestLoQueLaPersonaPideSeOfreceAunqueNoHayaNovedadNiImporteALaActividad(t *testing.T) {
	// Sesión de documentación sin nada roto: pide probar -> se ofrece, con señal genérica.
	o := Elegir(Situacion{Mensaje: "prueba la guía", Archivos: []string{"docs/guia.md"}})
	if len(o) != 1 || o[0].Bloque != BloqueEntorno || o[0].Prioridad != domain.PrioridadNormal || o[0].Senal != "Entorno: sin novedades." {
		t.Fatalf("%+v", o)
	}
	// Y el entorno caído en una sesión de docs que lo pide sube a alta.
	o = Elegir(Situacion{Mensaje: "levanta el entorno", Archivos: []string{"docs/guia.md"}, Hechos: entornoCaido()})
	if len(o) != 1 || o[0].Prioridad != domain.PrioridadAlta {
		t.Fatalf("%+v", o)
	}
}

func TestNoSeOfreceUnBloqueSinNadaQueDecirNiPedido(t *testing.T) {
	if o := Elegir(Situacion{Archivos: []string{"internal/api/pagos.go"}}); len(o) != 0 {
		t.Fatalf("sin hechos no hay ofertas: %+v", o)
	}
	sano := map[Bloque]Hecho{BloqueEntorno: {Senal: "todo bien"}, BloqueMemoria: {}}
	if o := Elegir(Situacion{Mensaje: "refactoriza", Archivos: []string{"a.go"}, Hechos: sano}); len(o) != 0 {
		t.Fatalf("un entorno sano no se menciona: %+v", o)
	}
}

func TestSinArchivosElEntornoSoloImportaSiEstaMal(t *testing.T) {
	if o := Elegir(Situacion{Hechos: entornoCaido()}); len(o) != 1 {
		t.Fatalf("al empezar, un entorno caído se dice: %+v", o)
	}
	cambio := map[Bloque]Hecho{BloqueEntorno: {Cambio: true, Senal: "x"}}
	if o := Elegir(Situacion{Hechos: cambio}); len(o) != 0 {
		t.Fatalf("al empezar, un cambio sin problema no se dice: %+v", o)
	}
	if o := Elegir(Situacion{Archivos: []string{"assets/logo.png"}, Hechos: entornoCaido()}); len(o) != 0 {
		t.Fatalf("tocar solo imágenes no hace importar al entorno: %+v", o)
	}
}

func TestLosDemasBloquesNoDependenDeLaActividad(t *testing.T) {
	hechos := map[Bloque]Hecho{
		BloqueTerminales: {Mal: true, Senal: "En la terminal sh-1 falló make test."},
		BloqueRelevo:     {Cambio: true, Senal: "Hay un relevo de la sesión anterior."},
		BloqueMemoria:    {Cambio: true, Senal: "Hay una decisión nueva en el hilo."},
		BloqueEntorno:    {Mal: true, Senal: "Entorno caído."},
	}
	o := Elegir(Situacion{Archivos: []string{"docs/guia.md"}, Hechos: hechos})
	got := bloques(o)
	want := []Bloque{BloqueTerminales, BloqueRelevo, BloqueMemoria} // el entorno no, es documentación
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("ofertas: %v", got)
	}
	for _, x := range o {
		if x.Detalle.Nombre == "" || x.Senal == "" {
			t.Fatalf("toda oferta trae señal y detalle: %+v", x)
		}
	}
	if d := DetalleDe(BloqueRelevo); d.Via != domain.UsoArchivo || !strings.HasPrefix(d.String(), "archivo ") {
		t.Fatalf("el relevo se pide por archivo: %+v", d)
	}
}

func TestLasOfertasVanDeMasAMenosPrioritaria(t *testing.T) {
	hechos := map[Bloque]Hecho{
		BloqueEntorno:    {Cambio: true, Senal: "el entorno volvió"}, // info
		BloqueTerminales: {Mal: true, Senal: "falló un comando"},     // normal
		BloqueMemoria:    {Cambio: true, Senal: "decisión nueva"},    // normal
		BloqueRelevo:     {Cambio: true, Senal: "relevo disponible"}, // normal
	}
	o := Elegir(Situacion{Mensaje: "levanta el entorno", Archivos: []string{"a.go"}, Hechos: hechos})
	// El entorno pedido sube de info a normal; todos quedan en normal y manda el orden de los bloques.
	if len(o) != 4 || o[0].Bloque != BloqueEntorno || o[0].Prioridad != domain.PrioridadNormal {
		t.Fatalf("%+v", o)
	}
	o = Elegir(Situacion{Mensaje: "no conecta", Archivos: []string{"a.go"}, Hechos: map[Bloque]Hecho{
		BloqueTerminales: {Mal: true, Senal: "falló un comando"},
		BloqueEntorno:    {Mal: true, Senal: "caído"},
	}})
	if len(o) != 2 || o[0].Bloque != BloqueEntorno || o[0].Prioridad != domain.PrioridadAlta || o[1].Prioridad != domain.PrioridadNormal {
		t.Fatalf("lo pedido va primero: %+v", o)
	}
}

func TestLaSenalEsUnaLineaAcotada(t *testing.T) {
	larga := "Entorno caído:\n" + strings.Repeat("palabra ", 80)
	o := Elegir(Situacion{Archivos: []string{"a.go"}, Hechos: map[Bloque]Hecho{BloqueEntorno: {Mal: true, Senal: larga}}})
	if len(o) != 1 || strings.Contains(o[0].Senal, "\n") || len([]rune(o[0].Senal)) > maxSenal || !strings.HasSuffix(o[0].Senal, "…") {
		t.Fatalf("señal: %q", o[0].Senal)
	}
	if o[0].Tokens() <= 0 || o[0].Tokens() > 60 {
		t.Fatalf("tokens: %d", o[0].Tokens())
	}
}

// Una señal con varias cosas (el entorno: caído, tests, errores) lleva hasta tres
// líneas, cada una acotada, y el detalle va en una línea aparte.
func TestLaSenalPuedeTenerHastaTresLineas(t *testing.T) {
	larga := "[10:00] " + strings.Repeat("palabra ", 80)
	o := Elegir(Situacion{Hechos: map[Bloque]Hecho{BloqueEntorno: {Mal: true, Lineas: []string{"[10:00] uno.", " ", larga, "[10:02] tres.", "[10:03] cuatro."}}}})
	if len(o) != 1 {
		t.Fatalf("ofertas: %+v", o)
	}
	ls := strings.Split(o[0].Senal, "\n")
	if len(ls) != maxLineasSenal || ls[0] != "[10:00] uno." || ls[2] != "[10:02] tres." || len([]rune(ls[1])) > maxSenal {
		t.Fatalf("señal: %q", o[0].Senal)
	}
	if want := o[0].Senal + "\nDetalle: herramienta env_status."; o[0].Linea() != want {
		t.Fatalf("el detalle va en su línea: %q", o[0].Linea())
	}
	// Una sola línea dada como Lineas también lleva el detalle aparte.
	if o := Elegir(Situacion{Hechos: map[Bloque]Hecho{BloqueEntorno: {Mal: true, Lineas: []string{"[10:00] uno."}}}}); !o[0].Lineas || o[0].Linea() != "[10:00] uno.\nDetalle: herramienta env_status." {
		t.Fatalf("%+v", o)
	}
	// Lineas manda sobre Senal; sin líneas útiles vale Senal; la de una línea no cambia.
	if o := Elegir(Situacion{Hechos: map[Bloque]Hecho{BloqueEntorno: {Mal: true, Senal: "una", Lineas: []string{"  "}}}}); o[0].Senal != "una" || o[0].Lineas || o[0].Linea() != "una Detalle: herramienta env_status." {
		t.Fatalf("%+v", o)
	}
}
