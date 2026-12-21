package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/workspace"
)

func pedidoRemoto(terminal, destino string) ContextoRemoto {
	return pedidoRemotoCon("ssh", terminal, destino)
}

func pedidoRemotoCon(programa, terminal, destino string) ContextoRemoto {
	return ContextoRemoto{Terminal: terminal, Workspace: "acme", Programa: programa, Destino: destino, Detalle: "dar contexto a " + destino}
}

func TestContextoRemotoNoAutorizaSinDecisionDeLaPersona(t *testing.T) {
	m := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	if m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa-server")) {
		t.Fatal("autorizó sin que nadie lo aprobara")
	}
	est := m.p.Estado(FiltroPermisos{})
	if len(est.Pendientes) != 1 || est.Pendientes[0].Tipo != TipoContexto || est.Pendientes[0].Destino != "qa-server" || est.Pendientes[0].Workspace != "acme" {
		t.Fatalf("pendientes: %+v", est.Pendientes)
	}
	// Mismo pedido: no se duplica.
	m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa-server"))
	if n := len(m.p.Estado(FiltroPermisos{}).Pendientes); n != 1 {
		t.Fatalf("pedidos duplicados: %d", n)
	}
	// Otra terminal al mismo host: pedido aparte (aprobar es por terminal).
	m.p.AutorizarContextoRemoto(pedidoRemoto("t2", "qa-server"))
	if n := len(m.p.Estado(FiltroPermisos{}).Pendientes); n != 2 {
		t.Fatalf("pedidos: %d", n)
	}
	// Sin terminal o sin destino no hay nada que confirmar.
	if m.p.AutorizarContextoRemoto(ContextoRemoto{Terminal: "t1"}) || m.p.AutorizarContextoRemoto(ContextoRemoto{Destino: "x"}) ||
		m.p.AutorizarContextoRemoto(ContextoRemoto{Terminal: "t1", Destino: "x"}) {
		t.Fatal("autorizó un pedido incompleto")
	}
	var nilP *Permisos
	if nilP.AutorizarContextoRemoto(pedidoRemoto("t1", "x")) {
		t.Fatal("un daemon sin permisos nunca autoriza")
	}
}

func TestContextoRemotoAprobarValeUnaVezYSoloEnEsaTerminal(t *testing.T) {
	m := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa"))
	id := m.p.Estado(FiltroPermisos{}).Pendientes[0].ID
	if _, err := m.p.Decidir(id, DecisionAprobar); err != nil {
		t.Fatal(err)
	}
	if m.p.AutorizarContextoRemoto(pedidoRemoto("t2", "qa")) {
		t.Fatal("el aprobar de una terminal valió para otra")
	}
	if !m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa")) {
		t.Fatal("no valió el aprobar")
	}
	if m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa")) {
		t.Fatal("el aprobar valió dos veces")
	}
	if _, err := m.p.Decidir(id, DecisionAprobar); err != ErrPermisoNoExiste {
		t.Fatalf("decidir dos veces: %v", err)
	}
}

func TestContextoRemotoConcesionVence(t *testing.T) {
	m := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	ahora := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	m.p.Reloj = func() time.Time { return ahora }
	m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa"))
	_, _ = m.p.Decidir(m.p.Estado(FiltroPermisos{}).Pendientes[0].ID, DecisionAprobar)
	ahora = ahora.Add(VigenciaConcesion + time.Second)
	if m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa")) {
		t.Fatal("un aprobar vencido autorizó")
	}
}

func TestContextoRemotoRechazarNoInsisteYLuegoVuelve(t *testing.T) {
	m := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	ahora := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	m.p.Reloj = func() time.Time { return ahora }
	m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa"))
	_, _ = m.p.Decidir(m.p.Estado(FiltroPermisos{}).Pendientes[0].ID, DecisionRechazar)
	if m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa")) || len(m.p.Estado(FiltroPermisos{}).Pendientes) != 0 {
		t.Fatal("tras rechazar no se debía volver a pedir")
	}
	ahora = ahora.Add(EnfriamientoRechazo + time.Second)
	m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa"))
	if len(m.p.Estado(FiltroPermisos{}).Pendientes) != 1 {
		t.Fatal("pasado el enfriamiento debía volver a pedir")
	}
}

