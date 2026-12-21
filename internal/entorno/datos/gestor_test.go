package datos

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// reloj es un reloj que se mueve a mano.
type reloj struct {
	mu sync.Mutex
	t  time.Time
}

func (r *reloj) ahora() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.t }
func (r *reloj) avanzar(d time.Duration) {
	r.mu.Lock()
	r.t = r.t.Add(d)
	r.mu.Unlock()
}

const ent = "per/PER-001"

func nuevoGestor(t *testing.T) (*Gestor, *reloj, string) {
	t.Helper()
	rl := &reloj{t: time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)}
	g := &Gestor{Ahora: rl.ahora}
	t.Cleanup(g.Cerrar)
	ruta := baseSQLite(t)
	if _, err := g.Registrar(context.Background(), ent, Spec{Nombre: "app", Driver: DriverSQLite, Ruta: ruta, Destino: "data/app.db"}); err != nil {
		t.Fatal(err)
	}
	return g, rl, ruta
}

func TestRegistrarYEstado(t *testing.T) {
	g, _, _ := nuevoGestor(t)
	st := g.Estado(ent)
	if st.Escritura || len(st.Conexiones) != 1 || st.Conexiones[0].Nombre != "app" || st.Conexiones[0].Destino != "data/app.db" || st.Conexiones[0].Driver != DriverSQLite {
		t.Fatalf("%+v", st)
	}
	if st := g.Estado("otro/entorno"); len(st.Conexiones) != 0 || st.Escritura || st.Conexiones == nil {
		t.Fatalf("un entorno sin nada: lista vacía, no null: %+v", st)
	}
	if _, err := g.Consultar(context.Background(), "otro/entorno", "app", "SELECT 1", OpcionesConsulta{}); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("las conexiones son de su entorno: %v", err)
	}
	if err := g.Quitar(ent, "nada"); !errors.Is(err, ErrNoExiste) {
		t.Fatal(err)
	}
	if err := g.Quitar(ent, "app"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Consultar(context.Background(), ent, "app", "SELECT 1", OpcionesConsulta{}); !errors.Is(err, ErrNoExiste) {
		t.Fatal(err)
	}
}

