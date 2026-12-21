package pm

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/antoniojosev/pm/client"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

var (
	_ contratos.Descubrir  = (*Descubrir)(nil)
	_ contratos.Observador = (*Descubrir)(nil)
)

// Descubrir es contratos.Descubrir con la atribución de pm: parte de lo que ve
// el descubrimiento propio y le añade, de /api/v1/ps, el dueño y la unidad de
// cada proceso que pm conoce. Además incorpora lo que pm atribuye a la tarjeta
// (por dueño, por cwd en su worktree o por puerto reservado) y el descubrimiento
// propio no vio, por ejemplo un proceso de otro usuario.
//
// pm solo suma: si no responde, o es anterior a 0.2.1 y no tiene /ps, devuelve
// lo propio tal cual y lo dice en los avisos.
type Descubrir struct {
	// Cliente habla con el daemon de pm. Obligatorio.
	Cliente *client.Client
	// Propio es el descubrimiento propio. Nil = solo lo que pm atribuye.
	Propio contratos.Descubrir
}

// Miembros implementa contratos.Descubrir.
func (d *Descubrir) Miembros(ctx context.Context, b contratos.Busqueda) ([]domain.Miembro, error) {
	o, err := d.Observar(ctx, b)
	return o.Miembros, err
}

// Observar es Miembros más lo que no se pudo observar.
func (d *Descubrir) Observar(ctx context.Context, b contratos.Busqueda) (contratos.Observacion, error) {
	var base contratos.Observacion
	if d.Propio != nil {
		if o, ok := d.Propio.(contratos.Observador); ok {
			r, err := o.Observar(ctx, b)
			base = r
			if err != nil {
				return base, err
			}
		} else {
			ms, err := d.Propio.Miembros(ctx, b)
			base.Miembros = ms
			if err != nil {
				return base, err
			}
		}
	}
	if d.Cliente == nil {
		return base, nil
	}
	rows, err := d.Cliente.PS(ctx)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return base, cerr
		}
		if esNoExiste(err) {
			base.Avisos = append(base.Avisos, sinRutaEnPM("el listado de procesos")+" (sin atribución de pm)")
		} else {
			base.Avisos = append(base.Avisos, "No se pudo consultar a pm: "+frase(err))
		}
		return base, nil
	}
	base.Miembros = atribuir(base.Miembros, rows, b)
	domain.OrdenarMiembros(base.Miembros)
	return base, nil
}

// frase resume un error de pm para la persona sin la URL completa.
func frase(err error) string {
	if EsTransporte(err) {
		return "no responde"
	}
	return err.Error()
}

// atribuir enriquece los miembros con el dueño y la unidad de pm y añade los
// que pm atribuye a la tarjeta y no estaban.
func atribuir(ms []domain.Miembro, rows []client.Row, b contratos.Busqueda) []domain.Miembro {
	vistas := make([]bool, len(rows))
	for i := range ms {
		m := &ms[i]
		for j, r := range rows {
			if !coincide(*m, r) {
				continue
			}
			vistas[j] = true
			if m.Dueño == "" {
				m.Dueño = r.Owner
			}
			if m.Unidad == "" && r.Name != "?" && r.Name != "" {
				m.Unidad = r.Name
			}
		}
	}
	owner := ""
	if b.Dueño != "" {
		owner = DueñoPM(b.Dueño)
	}
	for j, r := range rows {
		if vistas[j] || !vive(r) || r.PID != 0 && slices.Contains(b.Excluir, r.PID) {
			continue
		}
		origen := origenPM(r, b, owner)
		if origen == "" {
			continue
		}
		ms = append(ms, miembroDe(r, origen))
	}
	return ms
}

// vive dice si la fila es algo corriendo: un proyecto o run «up», o un listener
// sin dueño en pm («unclaimed»). Los «down» y «failed» ya no están.
func vive(r client.Row) bool { return r.Status == "up" || r.Status == "unclaimed" }

// coincide dice si la fila de pm es el miembro: mismo PID, o el puerto de la
// fila es uno de los que el miembro escucha (el PID que pm da de un run es el de
// su proceso principal, que puede no ser el que escucha). Por puerto solo
// empareja una fila viva: pm lista los proyectos «down» con su puerto preferido
// y los runs «failed» con el de su spec, y un proceso que escuche ahí no es suyo.
func coincide(m domain.Miembro, r client.Row) bool {
	if m.PID != 0 && m.PID == r.PID {
		return true
	}
	return vive(r) && r.Port > 0 && slices.Contains(m.Puertos, r.Port)
}

// origenPM dice por qué la fila es de la tarjeta ("" = no lo es).
func origenPM(r client.Row, b contratos.Busqueda, owner string) string {
	switch {
	case owner != "" && strings.EqualFold(r.Owner, owner):
		return domain.OrigenDueno
	case r.Cwd != "" && dentroDeAlguna(r.Cwd, b.Worktrees):
		return domain.OrigenWorktree
	case r.Port > 0 && slices.Contains(b.Puertos, r.Port):
		return domain.OrigenPuerto
	}
	return ""
}

func dentroDeAlguna(dir string, carpetas []string) bool {
	dir = filepath.Clean(dir)
	for _, c := range carpetas {
		c = filepath.Clean(c)
		if dir == c || strings.HasPrefix(dir, c+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func miembroDe(r client.Row, origen string) domain.Miembro {
	m := domain.Miembro{
		Tipo:    domain.MiembroProceso,
		PID:     r.PID,
		Nombre:  nombreFila(r),
		Comando: r.Cmd,
		Cwd:     r.Cwd,
		Origen:  origen,
		Dueño:   r.Owner,
	}
	if r.Docker {
		m.Tipo = domain.MiembroContenedor
	}
	if r.Port > 0 {
		m.Puertos = []int{r.Port}
	}
	if r.Name != "?" && r.Name != "" {
		m.Unidad = r.Name
	}
	return m
}

func nombreFila(r client.Row) string {
	if r.Name != "" && r.Name != "?" {
		return r.Name
	}
	if f := strings.Fields(r.Cmd); len(f) > 0 {
		return filepath.Base(f[0])
	}
	return ""
}
