package snapshots

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// El almacén de un entorno es una carpeta (<estado del entorno>/snapshots, 0700)
// con un índice y una copia por archivo:
//
//	index.json          los metadatos de cada copia (domain.Snapshot)
//	<id>.tar.gz         la copia: un tar comprimido de la carpeta, el archivo o el volumen
//
// Todo con permisos 0600: una copia de una base de datos lleva sus datos.
const (
	nombreIndice  = "index.json"
	versionIndice = 1
)

var idRe = regexp.MustCompile(`^[0-9a-f]{12}$`)

type indice struct {
	Version   int               `json:"version"`
	Snapshots []domain.Snapshot `json:"snapshots"`
}

func nuevoID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// rutaCopia es el archivo de una copia. El id sale de nuevoID o de una petición
// y se valida antes de formar la ruta: nunca lleva separadores.
func rutaCopia(dir, id string) (string, error) {
	if !idRe.MatchString(id) {
		return "", fmt.Errorf("%w: id inválido", ErrNoExiste)
	}
	return filepath.Join(dir, id+".tar.gz"), nil
}

// leerIndice lee las copias de un almacén, de la más nueva a la más vieja. Sin
// almacén todavía no hay copias. Un índice ilegible es un error: no se
// sobrescribe lo que no se entiende.
func leerIndice(dir string) ([]domain.Snapshot, error) {
	b, err := os.ReadFile(filepath.Join(dir, nombreIndice))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("leyendo el índice de copias: %w", err)
	}
	var ix indice
	if err := json.Unmarshal(b, &ix); err != nil {
		return nil, fmt.Errorf("%w: el índice de copias no se puede leer", ErrCorrupto)
	}
	out := ix.Snapshots[:0]
	for _, s := range ix.Snapshots {
		if idRe.MatchString(s.ID) {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Creado.After(out[j].Creado) })
	return out, nil
}

// escribirIndice guarda el índice de forma atómica (archivo temporal y rename).
func escribirIndice(dir string, ss []domain.Snapshot) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("carpeta de copias: %w", err)
	}
	b, err := json.Marshal(indice{Version: versionIndice, Snapshots: ss})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".index-*.tmp")
	if err != nil {
		return fmt.Errorf("escribiendo el índice de copias: %w", err)
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o600)
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(dir, nombreIndice))
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("escribiendo el índice de copias: %w", err)
	}
	return nil
}
