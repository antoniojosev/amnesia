package memoria

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Lo que la memoria le da al cierre de una sesión: la conversación resumida a
// un presupuesto, los hilos abiertos del repo y los temas del workspace. Y
// donde el cierre anota cómo le fue.

// Reparto de los turnos del resumen: se mandan completos los primeros (el
// encargo) y los últimos (cómo terminó); lo del medio, solo lo que pidió la persona.
const (
	turnosCabeza   = 3
	turnosCola     = 5
	partePrincipio = 70 // % del presupuesto para los turnos completos, si hay medio
	parteMedioMin  = 60 // caracteres mínimos por línea del medio antes de omitir turnos
	parteMedioMax  = 240
)

// ResumenTurnos arma, para el cierre, el texto de la conversación de una
// sesión dentro de presupuesto bytes. Vacío si la sesión no tiene turnos.
func (s *Servicio) ResumenTurnos(ctx context.Context, workspace, sesion string, presupuesto int) (string, error) {
	texto, _, err := s.TurnosParaCierre(ctx, workspace, sesion, presupuesto)
	return texto, err
}

// TurnosParaCierre es ResumenTurnos y además devuelve el número del último
// turno que el resumen cubre (0 si no hay turnos): con él, el cierre anota
// hasta dónde llegó (MarcarCierreCubre).
func (s *Servicio) TurnosParaCierre(ctx context.Context, workspace, sesion string, presupuesto int) (texto string, ultimo int, err error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return "", 0, err
	}
	ts, err := mem.Turnos(ctx, sesion)
	if err != nil {
		return "", 0, err
	}
	if len(ts) > 0 {
		ultimo = ts[len(ts)-1].N
	}
	return ResumirTurnos(ts, presupuesto), ultimo, nil
}

// ResumirTurnos da forma de texto a la conversación sin pasarse de presupuesto
// bytes. Si todo cabe, la devuelve entera. Si no, deja completos los primeros y
// los últimos turnos (cada campo recortado a su parte) y comprime el medio a
// una línea por mensaje de la persona; si ni así caben, omite turnos del medio
// repartidos parejo y lo avisa. Nunca supera el presupuesto.
func ResumirTurnos(ts []domain.Turno, presupuesto int) string {
	if len(ts) == 0 || presupuesto <= 0 {
		return ""
	}
	completo := func(t domain.Turno, tope int) string { return textoTurno(t, tope) }

	// 1. Todo entero, si cabe.
	var todo strings.Builder
	for _, t := range ts {
		todo.WriteString(completo(t, 0))
	}
	if todo.Len() <= presupuesto {
		return strings.TrimRight(todo.String(), "\n")
	}

	// 2. Cabeza y cola completas, medio comprimido.
	cabeza, cola := turnosCabeza, turnosCola
	if len(ts) <= cabeza+cola {
		cabeza, cola = len(ts), 0
	}
	medio := ts[cabeza : len(ts)-cola]
	enteros := cabeza + cola
	presEnteros := presupuesto
	if len(medio) > 0 {
		presEnteros = presupuesto * partePrincipio / 100
	}
	tope := presEnteros / enteros
	var b strings.Builder
	for _, t := range ts[:cabeza] {
		b.WriteString(completo(t, tope))
	}
	if len(medio) > 0 {
		b.WriteString(lineasMedio(medio, presupuesto-presEnteros))
	}
	for _, t := range ts[len(ts)-cola:] {
		b.WriteString(completo(t, tope))
	}
	return recortar(b.String(), presupuesto-len("…"))
}

// textoTurno da forma a un turno. Con tope > 0 recorta el mensaje de la
// persona y la respuesta para que el bloque no lo supere (60 % y 40 %).
func textoTurno(t domain.Turno, tope int) string {
	prompt, resp := t.Prompt, t.Respuesta
	if tope > 0 {
		const cabecera = 40 // «## Turno N», rótulos y saltos
		util := max(tope-cabecera, 40)
		prompt = recortar(prompt, util*60/100)
		resp = recortar(resp, util*40/100)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## Turno %d\nPersona: %s\n", t.N, prompt)
	if resp != "" {
		fmt.Fprintf(&b, "Agente: %s\n", resp)
	}
	if len(t.Archivos) > 0 {
		fmt.Fprintf(&b, "Archivos: %s\n", strings.Join(t.Archivos, ", "))
	}
	return b.String() + "\n"
}

// lineasMedio comprime turnos a «N. mensaje de la persona» en presupuesto bytes.
func lineasMedio(ts []domain.Turno, presupuesto int) string {
	const cabecera = "## Turnos intermedios (solo lo que pidió la persona)\n"
	if presupuesto <= len(cabecera)+parteMedioMin {
		return ""
	}
	disponible := presupuesto - len(cabecera) - 60 // reserva para el aviso de omitidos
	paso := 1
	// Cuántas líneas caben con el mínimo por línea; si son menos que los turnos, se omiten.
	cabenMax := max(disponible/(parteMedioMin+6), 1)
	if len(ts) > cabenMax {
		paso = (len(ts) + cabenMax - 1) / cabenMax
	}
	elegidos := make([]domain.Turno, 0, len(ts)/paso+1)
	for i := 0; i < len(ts); i += paso {
		elegidos = append(elegidos, ts[i])
	}
	porLinea := min(max(disponible/len(elegidos)-6, parteMedioMin), parteMedioMax)
	var b strings.Builder
	b.WriteString(cabecera)
	for _, t := range elegidos {
		b.WriteString(strconv.Itoa(t.N) + ". " + enUnaLinea(recortar(enUnaLinea(t.Prompt), porLinea)) + "\n")
	}
	if omitidos := len(ts) - len(elegidos); omitidos > 0 {
		fmt.Fprintf(&b, "(… %d turnos más omitidos por espacio)\n", omitidos)
	}
	b.WriteString("\n")
	return b.String()
}

func enUnaLinea(s string) string { return strings.Join(strings.Fields(s), " ") }

// HilosAbiertos devuelve los hilos abiertos del workspace que aplican al repo:
// los que lo declaran entre sus repos y los que no limitan a ninguno. Con repo
// vacío, todos los abiertos.
func (s *Servicio) HilosAbiertos(ctx context.Context, workspace, repo string) ([]domain.Hilo, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return nil, err
	}
	hs, err := mem.ListarHilos(ctx, workspace, domain.HiloAbierto)
	if err != nil {
		return nil, err
	}
	if repo == "" {
		return hs, nil
	}
	out := hs[:0:0]
	for _, h := range hs {
		if h.AplicaARepo(repo) {
			out = append(out, h)
		}
	}
	return out, nil
}