func TestContextoRemotoElPedidoCaducaYAlCerrarLaTerminalSeOlvida(t *testing.T) {
	m := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	antes := vigenciaPedido
	vigenciaPedido = 30 * time.Millisecond
	defer func() { vigenciaPedido = antes }()
	m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa"))
	for limite := time.Now().Add(2 * time.Second); len(m.p.Estado(FiltroPermisos{}).Pendientes) > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(limite) {
			t.Fatal("el pedido no caducó")
		}
	}
	vigenciaPedido = antes
	// Cerrar la terminal retira su pedido y su aprobación.
	m.p.AutorizarContextoRemoto(pedidoRemoto("t2", "qa"))
	_, _ = m.p.Decidir(m.p.Estado(FiltroPermisos{}).Pendientes[0].ID, DecisionAprobar)
	m.p.AutorizarContextoRemoto(pedidoRemoto("t3", "qa"))
	m.p.BajaTerminal("t2")
	m.p.BajaTerminal("t3")
	if len(m.p.Estado(FiltroPermisos{}).Pendientes) != 0 {
		t.Fatal("quedó un pedido de una terminal cerrada")
	}
	if m.p.AutorizarContextoRemoto(pedidoRemoto("t2", "qa")) {
		t.Fatal("quedó una aprobación de una terminal cerrada")
	}
}

// «Siempre» deja una regla por host que no depende de la terminal, se guarda en disco,
// se recupera al arrancar y se quita desde la lista de reglas.
func TestContextoRemotoSiempreSeGuardaYSeQuita(t *testing.T) {
	m := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	archivo := filepath.Join(t.TempDir(), "sub", "contexto-hosts.json")
	if err := m.p.UsarArchivoHosts(archivo); err != nil {
		t.Fatal(err)
	}
	m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa-server"))
	regla, err := m.p.Decidir(m.p.Estado(FiltroPermisos{}).Pendientes[0].ID, DecisionSiempre)
	if err != nil || !regla {
		t.Fatalf("regla=%v err=%v", regla, err)
	}
	reglas := m.p.Estado(FiltroPermisos{}).Reglas
	if len(reglas) != 1 || reglas[0].Tipo != TipoContexto || reglas[0].Destino != "qa-server" || !strings.Contains(reglas[0].Herramienta, "qa-server") {
		t.Fatalf("reglas: %+v", reglas)
	}
	// Vale para cualquier terminal, y cerrar la que la dio no la quita.
	m.p.BajaTerminal("t1")
	if !m.p.AutorizarContextoRemoto(pedidoRemoto("otra", "qa-server")) {
		t.Fatal("el «siempre» no valió para otra terminal")
	}
	b, err := os.ReadFile(archivo)
	if err != nil || !strings.Contains(string(b), `"ssh:qa-server"`) {
		t.Fatalf("archivo: %q %v", b, err)
	}
	if st, _ := os.Stat(archivo); st.Mode().Perm() != 0o600 {
		t.Fatalf("permisos del archivo: %v", st.Mode().Perm())
	}
	// Un daemon nuevo lo recupera.
	m2 := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	if err := m2.p.UsarArchivoHosts(archivo); err != nil {
		t.Fatal(err)
	}
	if !m2.p.AutorizarContextoRemoto(pedidoRemoto("x", "qa-server")) {
		t.Fatal("no se recuperó el host autorizado")
	}
	// Quitar la regla lo olvida también en disco.
	if err := m2.p.QuitarRegla(m2.p.Estado(FiltroPermisos{}).Reglas[0].ID); err != nil {
		t.Fatal(err)
	}
	if m2.p.AutorizarContextoRemoto(pedidoRemoto("x", "qa-server")) {
		t.Fatal("la regla quitada siguió valiendo")
	}
	m3 := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	if err := m3.p.UsarArchivoHosts(archivo); err != nil {
		t.Fatal(err)
	}
	if len(m3.p.Estado(FiltroPermisos{}).Reglas) != 0 {
		t.Fatal("el host quitado volvió del disco")
	}
}

