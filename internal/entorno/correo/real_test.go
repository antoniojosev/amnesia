package correo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
)

// Con Docker y una imagen de Mailpit a mano, el atrapa-correos de verdad: se
// levanta, recibe un correo por SMTP, lo muestra por la API y se quita. No corre
// por defecto (descargaría una imagen): AMNESIA_TEST_MAILPIT_IMAGEN=<imagen>
// (p. ej. axllent/mailpit:v1.31) lo activa.
func TestAtrapaCorreosReal(t *testing.T) {
	imagen := os.Getenv("AMNESIA_TEST_MAILPIT_IMAGEN")
	if imagen == "" {
		t.Skip("AMNESIA_TEST_MAILPIT_IMAGEN no está puesta")
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancelar()
	cli := &docker.CLI{}
	if err := cli.DockerDisponible(ctx); err != nil {
		t.Skip("sin Docker: " + err.Error())
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	o := docker.OrdenCorreo{Nombre: "amnesia-correo-prueba-" + hex.EncodeToString(b[:]), Imagen: imagen, Entorno: "prueba/P-1", Workspace: "prueba"}
	t.Cleanup(func() { _ = cli.QuitarCorreo(context.Background(), o.Nombre) })

	sc, err := cli.LevantarCorreo(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Credencial == "" {
		t.Fatal("el atrapa-correos debe arrancar con autenticación")
	}
	bandeja := Bandeja{Puerto: sc.HTTP, Credencial: sc.Credencial}
	var ultimo error
	for fin := time.Now().Add(20 * time.Second); time.Now().Before(fin); time.Sleep(200 * time.Millisecond) {
		if ultimo = bandeja.Lista(ctx); ultimo == nil {
			break
		}
	}
	if ultimo != nil {
		t.Fatalf("Mailpit no respondió: %v", ultimo)
	}

	// La API y la interfaz web de Mailpit piden la contraseña del daemon: una página
	// que alcanzara el puerto de loopback (DNS rebinding) no lee la bandeja sin ella.
	for _, ruta := range []string{"/api/v1/messages", "/api/v1/info", "/"} {
		res, err := http.Get("http://127.0.0.1:" + strconv.Itoa(sc.HTTP) + ruta)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s sin credencial: %d, quería 401", ruta, res.StatusCode)
		}
	}
	// Readoptarlo (un daemon nuevo) recupera la misma credencial.
	if otro, ok, err := cli.BuscarCorreo(ctx, o.Nombre); err != nil || !ok || otro.Credencial != sc.Credencial {
		t.Fatalf("readoptar: ok=%v err=%v", ok, err)
	}

	// Las variables que recibiría el entorno llevan al SMTP que escucha.
	v := Variables(sc.SMTP)
	dir := net.JoinHostPort(v[VariableHost], v[VariablePuerto])
	if err := smtp.SendMail(dir, nil, "app@example.com", []string{"nadie.real@example.net"},
		[]byte("Subject: Bienvenido a la app\r\nTo: nadie.real@example.net\r\n\r\nhola\r\n")); err != nil {
		t.Fatalf("enviar por SMTP: %v", err)
	}
	r, err := bandeja.Pedir(ctx, Peticion{Metodo: "GET", Ruta: "messages"})
	if err != nil || r.Estado != 200 || !strings.Contains(string(r.Cuerpo), "Bienvenido a la app") || !strings.Contains(string(r.Cuerpo), "nadie.real@example.net") {
		t.Fatalf("el correo debía estar en la bandeja: %+v %v", r, err)
	}
	// Adoptar es lo mismo, no otro contenedor.
	otro, err := cli.LevantarCorreo(ctx, o)
	if err != nil || otro.SMTP != sc.SMTP || otro.HTTP != sc.HTTP {
		t.Fatalf("adoptar: %+v %v", otro, err)
	}
	// Vaciar la bandeja.
	if r, err := bandeja.Pedir(ctx, Peticion{Metodo: "DELETE", Ruta: "messages"}); err != nil || r.Estado != 200 {
		t.Fatalf("vaciar: %+v %v", r, err)
	}
	refs, err := cli.ListarCorreos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	visto := false
	for _, ref := range refs {
		visto = visto || ref.Nombre == o.Nombre && ref.Entorno == "prueba/P-1"
	}
	if !visto {
		t.Fatalf("ListarCorreos no lo ve: %+v", refs)
	}
	if err := cli.QuitarCorreo(ctx, o.Nombre); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := cli.BuscarCorreo(ctx, o.Nombre); err != nil || ok {
		t.Fatalf("tras quitar: ok=%v err=%v", ok, err)
	}
	if _, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(sc.SMTP), time.Second); err == nil {
		t.Fatal("el puerto SMTP sigue abierto tras quitar el contenedor")
	}
}
