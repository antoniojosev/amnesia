package snapshots

import (
	"archive/tar"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// ---------------------------------------------------------------- guardar

// prefijoPaso es el de las carpetas y archivos de paso de una restauración.
const prefijoPaso = ".amnesia-restaurar-"

// ErrCambio: un archivo cambió mientras se copiaba. La API lo responde con 409.
var ErrCambio = errors.New("un archivo cambió mientras se copiaba; vuelve a intentarlo con la app parada")

// cabeceraSQLite son los 16 primeros bytes de un archivo SQLite.
const cabeceraSQLite = "SQLite format 3\x00"

// sufijoWAL es lo que SQLite añade al nombre de la base para su registro de
// escritura adelantada. El «-shm» (el índice en memoria compartida) no se
// guarda: SQLite lo reconstruye desde el -wal al abrir la base.
const sufijoWAL = "-wal"

// sufijoShm y sufijoJournal son los otros dos archivos que SQLite deja junto a
// la base: el índice en memoria compartida del WAL y el journal de deshacer del
// modo por defecto (rollback journal).
const (
	sufijoShm     = "-shm"
	sufijoJournal = "-journal"
)

// journalCaliente dice si ruta es el «-journal» de una transacción sin cerrar:
// un archivo normal, no vacío y cuyo primer byte no es cero (con
// journal_mode=PERSIST, tras confirmar, SQLite deja el archivo con la cabecera a
// cero para que no cuente; es el mismo criterio que usa SQLite). Con la base
// en ese estado, la copia de la base sola no es coherente: SQLite la deshace al
// abrirla con ese journal.
func journalCaliente(ruta string) bool {
	fi, err := os.Lstat(ruta)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return false
	}
	f, err := os.Open(ruta)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [1]byte
	if _, err := io.ReadFull(f, b[:]); err != nil {
		return false
	}
	return b[0] != 0
}

// ErrJournal: la base tiene un «-journal» caliente (una transacción a medias). No
// es un cambio durante la copia (puede estar ahí desde antes) y parar la app no
// lo arregla: hace falta que SQLite lo deshaga al abrir la base. La API lo
// responde con 409.
var ErrJournal = errors.New("la base tiene un -journal con una transacción a medias: termina o deshaz la transacción (abrir la base con SQLite la recupera) y vuelve a intentarlo")

// esBaseSQLite dice si un archivo que empieza así es una base SQLite: tiene la
// cabecera de SQLite o está vacío y su «-wal» (en walRuta) empieza con la magia
// de WAL (una base recién creada en modo WAL puede tener todo su contenido en el
// -wal). Un archivo vacío sin más no cuenta: un «x-wal» ajeno junto a un texto
// vacío no es suyo y no se toca.
func esBaseSQLite(prefijo []byte, walRuta string) bool {
	if strings.HasPrefix(string(prefijo), cabeceraSQLite) {
		return true
	}
	return len(prefijo) == 0 && empiezaComoWAL(walRuta)
}

// empiezaComoWAL dice si el archivo ruta empieza con la magia de un -wal de
// SQLite (0x377f0682 o 0x377f0683: el último bit marca el orden de bytes de las sumas).
func empiezaComoWAL(ruta string) bool {
	f, err := os.Open(ruta)
	if err != nil {
		return false
	}
	defer f.Close()
	var m [4]byte
	if _, err := io.ReadFull(f, m[:]); err != nil {
		return false
	}
	magia := binary.BigEndian.Uint32(m[:])
	return magia == 0x377f0682 || magia == 0x377f0683
}

// prefijoDe lee hasta 16 bytes del principio de un archivo.
func prefijoDe(ruta string) ([]byte, error) {
	f, err := os.Open(ruta)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, len(cabeceraSQLite))
	n, err := io.ReadFull(f, b)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return b[:n], nil
}

// saltWAL lee las dos «sales» de la cabecera de un -wal (bytes 16 a 24). Cambian
// cuando SQLite reinicia el -wal tras un checkpoint completo. ok=false si no hay
// -wal o aún no tiene cabecera.
func saltWAL(ruta string) (sal [8]byte, ok bool) {
	f, err := os.Open(ruta)
	if err != nil {
		return sal, false
	}
	defer f.Close()
	var cab [32]byte
	if _, err := io.ReadFull(f, cab[:]); err != nil {
		return sal, false
	}
	copy(sal[:], cab[16:24])
	return sal, true
}

