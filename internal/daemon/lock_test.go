package daemon

import (
	"errors"
	"path/filepath"
	"testing"
)

// El lock del host es exclusivo: un segundo daemon recibe ErrYaHayDaemon y, al
// soltarlo el primero, el lock vuelve a estar libre. Vale con flock (Unix) y con
// LockFileEx (Windows).
func TestTomarLockEsExclusivo(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "amnesia.lock")
	a, err := tomarLock(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tomarLock(ruta); !errors.Is(err, ErrYaHayDaemon) {
		t.Fatalf("el segundo lock debe fallar con ErrYaHayDaemon: %v", err)
	}
	a.Close()
	b, err := tomarLock(ruta)
	if err != nil {
		t.Fatalf("soltado el primero, el lock debe estar libre: %v", err)
	}
	b.Close()
}