// TemasDelWorkspace devuelve los temas dados de alta del workspace, por clave.
func (s *Servicio) TemasDelWorkspace(ctx context.Context, workspace string) ([]memstore.Tema, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return nil, err
	}
	return mem.Temas(ctx, workspace)
}

// ClaveCierreCubre es la clave de meta donde el cierre anota el último turno
// que su resumen cubrió.
func ClaveCierreCubre(sesion string) string { return "cierre_cubre:" + sesion }

// MarcarCierreCubre anota que el cierre de la sesión resumió hasta el turno
// ultimo. ParaCerrar lo compara con el último turno de la sesión.
func (s *Servicio) MarcarCierreCubre(ctx context.Context, workspace, sesion string, ultimo int) error {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return err
	}
	return mem.PonerMeta(ctx, ClaveCierreCubre(sesion), strconv.Itoa(ultimo))
}

// ParaCerrar dice si la sesión espera un cierre al terminar: existe en la
// memoria y tiene turnos, y o bien aún no tiene cierre, o bien ya tuvo uno
// (hecho) que no cubre sus últimos turnos porque siguió conversando después de
// un cierre a mitad de camino. Un cierre pendiente o fallido no se vuelve a
// pedir (decisión deferida: un fallido que se reencolara solo se repetiría en
// cada aviso de fin de sesión mientras el modelo siga fallando, y uno pendiente
// lee todos los turnos cuando corre). Un
// cierre hecho sin la anotación de hasta dónde llegó (de antes de llevarla) se
// da por completo. Es lo que decide si una sesión que terminó sin tocar código
// merece cierre.
func (s *Servicio) ParaCerrar(ctx context.Context, workspace, sesion string) (bool, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return false, err
	}
	se, err := mem.Sesion(ctx, sesion)
	if errors.Is(err, memstore.ErrNoEncontrado) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if se.Cierre != domain.CierreNinguno && se.Cierre != domain.CierreHecho {
		return false, nil
	}
	ultimo, hay, err := mem.UltimoTurno(ctx, sesion)
	if err != nil || !hay {
		return false, err
	}
	if se.Cierre == domain.CierreNinguno {
		return true, nil
	}
	v, ok, err := mem.Meta(ctx, ClaveCierreCubre(sesion))
	if err != nil || !ok {
		return false, err
	}
	cubre, err := strconv.Atoi(v)
	if err != nil {
		return false, nil
	}
	return ultimo.N > cubre, nil
}

// FijarCierre anota el estado del cierre de la sesión y su resumen (vacío =
// deja el que había). Una sesión que la memoria no conoce no es un error: no
// hay dónde anotarlo.
func (s *Servicio) FijarCierre(ctx context.Context, workspace, sesion string, estado domain.EstadoCierre, resumen string) error {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return err
	}
	if err := mem.FijarCierre(ctx, sesion, estado, resumen); err != nil && !errors.Is(err, memstore.ErrNoEncontrado) {
		return err
	}
	return nil
}

// ClaveHiloSugerido es la clave de meta donde el cierre deja el hilo que
// sugiere para una sesión sin hilo.
func ClaveHiloSugerido(sesion string) string { return "hilo_sugerido:" + sesion }

// SugerirHilo guarda el hilo que el cierre propone para la sesión; la persona
// lo confirma (o no) después. No asigna nada.
func (s *Servicio) SugerirHilo(ctx context.Context, workspace, sesion, hilo string) error {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return err
	}
	return mem.PonerMeta(ctx, ClaveHiloSugerido(sesion), hilo)
}