// tarRuta escribe en w un tar de la carpeta o el archivo abs. Los nombres son
// relativos a la carpeta (o el nombre del archivo, si es uno). No sigue
// symlinks (los guarda como symlinks), no guarda sockets, tuberías ni
// dispositivos, y no guarda quién es el dueño (no hay a quién devolvérselo).
//
// Una carpeta lleva primero su propia entrada («./»), con el modo y la fecha de
// la raíz, para recrearla igual si ya no existe.
//
// Un archivo SQLite en modo WAL guarda también su «<archivo>-wal»: con la base
// abierta, lo último que se escribió puede estar solo ahí. La base se copia
// antes que el -wal (así el -wal incluye todo lo que un checkpoint a medias
// hubiera pasado a la base) y, si el -wal apareció, desapareció o se reinició
// mientras se copiaba (un checkpoint completo), la copia sería incoherente: se
// rechaza con ErrCambio.
//
// Con el journal por defecto (rollback), un «<archivo>-journal» caliente (ver
// journalCaliente) antes de empezar o al terminar de copiar se rechaza con
// ErrJournal: la base puede estar a mitad de una transacción y la copia no
// lleva el journal que la deshace.
func tarRuta(ctx context.Context, w io.Writer, abs, tipo string) error {
	tw := tar.NewWriter(w)
	if tipo == domain.SnapshotArchivo {
		fi, err := os.Lstat(abs)
		if err != nil {
			return err
		}
		wal := abs + sufijoWAL
		salAntes, hayAntes := saltWAL(wal)
		if pre, err := prefijoDe(abs); err == nil && esBaseSQLite(pre, wal) && journalCaliente(abs+sufijoJournal) {
			return ErrJournal
		}
		if err := escribirEntrada(tw, abs, filepath.Base(abs), fi); err != nil {
			return err
		}
		if pre, err := prefijoDe(abs); err == nil && esBaseSQLite(pre, wal) {
			if fw, err := os.Lstat(wal); err == nil && fw.Mode().IsRegular() && fw.Size() > 0 {
				if err := escribirEntrada(tw, wal, filepath.Base(abs)+sufijoWAL, fw); err != nil {
					return err
				}
			}
			// Un -wal que aparece, desaparece o se reinicia (otra sal) mientras se
			// copia deja base y -wal de momentos distintos: se rechaza.
			if salDespues, hayDespues := saltWAL(wal); hayAntes != hayDespues || salAntes != salDespues {
				return ErrCambio
			}
			// Y un -journal que se abrió mientras tanto: la base se copió a medio escribir.
			if journalCaliente(abs + sufijoJournal) {
				return ErrJournal
			}
		}
		return tw.Close()
	}
	if fi, err := os.Lstat(abs); err == nil && fi.IsDir() {
		if err := escribirEntrada(tw, abs, ".", fi); err != nil {
			return err
		}
	}
	err := filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(abs, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), prefijoPaso) {
			// Lo que dejó de paso una restauración que no terminó: no son datos.
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		return escribirEntrada(tw, p, filepath.ToSlash(rel), fi)
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

func escribirEntrada(tw *tar.Writer, p, nombre string, fi os.FileInfo) error {
	modo := fi.Mode()
	var enlace string
	switch {
	case modo.IsRegular(), modo.IsDir():
	case modo&os.ModeSymlink != 0:
		var err error
		if enlace, err = os.Readlink(p); err != nil {
			return err
		}
	default:
		return nil // socket, tubería, dispositivo: no son datos
	}
	h, err := tar.FileInfoHeader(fi, enlace)
	if err != nil {
		return err
	}
	h.Name = nombre
	if modo.IsDir() {
		h.Name += "/"
	}
	h.Uid, h.Gid, h.Uname, h.Gname = 0, 0, "", ""
	h.Mode &= 0o777 // sin setuid, setgid ni sticky
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	if !modo.IsRegular() {
		return nil
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || !os.SameFile(fi, st) {
		return ErrCambio // lo que era un archivo ya no lo es (o lo cambiaron por un enlace)
	}
	if n, err := io.CopyN(tw, f, h.Size); err != nil {
		if errors.Is(err, io.EOF) && n < h.Size {
			return ErrCambio
		}
		return err
	}
	return nil
}

// ---------------------------------------------------------------- volver

// nombreSeguro limpia el nombre de una entrada del tar: relativo, sin «..».
// Devuelve "." para la raíz.
func nombreSeguro(n string) (string, error) {
	if n == "" || strings.ContainsRune(n, 0) || strings.HasPrefix(n, "/") || strings.Contains(n, `\`) {
		return "", fmt.Errorf("%w: nombre %q", ErrCorrupto, n)
	}
	c := path.Clean(n)
	if c == ".." || strings.HasPrefix(c, "../") {
		return "", fmt.Errorf("%w: nombre %q", ErrCorrupto, n)
	}
	return c, nil
}

// prepararPadres crea los directorios que faltan entre dest y el padre de ruta
// y comprueba que todo lo que ya había es un directorio de verdad, nunca un
// symlink: una entrada del tar no escribe a través de un enlace.
func prepararPadres(dest, ruta string) error {
	rel, err := filepath.Rel(dest, filepath.Dir(ruta))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: ruta fuera de la carpeta", ErrCorrupto)
	}
	if rel == "." {
		return nil
	}
	actual := dest
	for _, parte := range strings.Split(rel, string(filepath.Separator)) {
		actual = filepath.Join(actual, parte)
		fi, err := os.Lstat(actual)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(actual, 0o700); err != nil {
				return err
			}
		case err != nil:
			return err
		case !fi.IsDir():
			return fmt.Errorf("%w: una entrada pasa por algo que no es una carpeta", ErrCorrupto)
		}
	}
	return nil
}

// agotar lee lo que queda de r hasta el final. El tar.Reader se detiene en sus
// bloques de fin y no lee el cierre del gzip (donde va el CRC32): sin esto, un
// byte alterado en mitad de un archivo comprimido pasaría sin aviso. Se llama
// antes de dar por buena una extracción y de cambiarla por lo que hay.
func agotar(r io.Reader) error {
	if _, err := io.Copy(io.Discard, r); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupto, err)
	}
	return nil
}

type dirPendiente struct {
	ruta  string
	modo  os.FileMode
	mtime time.Time
}

// raizCarpeta es el modo con el que la copia guardó la carpeta raíz.
type raizCarpeta struct {
	modo os.FileMode
	hay  bool
}

// extraerCarpeta extrae el tar de r dentro de dest (que ya existe y está
// vacío). Solo crea carpetas, archivos y symlinks. Devuelve el modo de la
// carpeta raíz si la copia lo trae (las copias de volúmenes y las anteriores
// a guardarlo no).
func extraerCarpeta(ctx context.Context, r io.Reader, dest string) (raizCarpeta, error) {
	tr := tar.NewReader(r)
	var dirs []dirPendiente
	var raiz raizCarpeta
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return raiz, fmt.Errorf("%w: %v", ErrCorrupto, err)
		}
		if err := ctx.Err(); err != nil {
			return raiz, err
		}
		nombre, err := nombreSeguro(h.Name)
		if err != nil {
			return raiz, err
		}
		if nombre == "." {
			if h.Typeflag == tar.TypeDir {
				raiz = raizCarpeta{modo: os.FileMode(h.Mode) & 0o777, hay: true}
			}
			continue
		}
		ruta := filepath.Join(dest, filepath.FromSlash(nombre))
		if err := prepararPadres(dest, ruta); err != nil {
			return raiz, err
		}
		modo := os.FileMode(h.Mode) & 0o777
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.Mkdir(ruta, 0o700); err != nil {
				if !errors.Is(err, fs.ErrExist) {
					return raiz, err
				}
				// Ya había algo con ese nombre: solo vale si es una carpeta de
				// verdad (la creó una entrada anterior). Un symlink haría que el
				// chmod y el chtimes del final escribieran fuera del destino.
				if fi, lerr := os.Lstat(ruta); lerr != nil || !fi.IsDir() {
					return raiz, fmt.Errorf("%w: una carpeta de la copia choca con una entrada que no lo es", ErrCorrupto)
				}
			}
			dirs = append(dirs, dirPendiente{ruta, modo, h.ModTime})
		case tar.TypeReg:
			if err := escribirArchivo(ruta, tr, modo, h.ModTime); err != nil {
				return raiz, err
			}
		case tar.TypeSymlink:
			if err := os.Symlink(h.Linkname, ruta); err != nil {
				return raiz, err
			}
		}
	}
	if err := agotar(r); err != nil {
		return raiz, err
	}
	// Los permisos y fechas de las carpetas van al final, de dentro afuera: una
	// carpeta sin permiso de escritura no impide llenarla.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i].ruta) > len(dirs[j].ruta) })
	for _, d := range dirs {
		if err := os.Chmod(d.ruta, d.modo); err != nil {
			return raiz, err
		}
		fijarFecha(d.ruta, d.mtime)
	}
	return raiz, nil
}

func fijarFecha(ruta string, t time.Time) {
	if !t.IsZero() {
		_ = os.Chtimes(ruta, t, t)
	}
}

// escribirArchivo crea ruta (que no existe) con el contenido de r.
func escribirArchivo(ruta string, r io.Reader, modo os.FileMode, mtime time.Time) error {
	f, err := os.OpenFile(ruta, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(ruta, modo)
	}
	if err != nil {
		os.Remove(ruta)
		return err
	}
	fijarFecha(ruta, mtime)
	return nil
}

// extraerArchivo extrae el archivo del tar de r en ruta, de forma atómica: lo
// escribe junto a ruta y lo cambia por el actual con un rename.
//
// Si es una base SQLite, además de ruta se reemplazan sus «-wal», «-shm» y
// «-journal»: lo que hubiera del estado que se descarta se quita (si no, SQLite
// volvería a aplicar ese -wal o ese -journal caliente encima de la base
// restaurada) y se pone el -wal que guardó la copia, si lo trae. El -shm no se
// guarda: se reconstruye al abrir. Lo que se quita se aparta primero y se borra
// solo cuando la base nueva ya está en su sitio: si el cambio falla, vuelve. El -wal de
// la copia se pone antes que la base, así un fallo en cualquiera de los dos cambios deja
// el estado de antes (nunca la base nueva sin su -wal).
func extraerArchivo(ctx context.Context, r io.Reader, ruta string) error {
	tr := tar.NewReader(r)
	dir := filepath.Dir(ruta)
	var principal, wal, nombrePrincipal string
	limpiar := func() {
		for _, p := range []string{principal, wal} {
			if p != "" {
				os.Remove(p)
			}
		}
	}
	// paso escribe una entrada del tar en un archivo temporal junto a ruta.
	paso := func(h *tar.Header) (string, error) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		tmp, err := os.CreateTemp(dir, prefijoPaso+"*")
		if err != nil {
			return "", err
		}
		nombre := tmp.Name()
		tmp.Close()
		os.Remove(nombre) // escribirArchivo lo crea con O_EXCL y permisos propios
		if err := escribirArchivo(nombre, tr, os.FileMode(h.Mode)&0o777, h.ModTime); err != nil {
			return "", err
		}
		return nombre, nil
	}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			limpiar()
			return fmt.Errorf("%w: %v", ErrCorrupto, err)
		}
		if err := ctx.Err(); err != nil {
			limpiar()
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		switch {
		case principal == "":
			nombrePrincipal = h.Name
			if principal, err = paso(h); err != nil {
				principal = ""
				limpiar()
				return err
			}
		case wal == "" && h.Name == nombrePrincipal+sufijoWAL:
			if wal, err = paso(h); err != nil {
				wal = ""
				limpiar()
				return err
			}
		}
	}
	if err := agotar(r); err != nil {
		limpiar()
		return err
	}
	if principal == "" {
		return fmt.Errorf("%w: la copia no trae el archivo", ErrCorrupto)
	}
	// apartados: lo del estado que se descarta (-shm, -journal y -wal) que se
	// quita de en medio antes del cambio. Solo se borra si el cambio salió bien;
	// si no, vuelve a su sitio, porque el -wal puede tener transacciones
	// confirmadas de la base que se quería conservar.
	var apartados [][2]string // {sitio original, nombre de paso}
	devolver := func() {
		for _, a := range apartados {
			os.Rename(a[1], a[0])
		}
	}
	if pre, err := prefijoDe(principal); err != nil {
		limpiar()
		return err
	} else if esBaseSQLite(pre, walRestaurado(wal, ruta+sufijoWAL)) {
		// El estado que se descarta: sus -shm, -journal y -wal no valen para la base
		// nueva (un -journal caliente se reaplicaría encima de ella al abrirla).
		for _, suf := range []string{sufijoShm, sufijoJournal, sufijoWAL} {
			if _, err := os.Lstat(ruta + suf); err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				devolver()
				limpiar()
				return fmt.Errorf("mirando %s%s del estado anterior: %w", filepath.Base(ruta), suf, err)
			}
			tmp, err := os.CreateTemp(dir, prefijoPaso+"*")
			if err == nil {
				nombre := tmp.Name()
				tmp.Close()
				// El rename reemplaza el archivo de paso recién creado.
				if err = os.Rename(ruta+suf, nombre); err != nil {
					os.Remove(nombre)
				} else {
					apartados = append(apartados, [2]string{ruta + suf, nombre})
				}
			}
			if err != nil {
				devolver()
				limpiar()
				return fmt.Errorf("apartando %s%s del estado anterior: %w", filepath.Base(ruta), suf, err)
			}
		}
	} else if wal != "" {
		os.Remove(wal) // la copia no es SQLite: un «-wal» suelto no es de nadie
		wal = ""
	}
	// El -wal de la copia va primero, antes que la base: si fallara el último paso
	// con la base ya cambiada, quedaría la base nueva sin su -wal (con lo último
	// que escribió solo ahí perdido) y sin poder deshacerlo. Así, un fallo en
	// cualquiera de los dos cambios deja el estado de antes: el -wal puesto se
	// quita y lo apartado vuelve. Entre uno y otro la base vieja convive un instante
	// con el -wal nuevo, pero la restauración exige la app parada.
	walPuesto := false
	if wal != "" {
		if err := renombrar(wal, ruta+sufijoWAL); err != nil {
			devolver()
			limpiar()
			return err
		}
		wal, walPuesto = "", true
	}
	if err := renombrar(principal, ruta); err != nil {
		if walPuesto {
			os.Remove(ruta + sufijoWAL) // el -wal de la copia no es de la base que sigue
		}
		devolver()
		limpiar()
		return err
	}
	principal = ""
	// La base nueva ya está: lo apartado era del estado descartado y ya no vale.
	for _, a := range apartados {
		os.Remove(a[1])
	}
	return nil
}

// renombrar es os.Rename; las pruebas lo cambian para provocar el fallo de un
// cambio concreto de extraerArchivo.
var renombrar = os.Rename

// walRestaurado elige de qué -wal se juzga si una base vacía lo es de SQLite: el
// que trae la copia o, si no trae, el que hay ahora junto al destino.
func walRestaurado(delaCopia, actual string) string {
	if delaCopia != "" {
		return delaCopia
	}
	return actual
}

// restaurarCarpeta pone el contenido del tar en la carpeta abs. Primero extrae
// todo en una carpeta de paso dentro de abs (así un tar roto no toca lo que hay
// y el cambio es un rename en el mismo sistema de archivos, aunque abs sea un
// punto de montaje) y solo entonces aparta lo actual y pone lo nuevo. Si algo
// falla a medias lo apartado vuelve. La carpeta raíz, si existe, conserva su
// modo y su dueño de ahora; si hay que recrearla, vuelve con el modo guardado.
func restaurarCarpeta(ctx context.Context, r io.Reader, abs string) error {
	fi, err := os.Lstat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// La carpeta ya no está: se extrae junto a ella y se pone en su sitio.
		padre := filepath.Dir(abs)
		if err := os.MkdirAll(padre, 0o755); err != nil {
			return err
		}
		tmp, err := os.MkdirTemp(padre, prefijoPaso+"*")
		if err != nil {
			return err
		}
		raiz, err := extraerCarpeta(ctx, r, tmp)
		if err != nil {
			os.RemoveAll(tmp)
			return err
		}
		if err := os.Rename(tmp, abs); err != nil {
			os.RemoveAll(tmp)
			return err
		}
		// El modo de la raíz es el que guardó la copia; las anteriores a
		// guardarlo (y las de volúmenes) no lo traen y dejan 0755.
		modo := os.FileMode(0o755)
		if raiz.hay {
			modo = raiz.modo
		}
		return os.Chmod(abs, modo)
	case err != nil:
		return err
	case !fi.IsDir():
		return fmt.Errorf("%w: ahora es un archivo y la copia es de una carpeta", ErrConflicto)
	}

	paso, err := os.MkdirTemp(abs, prefijoPaso+"*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(paso)
	nuevo := filepath.Join(paso, "nuevo")
	previo := filepath.Join(paso, "previo")
	if err := os.Mkdir(nuevo, 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(previo, 0o700); err != nil {
		return err
	}
	if _, err := extraerCarpeta(ctx, r, nuevo); err != nil {
		return err
	}
	actuales, err := os.ReadDir(abs)
	if err != nil {
		return err
	}
	var apartadas, puestas []string
	deshacer := func() {
		for _, n := range puestas {
			_ = os.Rename(filepath.Join(abs, n), filepath.Join(nuevo, n))
		}
		for _, n := range apartadas {
			_ = os.Rename(filepath.Join(previo, n), filepath.Join(abs, n))
		}
	}
	for _, e := range actuales {
		if filepath.Join(abs, e.Name()) == paso {
			continue
		}
		if err := os.Rename(filepath.Join(abs, e.Name()), filepath.Join(previo, e.Name())); err != nil {
			deshacer()
			return err
		}
		apartadas = append(apartadas, e.Name())
	}
	nuevas, err := os.ReadDir(nuevo)
	if err != nil {
		deshacer()
		return err
	}
	for _, e := range nuevas {
		if err := os.Rename(filepath.Join(nuevo, e.Name()), filepath.Join(abs, e.Name())); err != nil {
			deshacer()
			return err
		}
		puestas = append(puestas, e.Name())
	}
	return nil // el defer borra paso: lo apartado era el estado que se descarta
}
