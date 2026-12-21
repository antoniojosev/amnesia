package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/datos"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/entorno/snapshots"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// SnapshotsEntorno son las copias de datos del entorno de una tarjeta (E2.4):
// guardar el estado de una carpeta, un archivo o un volumen de Docker del
// entorno, y volver a él las veces que haga falta. Resuelve la tarjeta a su
// entorno (worktree, proyecto de Compose, estado) y delega en entorno/snapshots,
// donde están las reglas de qué se puede copiar y los topes.
//
// Las copias viven dentro de la carpeta de estado del entorno
// (<estado>/<workspace>/<slug>/snapshots): amnesia las creó, y destruir el
// entorno las borra con el resto de lo que guardó de él.
//
// Seguridad: la raíz, el proyecto y la carpeta salen siempre de los datos del
// daemon, nunca de la petición; de la petición solo vienen una ruta relativa al
// worktree o el nombre de un volumen, que el gestor valida (la ruta contra el
// worktree, el volumen contra los del proyecto del entorno en Docker).
type SnapshotsEntorno struct {
	// Trabajo da tarjetas, workspaces, la raíz de archivos y el estado vivo.
	Trabajo *Trabajo
	// Entornos da la carpeta de estado y el cerrojo del ciclo de vida: volver a
	// una copia no corre a la vez que un up, un down o un destroy del entorno.
	Entornos *Entornos
	// Snapshots guarda y devuelve las copias. Obligatorio.
	Snapshots *snapshots.Gestor
	// Datos, si está, aporta las bases SQLite conocidas (como fuentes) y las
	// bases en otro servidor (como datos externos, no disponibles).
	Datos *DatosEntorno
	// Dir es la carpeta de estado de los entornos (vacía: la de Entornos).
	Dir string
}

// EstadoSnapshots es lo que se ve de las copias de un entorno.
type EstadoSnapshots struct {
	Snapshots []domain.Snapshot `json:"snapshots"`
	Uso       snapshots.Uso     `json:"uso"`
	// Docker dice si los volúmenes se pueden copiar en este host.
	Docker snapshots.EstadoDocker `json:"docker"`
	// Fuentes es lo que se puede copiar, y lo que no con su motivo.
	Fuentes []snapshots.Fuente `json:"fuentes"`
	// EnMarcha: el entorno tiene algo corriendo ahora.
	EnMarcha bool `json:"en_marcha"`
}

func (s *SnapshotsEntorno) dir() string {
	if s.Dir != "" {
		return s.Dir
	}
	if s.Entornos != nil {
		return s.Entornos.Dir
	}
	return ""
}

// dirDe es el almacén de copias del entorno de una tarjeta.
func (s *SnapshotsEntorno) dirDe(ws workspace.Workspace, slug string) (string, error) {
	base := s.dir()
	if base == "" {
		return "", fmt.Errorf("%w: sin carpeta de estado de entornos", ErrEntornosNoDisponibles)
	}
	return filepath.Join(base, carpetaSegura(ws.Nombre), slug, "snapshots"), nil
}

// raiz es el worktree de la tarjeta donde corre su entorno: el del repo del
// entorno si lo hay; si no, el que dan las superficies de archivos. Sin
// worktree devuelve una raíz vacía (los volúmenes se pueden copiar igual).
func (s *SnapshotsEntorno) raiz(tablero string, tj domain.Tarjeta, ws workspace.Workspace) archivos.Raiz {
	if tj.Entorno.Repo != "" {
		for _, r := range tj.Repos {
			if r.Repo != tj.Entorno.Repo {
				continue
			}
			if wt, ok := strings.CutPrefix(r.Worktree, ws.Host+":"); ok && esDir(wt) {
				return archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree}
			}
		}
	}
	r, err := NuevoArchivos(s.Trabajo).Raiz(tablero, tj.ID)
	if err != nil {
		return archivos.Raiz{}
	}
	return r
}

// entorno arma el Entorno que entiende el gestor. Con completo=false solo lleva
// el almacén de copias (lo único que necesitan ver y borrar una copia): no
// mira procesos, worktree ni conexiones.
func (s *SnapshotsEntorno) entorno(ctx context.Context, tablero, tarjeta string, completo bool) (snapshots.Entorno, error) {
	if s.Snapshots == nil {
		return snapshots.Entorno{}, ErrEntornosNoDisponibles
	}
	tj, err := s.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return snapshots.Entorno{}, err
	}
	ws, ok := s.Trabajo.Workspace(tablero)
	if !ok {
		return snapshots.Entorno{}, fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	slug := strings.ToLower(tj.ID)
	if !puertosentorno.SlugValido(slug) {
		return snapshots.Entorno{}, fmt.Errorf("%w: el id %q no sirve de nombre de entorno", ErrEntornoPeticion, tj.ID)
	}
	dir, err := s.dirDe(ws, slug)
	if err != nil {
		return snapshots.Entorno{}, err
	}
	if !completo {
		return snapshots.Entorno{Dir: dir}, nil
	}
	en, err := s.Trabajo.EntornoTarjeta(ctx, tablero, tj.ID)
	if err != nil {
		return snapshots.Entorno{}, err
	}
	e := snapshots.Entorno{Dir: dir, Raiz: s.raiz(tablero, tj, ws)}
	switch en.Estado {
	case domain.EntornoObservado, domain.EntornoArrancando, domain.EntornoListo, domain.EntornoCaido:
		e.EnMarcha = true
	}
	if en.Tipo == "compose" {
		e.Proyecto = nivel.NombreProyecto(ws.Nombre, slug)
	}
	if s.Datos != nil && s.Datos.Datos != nil {
		if st, err := s.Datos.Estado(tablero, tj.ID); err == nil {
			e.Archivos, e.Externas = fuentesDeConexiones(st.Conexiones, e.Proyecto != "")
		}
	}
	return e, nil
}

