package lan

import (
	"fmt"

	qrcode "github.com/skip2/go-qrcode"
)

// tamañoQR es el lado en píxeles del PNG: de sobra para que una cámara lo lea
// desde una pantalla.
const tamañoQR = 384

// QRPNG dibuja el QR de contenido como PNG. Nivel medio de corrección: la URL
// con token es corta y el QR se lee en pantallas con reflejos.
func QRPNG(contenido string) ([]byte, error) {
	png, err := qrcode.Encode(contenido, qrcode.Medium, tamañoQR)
	if err != nil {
		return nil, fmt.Errorf("no se pudo dibujar el QR: %w", err)
	}
	return png, nil
}