func TestMaximoDeConexiones(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	ctx := context.Background()
	for i := 1; i < MaxConexiones; i++ {
		if _, err := g.Registrar(ctx, ent, Spec{Nombre: "c" + string(rune('a'+i)), Driver: DriverSQLite, Ruta: ruta}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.Registrar(ctx, ent, Spec{Nombre: "sobra", Driver: DriverSQLite, Ruta: ruta}); !errors.Is(err, ErrMuchas) {
		t.Fatalf("%v", err)
	}
	// Reemplazar una existente sí se puede.
	if _, err := g.Registrar(ctx, ent, Spec{Nombre: "app", Driver: DriverSQLite, Ruta: ruta}); err != nil {
		t.Fatal(err)
	}
}

func TestEscrituraApagadaNoTocaLaBase(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	_, _, err := g.Escribir(context.Background(), ent, "app", `UPDATE usuarios SET nombre = 'x'`, "")
	if !errors.Is(err, ErrEscrituraInactiva) {
		t.Fatalf("%v", err)
	}
	// Ni siquiera da un código con el que probar luego.
	if len(g.pend) != 0 {
		t.Fatal("con la escritura apagada no se emiten códigos")
	}
	if n := contar(t, ruta, "usuarios WHERE nombre = 'x'"); n != 0 {
		t.Fatal("nada cambió")
	}
}

func TestEscribirPideConfirmacionPorSentencia(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	ctx := context.Background()
	if st, err := g.ActivarEscritura(ent, true); err != nil || !st.Escritura || st.EscrituraHasta == nil {
		t.Fatalf("%v %+v", err, st)
	}
	upd := `UPDATE usuarios SET nombre = 'ANA' WHERE id = 1`

	// Sin código: no ejecuta, da uno.
	res, pend, err := g.Escribir(ctx, ent, "app", upd, "")
	if err != nil || res != nil || pend == nil || pend.Confirmacion == "" || pend.Sentencia != upd || pend.Conexion != "app" {
		t.Fatalf("la primera llamada solo pide confirmación: %v %+v %+v", err, res, pend)
	}
	if n := contar(t, ruta, "usuarios WHERE nombre = 'ANA'"); n != 0 {
		t.Fatal("sin confirmar no se escribe")
	}

	// El código es de ESA sentencia: con otra no sirve, y se gasta.
	if _, _, err := g.Escribir(ctx, ent, "app", `UPDATE usuarios SET nombre = 'otra'`, pend.Confirmacion); !errors.Is(err, ErrConfirmacion) {
		t.Fatalf("un código de otra sentencia no vale: %v", err)
	}
	if _, _, err := g.Escribir(ctx, ent, "app", upd, pend.Confirmacion); !errors.Is(err, ErrConfirmacion) {
		t.Fatalf("y el intento fallido lo gastó: %v", err)
	}

	// Con su código, ejecuta una vez.
	_, pend, _ = g.Escribir(ctx, ent, "app", upd, "")
	res, pend2, err := g.Escribir(ctx, ent, "app", upd, pend.Confirmacion)
	if err != nil || pend2 != nil || res == nil || res.FilasAfectadas != 1 {
		t.Fatalf("%v %+v %+v", err, res, pend2)
	}
	if n := contar(t, ruta, "usuarios WHERE nombre = 'ANA'"); n != 1 {
		t.Fatal("la escritura confirmada se aplicó")
	}
	if _, _, err := g.Escribir(ctx, ent, "app", upd, pend.Confirmacion); !errors.Is(err, ErrConfirmacion) {
		t.Fatalf("un código no se usa dos veces: %v", err)
	}
	// Y se ve por la lectura.
	r, err := g.Consultar(ctx, ent, "app", `SELECT nombre FROM usuarios WHERE id = 1`, OpcionesConsulta{})
	if err != nil || r.Filas[0][0] != "ANA" {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestLaConfirmacionEsDeSuConexionYSuEntornoYCaduca(t *testing.T) {
	g, rl, ruta := nuevoGestor(t)
	ctx := context.Background()
	if _, err := g.Registrar(ctx, ent, Spec{Nombre: "otra", Driver: DriverSQLite, Ruta: ruta}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Registrar(ctx, "per/PER-002", Spec{Nombre: "app", Driver: DriverSQLite, Ruta: ruta}); err != nil {
		t.Fatal(err)
	}
	g.ActivarEscritura(ent, true)
	g.ActivarEscritura("per/PER-002", true)
	q := `DELETE FROM pedidos`
	_, pend, _ := g.Escribir(ctx, ent, "app", q, "")
	if _, _, err := g.Escribir(ctx, ent, "otra", q, pend.Confirmacion); !errors.Is(err, ErrConfirmacion) {
		t.Fatalf("de otra conexión no vale: %v", err)
	}
	_, pend, _ = g.Escribir(ctx, ent, "app", q, "")
	if _, _, err := g.Escribir(ctx, "per/PER-002", "app", q, pend.Confirmacion); !errors.Is(err, ErrConfirmacion) {
		t.Fatalf("de otro entorno no vale: %v", err)
	}
	_, pend, _ = g.Escribir(ctx, ent, "app", q, "")
	rl.avanzar(PlazoConfirmacion + time.Second)
	if _, _, err := g.Escribir(ctx, ent, "app", q, pend.Confirmacion); !errors.Is(err, ErrConfirmacion) {
		t.Fatalf("caducado no vale: %v", err)
	}
	if n := contar(t, ruta, "pedidos"); n != 2 {
		t.Fatalf("nada se borró: %d", n)
	}
	// Apagar la escritura anula los códigos que ya había.
	g.ActivarEscritura(ent, true)
	_, pend, _ = g.Escribir(ctx, ent, "app", q, "")
	g.ActivarEscritura(ent, false)
	g.ActivarEscritura(ent, true)
	if _, _, err := g.Escribir(ctx, ent, "app", q, pend.Confirmacion); !errors.Is(err, ErrConfirmacion) {
		t.Fatalf("apagar y volver a encender anula lo pendiente: %v", err)
	}
}

func TestLaEscrituraSeApagaSola(t *testing.T) {
	g, rl, _ := nuevoGestor(t)
	ctx := context.Background()
	g.ActivarEscritura(ent, true)
	_, pend, err := g.Escribir(ctx, ent, "app", `DELETE FROM pedidos`, "")
	if err != nil || pend == nil {
		t.Fatal(err)
	}
	rl.avanzar(PlazoEscrituraPorDefecto + time.Second)
	if g.Estado(ent).Escritura {
		t.Fatal("pasado el plazo la escritura está apagada")
	}
	if _, _, err := g.Escribir(ctx, ent, "app", `DELETE FROM pedidos`, pend.Confirmacion); !errors.Is(err, ErrEscrituraInactiva) {
		t.Fatalf("un código pendiente no sirve con la escritura apagada: %v", err)
	}
	g.PlazoEscritura = time.Minute
	st, _ := g.ActivarEscritura(ent, true)
	if want := rl.ahora().Add(time.Minute); !st.EscrituraHasta.Equal(want) {
		t.Fatalf("el plazo configurado: %v != %v", st.EscrituraHasta, want)
	}
}

func TestUnaConexionDeSoloLecturaNuncaEscribe(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	ctx := context.Background()
	if _, err := g.Registrar(ctx, ent, Spec{Nombre: "ro", Driver: DriverSQLite, Ruta: ruta, SoloLectura: true}); err != nil {
		t.Fatal(err)
	}
	g.ActivarEscritura(ent, true)
	if _, _, err := g.Escribir(ctx, ent, "ro", `DELETE FROM pedidos`, ""); !errors.Is(err, ErrSoloLectura) {
		t.Fatalf("%v", err)
	}
	if !g.Estado(ent).Conexiones[1].SoloLectura {
		t.Fatalf("%+v", g.Estado(ent))
	}
}

func TestUnaEscrituraQueFallaDevuelveElErrorDeLaBaseYNoDejaNada(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	ctx := context.Background()
	g.ActivarEscritura(ent, true)
	q := `INSERT INTO usuarios (id, nombre) VALUES (7, 'ok'); INSERT INTO usuarios (id, nombre) VALUES (7, 'repetido')`
	_, pend, _ := g.Escribir(ctx, ent, "app", q, "")
	_, _, err := g.Escribir(ctx, ent, "app", q, pend.Confirmacion)
	if !errors.Is(err, ErrSQL) || !strings.Contains(strings.ToLower(err.Error()), "unique") {
		t.Fatalf("%v", err)
	}
	if n := contar(t, ruta, "usuarios WHERE id = 7"); n != 0 {
		t.Fatal("la transacción se deshizo entera")
	}
}

func TestEscribirNoAbreAdjuntos(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	ctx := context.Background()
	g.ActivarEscritura(ent, true)
	q := `ATTACH DATABASE '` + ruta + `' AS otra`
	_, pend, _ := g.Escribir(ctx, ent, "app", q, "")
	if _, _, err := g.Escribir(ctx, ent, "app", q, pend.Confirmacion); !errors.Is(err, ErrSQL) {
		t.Fatalf("ni con la escritura activada se adjuntan otras bases: %v", err)
	}
}

// escribirAparte hace lo que haría la app: escribir en la base por su cuenta.
func escribirAparte(t *testing.T, ruta string, sentencias ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", ruta)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range sentencias {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAlrededorDeUnaPeticionMuestraLoQueCambio(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	ctx := context.Background()
	consultas := []string{`SELECT id, nombre FROM usuarios ORDER BY id`}
	ran := false
	r, err := g.Alrededor(ctx, ent, "app", consultas, 0, func(context.Context) error {
		ran = true // «la petición»: la app crea un usuario, borra un pedido y renombra otro
		escribirAparte(t, ruta,
			`INSERT INTO usuarios (id, nombre) VALUES (3, 'cris')`,
			`DELETE FROM pedidos WHERE id = 1`,
			`UPDATE usuarios SET nombre = 'BETO' WHERE id = 2`)
		return nil
	})
	if err != nil || !ran {
		t.Fatalf("%v", err)
	}
	if r.Diferencia.SinCambios || r.ErrPeticion != "" {
		t.Fatalf("%+v", r.Diferencia)
	}
	cambios := map[string]CambioConteo{}
	for _, c := range r.Diferencia.Conteos {
		cambios[c.Tabla] = c
	}
	if len(cambios) != 2 || cambios["usuarios"].Antes != 2 || cambios["usuarios"].Despues != 3 || cambios["usuarios"].Delta != 1 ||
		cambios["pedidos"].Delta != -1 {
		t.Fatalf("conteos: %+v", r.Diferencia.Conteos)
	}
	if len(r.Diferencia.Consultas) != 1 {
		t.Fatalf("%+v", r.Diferencia)
	}
	cc := r.Diferencia.Consultas[0]
	if len(cc.Agregadas) != 2 || len(cc.Quitadas) != 1 || cc.Quitadas[0][1] != "beto" {
		t.Fatalf("una fila modificada sale como quitada y agregada: %+v", cc)
	}
	if r.Antes.ID != "" {
		t.Fatal("las fotos de Alrededor no se guardan")
	}
}

func TestAlrededorSinCambiosYConPeticionQueFalla(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	ctx := context.Background()
	r, err := g.Alrededor(ctx, ent, "app", nil, 0, func(context.Context) error { return nil })
	if err != nil || !r.Diferencia.SinCambios {
		t.Fatalf("%v %+v", err, r.Diferencia)
	}
	r, err = g.Alrededor(ctx, ent, "app", nil, 0, func(context.Context) error {
		escribirAparte(t, ruta, `DELETE FROM pedidos`)
		return errors.New("la app respondió 500")
	})
	if err != nil || r.ErrPeticion != "la app respondió 500" || r.Diferencia.SinCambios {
		t.Fatalf("si la petición falla se mira igual lo que alcanzó a cambiar: %v %+v", err, r)
	}
	if _, err := g.Alrededor(ctx, ent, "app", nil, MaxEspera+1, nil); !errors.Is(err, ErrSentencia) {
		t.Fatal(err)
	}
	if _, err := g.Alrededor(ctx, ent, "nada", nil, 0, nil); !errors.Is(err, ErrNoExiste) {
		t.Fatal(err)
	}
	// La espera deja pasar lo que la app escribe después de responder.
	r, err = g.Alrededor(ctx, ent, "app", nil, 150*time.Millisecond, func(context.Context) error {
		go func() {
			time.Sleep(30 * time.Millisecond)
			escribirAparte(t, ruta, `INSERT INTO usuarios (id, nombre) VALUES (8, 'tarde')`)
		}()
		return nil
	})
	if err != nil || r.Diferencia.SinCambios {
		t.Fatalf("%v %+v", err, r.Diferencia)
	}
}

func TestFotosYComparar(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	ctx := context.Background()
	f, err := g.Foto(ctx, ent, "app", []string{`SELECT count(*) FROM pedidos`, `SELECT * FROM no_existe`})
	if err != nil || f.ID == "" || len(f.Conteos) != 2 || f.Omitidas != 0 {
		t.Fatalf("%v %+v", err, f)
	}
	for _, c := range f.Conteos {
		if c.Tabla == "grandes" {
			t.Fatal("las vistas no se cuentan")
		}
	}
	if f.Consultas[1].Error == "" || f.Consultas[0].Resultado == nil {
		t.Fatalf("una consulta que falla se anota, no tumba la foto: %+v", f.Consultas)
	}
	escribirAparte(t, ruta, `INSERT INTO pedidos VALUES (3, 2, 9)`)
	cmp, err := g.Comparar(ctx, ent, "app", f.ID)
	if err != nil || cmp.Diferencia.SinCambios || len(cmp.Diferencia.Conteos) != 1 || cmp.Diferencia.Conteos[0].Tabla != "pedidos" {
		t.Fatalf("%v %+v", err, cmp.Diferencia)
	}
	if len(cmp.Diferencia.Consultas) != 2 || cmp.Diferencia.Consultas[1].Error == "" {
		t.Fatalf("%+v", cmp.Diferencia.Consultas)
	}
	if got, err := g.Detalle(ent, f.ID); err != nil || got.ID != f.ID {
		t.Fatal(err)
	}
	if _, err := g.Detalle(ent, "nada"); !errors.Is(err, ErrNoExiste) {
		t.Fatal(err)
	}
	if _, err := g.Comparar(ctx, "otro", "app", f.ID); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("las fotos son de su entorno: %v", err)
	}
	if len(g.Fotos(ent)) != 1 {
		t.Fatal("la comparación no guarda su foto")
	}
	for i := 0; i < MaxFotos+3; i++ {
		if _, err := g.Foto(ctx, ent, "app", nil); err != nil {
			t.Fatal(err)
		}
	}
	if fs := g.Fotos(ent); len(fs) != MaxFotos {
		t.Fatalf("se conservan las últimas %d: %d", MaxFotos, len(fs))
	}
	if _, err := g.Foto(ctx, ent, "app", make([]string, MaxConsultasFoto+1)); !errors.Is(err, ErrSentencia) {
		t.Fatal(err)
	}
	if _, err := g.Foto(ctx, ent, "app", []string{""}); !errors.Is(err, ErrSentencia) {
		t.Fatal(err)
	}
}

func TestDiferirFilasRepetidasYTopes(t *testing.T) {
	fila := func(v int64) []any { return []any{v} }
	ant := Foto{Consultas: []ConsultaFoto{{SQL: "q", Resultado: &Resultado{Filas: [][]any{fila(1), fila(1), fila(2)}}}}}
	des := Foto{Consultas: []ConsultaFoto{{SQL: "q", Resultado: &Resultado{Filas: [][]any{fila(1), fila(2), fila(3)}}}}}
	d := Diferir(ant, des)
	if len(d.Consultas) != 1 || len(d.Consultas[0].Quitadas) != 1 || d.Consultas[0].Quitadas[0][0] != int64(1) ||
		len(d.Consultas[0].Agregadas) != 1 || d.Consultas[0].Agregadas[0][0] != int64(3) {
		t.Fatalf("con repetidos, una de las dos filas 1 se fue: %+v", d)
	}
	var muchas [][]any
	for i := 0; i < MaxCambiosPorConsulta+10; i++ {
		muchas = append(muchas, fila(int64(i)))
	}
	d = Diferir(Foto{Consultas: []ConsultaFoto{{SQL: "q", Resultado: &Resultado{}}}},
		Foto{Consultas: []ConsultaFoto{{SQL: "q", Resultado: &Resultado{Filas: muchas, Truncado: true}}}})
	if c := d.Consultas[0]; len(c.Agregadas) != MaxCambiosPorConsulta || c.MasAgregadas != 10 || !c.Aproximada {
		t.Fatalf("%+v", c)
	}
	// Tablas que aparecen y desaparecen; las que no se pudieron contar no inventan un delta.
	d = Diferir(Foto{Conteos: []Conteo{{Tabla: "vieja", Filas: 4}, {Tabla: "rota", Filas: -1}}},
		Foto{Conteos: []Conteo{{Tabla: "nueva", Filas: 2}, {Tabla: "rota", Filas: 3}}})
	if len(d.Conteos) != 2 || !d.Conteos[0].Nueva || d.Conteos[0].Delta != 2 || !d.Conteos[1].Quitada || d.Conteos[1].Delta != -4 {
		t.Fatalf("%+v", d.Conteos)
	}
}

func TestOlvidarYCerrar(t *testing.T) {
	g, _, _ := nuevoGestor(t)
	ctx := context.Background()
	g.ActivarEscritura(ent, true)
	g.Foto(ctx, ent, "app", nil)
	g.Olvidar(ent)
	if st := g.Estado(ent); st.Escritura || len(st.Conexiones) != 0 || len(g.Fotos(ent)) != 0 {
		t.Fatalf("destruir el entorno lo suelta todo: %+v", st)
	}
	g.Olvidar(ent) // sin nada: no pasa nada
	g.Cerrar()
	if _, err := g.Registrar(ctx, ent, Spec{Nombre: "x", Driver: DriverSQLite, Ruta: baseSQLite(t)}); !errors.Is(err, ErrCerrado) {
		t.Fatalf("%v", err)
	}
	if _, err := g.ActivarEscritura(ent, true); !errors.Is(err, ErrCerrado) {
		t.Fatalf("%v", err)
	}
	g.Cerrar()
}

func TestUsoConcurrente(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				// Si la conexión se reemplaza justo entonces, es ErrCerrado; nunca un pool roto.
				if _, err := g.Consultar(ctx, ent, "app", `SELECT * FROM usuarios`, OpcionesConsulta{}); err != nil && !errors.Is(err, ErrCerrado) {
					t.Error(err)
					return
				}
				g.Estado(ent)
				g.Foto(ctx, ent, "app", nil)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 10; j++ {
			g.Registrar(ctx, ent, Spec{Nombre: "app", Driver: DriverSQLite, Ruta: ruta})
		}
	}()
	wg.Wait()
}

func TestReemplazarUnaConexionAnulaSusConfirmaciones(t *testing.T) {
	g, _, rutaA := nuevoGestor(t)
	ctx := context.Background()
	rutaB := baseSQLite(t)
	g.ActivarEscritura(ent, true)
	q := `DELETE FROM pedidos`
	_, pend, err := g.Escribir(ctx, ent, "app", q, "")
	if err != nil || pend == nil {
		t.Fatal(err)
	}
	// El mismo nombre pasa a apuntar a otra base.
	if _, err := g.Registrar(ctx, ent, Spec{Nombre: "app", Driver: DriverSQLite, Ruta: rutaB}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.Escribir(ctx, ent, "app", q, pend.Confirmacion); !errors.Is(err, ErrConfirmacion) {
		t.Fatalf("el código pedido para la base A no ejecuta nada en la B: %v", err)
	}
	if a, b := contar(t, rutaA, "pedidos"), contar(t, rutaB, "pedidos"); a != 2 || b != 2 {
		t.Fatalf("ninguna base se tocó: A=%d B=%d", a, b)
	}
	// Con un código pedido para la nueva sí funciona.
	_, pend, _ = g.Escribir(ctx, ent, "app", q, "")
	if _, _, err := g.Escribir(ctx, ent, "app", q, pend.Confirmacion); err != nil {
		t.Fatal(err)
	}
	if a, b := contar(t, rutaA, "pedidos"), contar(t, rutaB, "pedidos"); a != 2 || b != 0 {
		t.Fatalf("A=%d B=%d", a, b)
	}
}

func TestUnaFotoNoSeCompararContraUnaConexionReemplazada(t *testing.T) {
	g, _, _ := nuevoGestor(t)
	ctx := context.Background()
	f, err := g.Foto(ctx, ent, "app", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Comparar(ctx, ent, "app", f.ID); err != nil {
		t.Fatalf("sin cambiar la conexión se compara: %v", err)
	}
	if _, err := g.Registrar(ctx, ent, Spec{Nombre: "app", Driver: DriverSQLite, Ruta: baseSQLite(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Comparar(ctx, ent, "app", f.ID); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("la foto es de la conexión de antes: %v", err)
	}
	// Quitarla y registrarla otra vez tampoco la resucita.
	g.Quitar(ent, "app")
	g.Registrar(ctx, ent, Spec{Nombre: "app", Driver: DriverSQLite, Ruta: baseSQLite(t)})
	if _, err := g.Comparar(ctx, ent, "app", f.ID); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("%v", err)
	}
	if len(g.Fotos(ent)) != 1 {
		t.Fatal("la foto sigue en la lista")
	}
}

// Con el contexto ya vencido al empezar (el vencido a mitad lo cubre la prueba de abajo).
func TestUnaFotoConElPlazoVencidoNoSeGuarda(t *testing.T) {
	g, _, _ := nuevoGestor(t)
	ctx, cancelar := context.WithCancel(context.Background())
	cancelar()
	if _, err := g.Foto(ctx, ent, "app", []string{"SELECT 1"}); err == nil {
		t.Fatal("con el contexto vencido no hay foto")
	}
	if len(g.Fotos(ent)) != 0 {
		t.Fatal("no se guarda una foto a medias")
	}
}

// vencerEnLaSentencia hace que la sentencia número n (1 = la lista de tablas, luego
// un conteo por tabla, luego las consultas de la foto) tarde hasta que venza el
// plazo de quien pidió. La protección de sesión corre justo antes de cada
// sentencia, y es donde se espera: así el contexto vence a mitad de la foto, ya
// pasada la lista de tablas, sin depender de lo que tarde la base.
func vencerEnLaSentencia(t *testing.T, g *Gestor, n int) {
	t.Helper()
	c, err := g.conexion(ent, "app")
	if err != nil {
		t.Fatal(err)
	}
	copia := *c.d
	llamadas := 0
	original := copia.proteger
	copia.proteger = func(ctx context.Context, conn *sql.Conn, lectura bool) error {
		llamadas++
		if llamadas == n {
			<-ctx.Done()
		}
		return original(ctx, conn, lectura)
	}
	c.d = &copia
}

// El plazo puede vencer a mitad de una foto, no solo antes de empezarla: ni los
// conteos ni las consultas a medias se guardan como si valieran (antes quedaba una
// foto con «se acabó el plazo» dentro de cada resultado y respondía 200).
func TestUnaFotoCuyoPlazoVenceAMitadNoSeGuarda(t *testing.T) {
	casos := []struct {
		nombre    string
		sentencia int // la que se retrasa
		consultas []string
	}{
		{"en el primer conteo", 2, nil},
		{"en el último conteo", 3, nil}, // usuarios y pedidos: la 2 y la 3
		{"en una consulta de la foto", 4, []string{"SELECT 1"}},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			g, _, _ := nuevoGestor(t)
			vencerEnLaSentencia(t, g, c.sentencia)
			ctx, cancelar := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancelar()
			f, err := g.Foto(ctx, ent, "app", c.consultas)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("debía fallar con el plazo vencido, dio %v (conteos %+v, consultas %+v)", err, f.Conteos, f.Consultas)
			}
			if len(g.Fotos(ent)) != 0 {
				t.Fatal("no se guarda una foto a medias")
			}
		})
	}
}

// Soltar cierra los archivos de la conexión pero la deja registrada: no
// responde hasta que se vuelve a registrar con el mismo nombre.
func TestSoltarCierraSinOlvidar(t *testing.T) {
	g, _, ruta := nuevoGestor(t)
	ctx := context.Background()
	g.Soltar(ent, "no-existe") // no es un error
	g.Soltar("otro/entorno", "app")
	g.Soltar(ent, "app")
	if st := g.Estado(ent); len(st.Conexiones) != 1 {
		t.Fatalf("sigue registrada: %+v", st)
	}
	if _, err := g.Consultar(ctx, ent, "app", "SELECT 1", OpcionesConsulta{}); !errors.Is(err, ErrCerrado) {
		t.Fatalf("suelta no responde: %v", err)
	}
	if _, err := g.Registrar(ctx, ent, Spec{Nombre: "app", Driver: DriverSQLite, Ruta: ruta, Destino: "data/app.db"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Consultar(ctx, ent, "app", "SELECT 1", OpcionesConsulta{}); err != nil {
		t.Fatalf("tras reabrir responde: %v", err)
	}
}