// fuentesDeConexiones saca de las conexiones del explorador de datos lo que
// importa a las copias: los archivos SQLite del worktree (se pueden copiar) y las
// bases que están fuera del entorno (no se pueden, y se dice por qué). Con
// compose, el servidor de base de datos local vive en un volumen del proyecto,
// que ya sale de Docker; sin compose, un servidor local es externo.
func fuentesDeConexiones(conexiones []datos.Info, conCompose bool) (archivosSQLite []string, externas []snapshots.Externa) {
	for _, c := range conexiones {
		switch {
		case c.Driver == datos.DriverSQLite && !c.Remoto && c.Destino != "":
			archivosSQLite = append(archivosSQLite, c.Destino)
		case c.Remoto:
			externas = append(externas, snapshots.Externa{Nombre: c.Nombre,
				Motivo: fmt.Sprintf("la base «%s» (%s) está en otro equipo (%s): amnesia solo copia datos del entorno, no bases de otro servidor", c.Nombre, c.Driver, c.Destino)})
		case c.Driver != datos.DriverSQLite && !conCompose:
			externas = append(externas, snapshots.Externa{Nombre: c.Nombre,
				Motivo: fmt.Sprintf("la base «%s» (%s) es de un servidor que no está en un volumen de este entorno: amnesia no copia sus datos", c.Nombre, c.Driver)})
		}
	}
	return archivosSQLite, externas
}

// conexionesAfectadas son las conexiones SQLite que apuntan a lo que una
// restauración reemplazó: el archivo mismo o cualquier archivo de su carpeta.
func conexionesAfectadas(conexiones []datos.Info, sn domain.Snapshot) []datos.Info {
	var out []datos.Info
	for _, c := range conexiones {
		if c.Driver != datos.DriverSQLite || c.Remoto || c.Destino == "" {
			continue
		}
		if c.Destino == sn.Fuente || (sn.Tipo == domain.SnapshotCarpeta && strings.HasPrefix(c.Destino, sn.Fuente+"/")) {
			out = append(out, c)
		}
	}
	return out
}

// soltarBases cierra los archivos de las conexiones SQLite del explorador de
// datos que apuntan a lo que se va a restaurar, antes de tocarlo: con el archivo
// abierto (el explorador lo abre de solo lectura y no puede hacer checkpoint de
// un -wal) quedaría un -wal rancio que se volvería a aplicar sobre la copia.
// Devuelve las conexiones que hay que reabrir después.
func (s *SnapshotsEntorno) soltarBases(tablero, tarjeta string, sn domain.Snapshot) []datos.Info {
	if s.Datos == nil || s.Datos.Datos == nil || sn.Tipo == domain.SnapshotVolumen {
		return nil
	}
	st, err := s.Datos.Estado(tablero, tarjeta)
	if err != nil {
		return nil
	}
	afectadas := conexionesAfectadas(st.Conexiones, sn)
	for _, c := range afectadas {
		s.Datos.Soltar(tablero, tarjeta, c.Nombre)
	}
	return afectadas
}

// reabrirBases vuelve a abrir las conexiones que soltarBases cerró: el archivo
// se reemplazó por otro y las del pool seguirían leyendo el anterior. Devuelve
// un aviso por cada una que no se pudo reabrir.
func (s *SnapshotsEntorno) reabrirBases(ctx context.Context, tablero, tarjeta string, afectadas []datos.Info) []string {
	var avisos []string
	for _, c := range afectadas {
		if _, err := s.Datos.Registrar(ctx, tablero, tarjeta, c.Nombre, PeticionConexion{Driver: datos.DriverSQLite, Ruta: c.Destino}); err != nil {
			avisos = append(avisos, fmt.Sprintf("no se pudo reabrir la conexión «%s» del explorador de datos: vuelve a registrarla", c.Nombre))
		}
	}
	return avisos
}

