package orquestador

import (
	"context"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/peers"
)

// Un host en conflicto nunca se sigue: quien descubre el conflicto avisa a los
// suscriptores de la foto, una vez.
func TestElConflictoDeUnAnuncioAvisaALaFoto(t *testing.T) {
	dir := t.TempDir()
	o := &Orquestador{Dir: dir, Propio: peers.Anuncio{Host: "win-pc", URL: "http://127.0.0.1:9810"}}
	o.init()
	o.cancelSeg["win-pc"] = func() {} // el propio ya se sigue: aquí no se lanza nada
	ch, soltar := o.Suscribir()
	defer soltar()
	if err := peers.Escribir(dir, peers.Anuncio{Host: "debian", URL: "http://127.0.0.1:9810", Distro: "Debian", Latido: time.Now()}); err != nil {
		t.Fatal(err)
	}

	o.descubrir(context.Background())
	if o.Conflicto("debian") == "" {
		t.Fatal("el anuncio debía quedar en conflicto")
	}
	select {
	case <-ch:
	default:
		t.Fatal("el conflicto nuevo debe avisar a la foto")
	}
	o.descubrir(context.Background())
	select {
	case <-ch:
		t.Fatal("el mismo conflicto no avisa otra vez")
	default:
	}
}

// Un anuncio apagado (o sin latido) con la dirección del orquestador no es un
// conflicto: es un daemon que ya no está. Queda dormido y sin error.
func TestUnAnuncioApagadoConLaDireccionDelOrquestadorNoEsConflicto(t *testing.T) {
	dir := t.TempDir()
	o := &Orquestador{Dir: dir, Propio: peers.Anuncio{Host: "win-pc", URL: "http://127.0.0.1:9810"}, Reloj: time.Now}
	o.init()
	o.cancelSeg["win-pc"] = func() {}
	if err := peers.Escribir(dir, peers.Anuncio{Host: "debian", URL: "http://127.0.0.1:9810", Distro: "Debian", Latido: time.Now(), Apagado: true}); err != nil {
		t.Fatal(err)
	}
	o.descubrir(context.Background())
	if c := o.Conflicto("debian"); c != "" {
		t.Fatalf("un anuncio apagado no es un conflicto: %s", c)
	}
	if h := o.hosts["debian"].foto; h.Estado != Dormido || h.Error != "" {
		t.Fatalf("debía quedar dormido sin error: %+v", h)
	}
}