func TestContextoRemotoArchivoIlegibleNoSePisa(t *testing.T) {
	m := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	archivo := filepath.Join(t.TempDir(), "hosts.json")
	if err := os.WriteFile(archivo, []byte("esto no es json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.p.UsarArchivoHosts(archivo); err == nil {
		t.Fatal("un archivo ilegible debía dar error")
	}
	m.p.AutorizarContextoRemoto(pedidoRemoto("t1", "qa"))
	_, _ = m.p.Decidir(m.p.Estado(FiltroPermisos{}).Pendientes[0].ID, DecisionSiempre)
	if b, _ := os.ReadFile(archivo); string(b) != "esto no es json" {
		t.Fatalf("se pisó el archivo de la persona: %q", b)
	}
	// Sin archivo (daemon sin dónde guardar) el «siempre» vale en memoria.
	if !m.p.AutorizarContextoRemoto(pedidoRemoto("t9", "qa")) {
		t.Fatal("el «siempre» no valió en memoria")
	}
}

// «Siempre» vale para el par programa+destino: el de un contenedor no autoriza al ssh
// con el mismo nombre, y el de un ssh tampoco a un docker (ni al destino de reserva
// «docker» a un «ssh docker»). Tampoco tras reiniciar, con lo guardado en disco.
func TestContextoRemotoSiempreEsPorProgramaYDestino(t *testing.T) {
	m := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	archivo := filepath.Join(t.TempDir(), "hosts.json")
	if err := m.p.UsarArchivoHosts(archivo); err != nil {
		t.Fatal(err)
	}
	m.p.AutorizarContextoRemoto(pedidoRemotoCon("docker", "t1", "web-1"))
	if _, err := m.p.Decidir(m.p.Estado(FiltroPermisos{}).Pendientes[0].ID, DecisionSiempre); err != nil {
		t.Fatal(err)
	}
	if !m.p.AutorizarContextoRemoto(pedidoRemotoCon("docker", "t2", "web-1")) {
		t.Fatal("el «siempre» no valió para el mismo programa y destino")
	}
	if m.p.AutorizarContextoRemoto(pedidoRemotoCon("ssh", "t2", "web-1")) {
		t.Fatal("el «siempre» de docker web-1 autorizó a ssh web-1")
	}
	if n := len(m.p.Estado(FiltroPermisos{}).Pendientes); n != 1 {
		t.Fatalf("ssh web-1 debía pedir su propia confirmación, pendientes: %d", n)
	}
	// Reinicio: se recupera el par, no el nombre suelto.
	m2 := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	if err := m2.p.UsarArchivoHosts(archivo); err != nil {
		t.Fatal(err)
	}
	if !m2.p.AutorizarContextoRemoto(pedidoRemotoCon("docker", "x", "web-1")) || m2.p.AutorizarContextoRemoto(pedidoRemotoCon("ssh", "x", "web-1")) {
		t.Fatal("tras reiniciar el «siempre» no quedó por programa y destino")
	}
	// Una entrada guardada sin programa no autoriza nada.
	if err := os.WriteFile(archivo, []byte(`{"version":1,"hosts":["web-1","docker:"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m3 := nuevoMundoPermisos(t, time.Minute, workspace.Workspace{Nombre: "acme"})
	if err := m3.p.UsarArchivoHosts(archivo); err != nil {
		t.Fatal(err)
	}
	if m3.p.AutorizarContextoRemoto(pedidoRemotoCon("docker", "x", "web-1")) || m3.p.AutorizarContextoRemoto(pedidoRemotoCon("ssh", "x", "web-1")) {
		t.Fatal("una entrada sin programa autorizó")
	}
}