// Estado devuelve las copias del entorno, lo que se puede copiar y el uso del tope.
func (s *SnapshotsEntorno) Estado(ctx context.Context, tablero, tarjeta string) (EstadoSnapshots, error) {
	e, err := s.entorno(ctx, tablero, tarjeta, true)
	if err != nil {
		return EstadoSnapshots{}, err
	}
	ss, err := s.Snapshots.Listar(e)
	if err != nil {
		return EstadoSnapshots{}, err
	}
	uso, err := s.Snapshots.Uso(e)
	if err != nil {
		return EstadoSnapshots{}, err
	}
	f, err := s.Snapshots.Fuentes(ctx, e)
	if err != nil {
		return EstadoSnapshots{}, err
	}
	if ss == nil {
		ss = []domain.Snapshot{}
	}
	return EstadoSnapshots{Snapshots: ss, Uso: uso, Docker: f.Docker, Fuentes: f.Lista, EnMarcha: e.EnMarcha}, nil
}

// bloquear toma el cerrojo del ciclo de vida del entorno de la tarjeta: una
// copia (guardar, volver o borrar) no corre a la vez que un up, un down o un
// destroy. Sin ese cerrojo, un destroy que borra la carpeta de estado mientras
// se guarda dejaría una copia huérfana. Devuelve la tarjeta que se resolvió.
func (s *SnapshotsEntorno) bloquear(tablero, tarjeta string) (domain.Tarjeta, func(), error) {
	if s.Snapshots == nil {
		return domain.Tarjeta{}, nil, ErrEntornosNoDisponibles
	}
	tj, err := s.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return domain.Tarjeta{}, nil, err
	}
	if s.Entornos == nil {
		return tj, func() {}, nil
	}
	return tj, s.Entornos.bloquear(claveEntorno(tablero, tj.ID)), nil
}

// Guardar saca una copia de la fuente pedida. Corre con el cerrojo del ciclo de
// vida del entorno.
func (s *SnapshotsEntorno) Guardar(ctx context.Context, tablero, tarjeta string, p snapshots.Pedido) (domain.Snapshot, error) {
	tj, suelta, err := s.bloquear(tablero, tarjeta)
	if err != nil {
		return domain.Snapshot{}, err
	}
	defer suelta()
	e, err := s.entorno(ctx, tablero, tj.ID, true)
	if err != nil {
		return domain.Snapshot{}, err
	}
	return s.Snapshots.Guardar(ctx, e, p)
}

// Copia devuelve los metadatos de una copia.
func (s *SnapshotsEntorno) Copia(ctx context.Context, tablero, tarjeta, id string) (domain.Snapshot, error) {
	e, err := s.entorno(ctx, tablero, tarjeta, false)
	if err != nil {
		return domain.Snapshot{}, err
	}
	return s.Snapshots.Detalle(e, id)
}

// Restaurar devuelve la fuente al estado de la copia. Corre con el cerrojo del
// ciclo de vida del entorno: un up no arranca contenedores mientras se
// restaura un volumen. Las conexiones SQLite del explorador de datos que
// apuntan a lo restaurado se cierran antes y se reabren después (también si
// restaurar falla: la persona no pierde su conexión).
func (s *SnapshotsEntorno) Restaurar(ctx context.Context, tablero, tarjeta, id string) (snapshots.Restauracion, error) {
	tj, suelta, err := s.bloquear(tablero, tarjeta)
	if err != nil {
		return snapshots.Restauracion{}, err
	}
	defer suelta()
	e, err := s.entorno(ctx, tablero, tj.ID, true)
	if err != nil {
		return snapshots.Restauracion{}, err
	}
	sn, err := s.Snapshots.Detalle(e, id)
	if err != nil {
		return snapshots.Restauracion{}, err
	}
	afectadas := s.soltarBases(tablero, tj.ID, sn)
	res, err := s.Snapshots.Restaurar(ctx, e, id)
	// Reabrir no depende de que el cliente siga ahí: Registrar tiene su plazo.
	avisos := s.reabrirBases(context.WithoutCancel(ctx), tablero, tj.ID, afectadas)
	if err != nil {
		return snapshots.Restauracion{}, err
	}
	res.Avisos = append(res.Avisos, avisos...)
	return res, nil
}

// Borrar elimina una copia (lo pide la persona). Corre con el cerrojo del ciclo
// de vida del entorno.
func (s *SnapshotsEntorno) Borrar(ctx context.Context, tablero, tarjeta, id string) error {
	tj, suelta, err := s.bloquear(tablero, tarjeta)
	if err != nil {
		return err
	}
	defer suelta()
	e, err := s.entorno(ctx, tablero, tj.ID, false)
	if err != nil {
		return err
	}
	return s.Snapshots.Borrar(e, id)
}

// Olvidar suelta lo que el gestor guardaba en memoria del entorno de una
// tarjeta (al destruirlo, que borró sus copias con el resto de su estado).
func (s *SnapshotsEntorno) Olvidar(tablero, tarjeta string) {
	if s.Snapshots == nil {
		return
	}
	ws, ok := s.Trabajo.Workspace(tablero)
	if !ok {
		return
	}
	if dir, err := s.dirDe(ws, strings.ToLower(tarjeta)); err == nil {
		s.Snapshots.Olvidar(dir)
	}
}
