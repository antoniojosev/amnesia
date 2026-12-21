package falso

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"sync"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
)

var _ docker.Volumenes = (*Volumenes)(nil)

// Volumenes es un doble de los volúmenes de Docker en memoria, para probar los
// snapshots sin Docker. Guarda el contenido de cada volumen como archivos de
// verdad: GuardarVolumen escribe un tar de ese contenido y RestaurarVolumen lo
// lee y reemplaza el contenido, así que «guardar, romper, volver» se comporta
// como en Docker. Seguro para uso concurrente; registra cada llamada.
type Volumenes struct {
	mu sync.Mutex
	// Motivo, si no está vacío, hace que Disponible falle con ese motivo.
	Motivo string
	// ErrGuardar y ErrRestaurar, si no son nil, hacen fallar esa operación.
	ErrGuardar, ErrRestaurar error

	proyectos map[string]docker.Montajes
	vols      map[string]map[string]string
	enUso     map[string][]string
	llamadas  []string
}

// NuevoVolumenes crea un Docker sin volúmenes.
func NuevoVolumenes() *Volumenes {
	return &Volumenes{proyectos: map[string]docker.Montajes{}, vols: map[string]map[string]string{}, enUso: map[string][]string{}}
}

// PonerProyecto fija lo que Montajes devuelve para un proyecto de Compose.
func (v *Volumenes) PonerProyecto(proyecto string, m docker.Montajes) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.proyectos[proyecto] = m
}

// PonerVolumen crea el volumen (o lo reemplaza) con estos archivos.
func (v *Volumenes) PonerVolumen(nombre string, archivos map[string]string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.vols[nombre] = copiar(archivos)
}

// Archivos devuelve una copia del contenido del volumen (nil si no existe).
func (v *Volumenes) Archivos(nombre string) map[string]string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if a, ok := v.vols[nombre]; ok {
		return copiar(a)
	}
	return nil
}

// PonerEnUso fija qué contenedores en marcha montan el volumen (ninguno = apagado).
func (v *Volumenes) PonerEnUso(volumen string, contenedores ...string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.enUso[volumen] = contenedores
}

// Llamadas devuelve las operaciones registradas ("guardar x", "restaurar x"…).
func (v *Volumenes) Llamadas() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.llamadas...)
}

func copiar(a map[string]string) map[string]string {
	out := make(map[string]string, len(a))
	for k, c := range a {
		out[k] = c
	}
	return out
}

func (v *Volumenes) Disponible(context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.llamadas = append(v.llamadas, "disponible")
	if v.Motivo != "" {
		return &docker.SinDocker{Motivo: v.Motivo}
	}
	return nil
}

func (v *Volumenes) Montajes(_ context.Context, proyecto string) (docker.Montajes, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.llamadas = append(v.llamadas, "montajes "+proyecto)
	if v.Motivo != "" {
		return docker.Montajes{}, &docker.SinDocker{Motivo: v.Motivo}
	}
	m := v.proyectos[proyecto]
	return docker.Montajes{
		Volumenes: slices.Clone(m.Volumenes),
		Ajenos:    slices.Clone(m.Ajenos),
	}, nil
}

func (v *Volumenes) GuardarVolumen(_ context.Context, volumen string, w io.Writer) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.llamadas = append(v.llamadas, "guardar "+volumen)
	if v.ErrGuardar != nil {
		return v.ErrGuardar
	}
	archivos, ok := v.vols[volumen]
	if !ok {
		return docker.ErrVolumenNoExiste
	}
	nombres := make([]string, 0, len(archivos))
	for n := range archivos {
		nombres = append(nombres, n)
	}
	sort.Strings(nombres)
	tw := tar.NewWriter(w)
	for _, n := range nombres {
		c := archivos[n]
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(c)), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, c); err != nil {
			return err
		}
	}
	return tw.Close()
}

func (v *Volumenes) RestaurarVolumen(_ context.Context, volumen string, r io.Reader) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.llamadas = append(v.llamadas, "restaurar "+volumen)
	if v.ErrRestaurar != nil {
		return v.ErrRestaurar
	}
	if _, ok := v.vols[volumen]; !ok {
		return docker.ErrVolumenNoExiste
	}
	// Como el script real: se vacía y se extrae. Un tar roto deja el volumen
	// vacío o a medias, igual que en Docker: por eso quien llama lo verifica antes.
	nuevo := map[string]string{}
	v.vols[volumen] = nuevo
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("tar: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return fmt.Errorf("tar: %w", err)
		}
		nuevo[h.Name] = string(b)
	}
}

func (v *Volumenes) EnUso(_ context.Context, volumen string) ([]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.llamadas = append(v.llamadas, "en_uso "+volumen)
	return slices.Clone(v.enUso[volumen]), nil
}
