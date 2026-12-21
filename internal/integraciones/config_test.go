package integraciones

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDividir(t *testing.T) {
	casos := []struct {
		in     string
		quiero []string
	}{
		{"", nil},
		{"  ", nil},
		{"./mi-errores.sh", []string{"./mi-errores.sh"}},
		{"doppler secrets download --no-file --format env", []string{"doppler", "secrets", "download", "--no-file", "--format", "env"}},
		{`sh -c 'op read "x y" | tr -d "\n"'`, []string{"sh", "-c", `op read "x y" | tr -d "\n"`}},
		{`a "b c" 'd e' f\ g`, []string{"a", "b c", "d e", "f g"}},
		{`a "" b`, []string{"a", "", "b"}},
		{`"con \"comillas\" y \\"`, []string{`con "comillas" y \`}},
		{"a\tb\n c", []string{"a", "b", "c"}},
	}
	for _, c := range casos {
		got, err := Dividir(c.in)
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if len(got) != len(c.quiero) || (len(got) > 0 && !reflect.DeepEqual(got, c.quiero)) {
			t.Errorf("%q: %q, quiero %q", c.in, got, c.quiero)
		}
	}
	for _, mal := range []string{`a "b`, `a 'b`, `a\`} {
		_, err := Dividir(mal)
		if err == nil {
			t.Errorf("%q: esperaba error", mal)
		} else if strings.Contains(err.Error(), "b") && strings.Contains(err.Error(), mal) {
			t.Errorf("el error no debe citar el comando: %v", err)
		}
	}
}

func TestYamlConfig(t *testing.T) {
	const y = `
integrations:
  processes: pm
  errors: { command: ./mi-errores.sh }
  secrets:
    load:
      command: doppler secrets download --no-file --format env
      timeout_s: 60
    share: { provider: kip }
    fetch:
      command: ["kip", "pull", "--json"]
`
	var d struct {
		Integraciones Config `yaml:"integrations"`
	}
	if err := yaml.Unmarshal([]byte(y), &d); err != nil {
		t.Fatal(err)
	}
	c := d.Integraciones
	if err := c.Validar(); err != nil {
		t.Fatal(err)
	}
	if c.Procesos != "pm" || !reflect.DeepEqual([]string(c.Errores.Comando), []string{"./mi-errores.sh"}) {
		t.Fatalf("%+v", c)
	}
	if len(c.Secretos.Cargar.Comando) != 6 || c.Secretos.Cargar.TimeoutS != 60 {
		t.Fatalf("cargar: %+v", c.Secretos.Cargar)
	}
	if c.Secretos.Compartir.Proveedor != "kip" || c.Secretos.Compartir.Tipo() != "preset" {
		t.Fatalf("compartir: %+v", c.Secretos.Compartir)
	}
	if !reflect.DeepEqual([]string(c.Secretos.Traer.Comando), []string{"kip", "pull", "--json"}) {
		t.Fatalf("traer: %+v", c.Secretos.Traer)
	}

	// ida y vuelta: escribirla y releerla da lo mismo
	b, err := yaml.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var otra Config
	if err := yaml.Unmarshal(b, &otra); err != nil || !reflect.DeepEqual(c, otra) {
		t.Fatalf("ida y vuelta: %v\n%s", err, b)
	}
}

func TestYamlComandoInvalido(t *testing.T) {
	var c Config
	if err := yaml.Unmarshal([]byte("errors: { command: { a: b } }"), &c); err == nil {
		t.Fatal("un mapa no es un comando")
	}
	if err := yaml.Unmarshal([]byte(`errors: { command: "a 'b" }`), &c); err == nil {
		t.Fatal("comillas sin cerrar")
	}
}

// «comando: ""» (o solo espacios) falla igual que «comando: []»: no se deja un
// origen vacío que parezca configurado.
func TestYamlComandoTextoVacioFalla(t *testing.T) {
	for _, y := range []string{`errors: { command: "" }`, `errors: { command: "   " }`, "errors:\n  command: ''\n"} {
		var c Config
		if err := yaml.Unmarshal([]byte(y), &c); err == nil {
			t.Errorf("%q: un texto sin argumentos no es un comando", y)
		}
	}
	// ausente o nulo no es lo mismo que vacío: sigue siendo «sin comando».
	for _, y := range []string{`errors: { provider: trapline }`, `errors: { command: }`, `errors: { command: null }`} {
		var c Config
		if err := yaml.Unmarshal([]byte(y), &c); err != nil {
			t.Errorf("%q: %v", y, err)
		}
	}
}

// timeout_s solo vale con comando: sin él no hay nada a lo que acotarle el
// tiempo, y el origen no debe contar como configurado ni sustituir el del daemon.
func TestTimeoutSinComandoNoValida(t *testing.T) {
	var ws Config
	y := "secrets:\n  load: { timeout_s: 60 }\n"
	if err := yaml.Unmarshal([]byte(y), &ws); err != nil {
		t.Fatal(err)
	}
	err := ws.Validar()
	if err == nil || !strings.Contains(err.Error(), "integrations.secrets.load.timeout_s") || !strings.Contains(err.Error(), "solo vale con command") {
		t.Fatalf("debe nombrar el campo y decir que solo vale con comando: %v", err)
	}
	for nombre, c := range map[string]Config{
		"errores":    {Errores: Origen{TimeoutS: 5}},
		"con preset": {Errores: Origen{Proveedor: "trapline", TimeoutS: 5}},
		"con ruta":   {Errores: Origen{Proveedor: "trapline", Ruta: "/usr/bin/trapline", TimeoutS: 5}},
	} {
		if c.Validar() == nil {
			t.Errorf("%s: un preset no usa timeout_s, debe rechazarse", nombre)
		}
	}
	if err := (Config{Errores: Origen{Comando: Comando{"x"}, TimeoutS: 5}}).Validar(); err != nil {
		t.Errorf("con comando sí vale: %v", err)
	}
}

func TestValidar(t *testing.T) {
	ok := []Config{
		{},
		{Procesos: "auto"},
		{Procesos: "propio"},
		{Errores: Origen{Proveedor: "trapline"}},
		{Errores: Origen{Comando: Comando{"x"}, TimeoutS: 3600}},
		{Secretos: Secretos{Compartir: Origen{Proveedor: "kip"}, Traer: Origen{Proveedor: "kip"}, Cargar: Origen{Comando: Comando{"x"}}}},
	}
	for i, c := range ok {
		if err := c.Validar(); err != nil {
			t.Errorf("caso %d: %v", i, err)
		}
	}
	mal := map[string]Config{
		"integraciones.procesos":               {Procesos: "caddy"},
		"integraciones.errores":                {Errores: Origen{Proveedor: "kip"}},
		"excluyentes":                          {Errores: Origen{Proveedor: "trapline", Comando: Comando{"x"}}},
		"integraciones.secretos.cargar":        {Secretos: Secretos{Cargar: Origen{Proveedor: "kip"}}},
		"integraciones.secretos.compartir":     {Secretos: Secretos{Compartir: Origen{Proveedor: "doppler"}}},
		"vacío":                                {Errores: Origen{Comando: Comando{}}},
		"programa en blanco":                   {Errores: Origen{Comando: Comando{"  "}}},
		"integraciones.errores.timeout_s":      {Errores: Origen{Comando: Comando{"x"}, TimeoutS: -1}},
		"integraciones.secretos.traer.timeout": {Secretos: Secretos{Traer: Origen{Comando: Comando{"x"}, TimeoutS: 3601}}},
	}
	for nombre, c := range mal {
		if err := c.Validar(); err == nil {
			t.Errorf("%s: esperaba error", nombre)
		}
	}
	// los errores nombran el campo
	err := Config{Errores: Origen{Proveedor: "kip"}}.Validar()
	if err == nil || !strings.Contains(err.Error(), "integrations.errors") {
		t.Fatalf("el error debe nombrar el campo: %v", err)
	}
}

func TestValidarNoCitaElComando(t *testing.T) {
	c := Config{Errores: Origen{Proveedor: "trapline", Comando: Comando{"x", "--token=SUPERSECRETO"}}}
	err := c.Validar()
	if err == nil || strings.Contains(err.Error(), "SUPERSECRETO") {
		t.Fatalf("%v", err)
	}
}

func TestCombinar(t *testing.T) {
	daemon := Config{
		Procesos: "propio",
		Errores:  Origen{Proveedor: "trapline"},
		Secretos: Secretos{Cargar: Origen{Comando: Comando{"doppler"}}, Compartir: Origen{Proveedor: "kip"}},
	}
	ws := Config{
		Errores:  Origen{Comando: Comando{"./mio.sh"}},
		Secretos: Secretos{Cargar: Origen{Comando: Comando{"op", "inject"}}},
	}
	r := Combinar(daemon, ws)
	if r.Procesos != "propio" {
		t.Errorf("procesos: el workspace no lo fija, queda el del daemon: %q", r.Procesos)
	}
	if r.Errores.Proveedor != "" || r.Errores.Comando[0] != "./mio.sh" {
		t.Errorf("el origen se sustituye entero, sin mezclar proveedor y comando: %+v", r.Errores)
	}
	if r.Secretos.Cargar.Comando[0] != "op" || r.Secretos.Compartir.Proveedor != "kip" {
		t.Errorf("secretos: %+v", r.Secretos)
	}
	if r2 := Combinar(daemon, Config{Procesos: "pm"}); r2.Procesos != "pm" || r2.Errores.Proveedor != "trapline" {
		t.Errorf("%+v", r2)
	}
	if err := r.Validar(); err != nil {
		t.Errorf("lo combinado de dos configuraciones válidas es válido: %v", err)
	}
	// no muta la base
	if daemon.Errores.Proveedor != "trapline" || daemon.Secretos.Cargar.Comando[0] != "doppler" {
		t.Errorf("Combinar mutó la base: %+v", daemon)
	}
}

func TestProcesosPedidoPorDefectoEsAuto(t *testing.T) {
	if (Config{}).ProcesosPedido() != "auto" || (Config{Procesos: "pm"}).ProcesosPedido() != "pm" {
		t.Fatal("procesos por defecto")
	}
}

// El resumen de la API nunca lleva el texto del comando: puede traer credenciales.
func TestResumenNoExponeElComando(t *testing.T) {
	c := Config{
		Errores:  Origen{Comando: Comando{"/opt/bin/mi-errores", "--token=SUPERSECRETO"}, TimeoutS: 9},
		Secretos: Secretos{Cargar: Origen{Comando: Comando{"doppler", "--token", "dp.st.SUPERSECRETO"}}, Compartir: Origen{Proveedor: "kip"}},
	}
	b, err := json.Marshal(c.Resumen())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "SUPERSECRETO") || strings.Contains(string(b), "--token") || strings.Contains(string(b), "/opt/bin") {
		t.Fatalf("el resumen filtra el comando: %s", b)
	}
	r := c.Resumen()
	if r.Errores.Programa != "mi-errores" || r.Errores.Tipo != "comando" || r.Errores.TimeoutS != 9 {
		t.Errorf("errores: %+v", r.Errores)
	}
	if r.Secretos["cargar"].Programa != "doppler" || r.Secretos["compartir"].Tipo != "preset" || r.Secretos["traer"].Tipo != "propio" {
		t.Errorf("secretos: %+v", r.Secretos)
	}
	if r.Procesos != "auto" {
		t.Errorf("procesos: %q", r.Procesos)
	}
}

// ruta: es la del binario de un preset de primera mano (trapline fuera del PATH).
func TestRutaDeUnPreset(t *testing.T) {
	var d struct {
		Integraciones Config `yaml:"integrations"`
	}
	if err := yaml.Unmarshal([]byte("integrations:\n  errors: { provider: trapline, path: /opt/trapline/bin/trapline }\n"), &d); err != nil {
		t.Fatal(err)
	}
	o := d.Integraciones.Errores
	if o.Proveedor != "trapline" || o.Ruta != "/opt/trapline/bin/trapline" || o.Vacio() || o.Tipo() != "preset" {
		t.Fatalf("%+v", o)
	}
	if err := d.Integraciones.Validar(); err != nil {
		t.Fatal(err)
	}
	if (Origen{Ruta: "/x"}).Vacio() {
		t.Error("una ruta sola no es un origen vacío")
	}

	for nombre, c := range map[string]Config{
		"ruta sin proveedor":   {Errores: Origen{Ruta: "/opt/trapline"}},
		"ruta con comando":     {Errores: Origen{Comando: Comando{"x"}, Ruta: "/opt/trapline"}},
		"ruta con byte nulo":   {Errores: Origen{Proveedor: "trapline", Ruta: "/opt/\x00x"}},
		"ruta en blanco":       {Errores: Origen{Proveedor: "trapline", Ruta: "  "}},
		"ruta relativa":        {Errores: Origen{Proveedor: "trapline", Ruta: "bin/trapline"}},
		"ruta relativa con ./": {Errores: Origen{Proveedor: "trapline", Ruta: "./trapline"}},
		"ruta de otro preset":  {Errores: Origen{Proveedor: "kip", Ruta: "/x"}},
		"ruta sin proveedor 2": {Secretos: Secretos{Compartir: Origen{Ruta: "/x"}}},
	} {
		if err := c.Validar(); err == nil {
			t.Errorf("%s: esperaba error", nombre)
		}
	}

	// Combinar la sustituye entera con el origen; el resumen solo da el nombre del programa.
	r := Combinar(d.Integraciones, Config{Errores: Origen{Proveedor: "trapline"}})
	if r.Errores.Ruta != "" {
		t.Errorf("el origen se sustituye entero, ruta incluida: %+v", r.Errores)
	}
	b, _ := json.Marshal(d.Integraciones.Resumen())
	if strings.Contains(string(b), "/opt/trapline") || d.Integraciones.Resumen().Errores.Programa != "trapline" {
		t.Errorf("el resumen no debe dar la ruta: %s", b)
	}
}

func TestYamlConfigCorreo(t *testing.T) {
	var d struct {
		Integraciones Config `yaml:"integrations"`
	}
	const y = `
integrations:
  mail:
    enabled: true
    image: axllent/mailpit:v1.31
`
	if err := yaml.Unmarshal([]byte(y), &d); err != nil {
		t.Fatal(err)
	}
	c := d.Integraciones
	if !c.ArrancaCorreoConElEntorno() || c.Correo.Imagen != "axllent/mailpit:v1.31" {
		t.Fatalf("correo: %+v", c.Correo)
	}
	if err := c.Validar(); err != nil {
		t.Fatal(err)
	}
	// Sin configurar no arranca: levanta un contenedor, así que es opt-in.
	if (Config{}).ArrancaCorreoConElEntorno() {
		t.Fatal("sin configuración el atrapa-correos no arranca solo")
	}
	// Una sección vacía no deja rastro al volver a escribir el archivo.
	b, err := yaml.Marshal(Config{})
	if err != nil || strings.Contains(string(b), "mail") {
		t.Fatalf("la sección vacía se omite: %q %v", b, err)
	}
}

func TestValidarCorreoImagen(t *testing.T) {
	for _, ok := range []string{"", "axllent/mailpit", "registro.local:5000/eq/mailpit:v1"} {
		if err := (Config{Correo: Correo{Imagen: ok}}).Validar(); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, mal := range []string{"--privileged", "a b", "a;rm -rf /", "$(x)"} {
		err := (Config{Correo: Correo{Imagen: mal}}).Validar()
		if err == nil || !strings.Contains(err.Error(), "integrations.mail.image") {
			t.Errorf("%q: esperaba un error que nombre el campo: %v", mal, err)
		} else if strings.Contains(err.Error(), mal) {
			t.Errorf("el error no cita el valor: %v", err)
		}
	}
}

func TestCombinarCorreo(t *testing.T) {
	si, no := true, false
	base := Config{Correo: Correo{Activo: &si, Imagen: "axllent/mailpit:v1"}}
	// Sin nada del workspace manda el daemon.
	if c := Combinar(base, Config{}); !c.ArrancaCorreoConElEntorno() || c.Correo.Imagen != "axllent/mailpit:v1" {
		t.Fatalf("daemon: %+v", c.Correo)
	}
	// El workspace puede apagarlo aunque el daemon lo encienda, y fijar otra imagen.
	c := Combinar(base, Config{Correo: Correo{Activo: &no, Imagen: "mia/mailpit:2"}})
	if c.ArrancaCorreoConElEntorno() || c.Correo.Imagen != "mia/mailpit:2" {
		t.Fatalf("workspace: %+v", c.Correo)
	}
	// Y encenderlo cuando el daemon no dice nada.
	if c := Combinar(Config{}, Config{Correo: Correo{Activo: &si}}); !c.ArrancaCorreoConElEntorno() {
		t.Fatal("el workspace lo enciende")
	}
	// Combinar no comparte el puntero con las entradas.
	if base.Correo.Activo != &si || !*base.Correo.Activo {
		t.Fatal("la base no cambia")
	}
}

func TestResumenCorreo(t *testing.T) {
	si := true
	r := (Config{Correo: Correo{Activo: &si, Imagen: "axllent/mailpit:v1"}}).Resumen()
	if !r.Correo.Activo || r.Correo.Imagen != "axllent/mailpit:v1" {
		t.Fatalf("resumen: %+v", r.Correo)
	}
	b, _ := json.Marshal((Config{}).Resumen())
	if !strings.Contains(string(b), `"correo":{"activo":false}`) {
		t.Fatalf("json: %s", b)
	}
}
