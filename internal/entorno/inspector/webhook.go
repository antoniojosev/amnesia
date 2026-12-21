package inspector

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// maxCuerpoWebhook es lo más que el receptor lee de un webhook; de ahí solo se
// guardan MaxCuerpo bytes. Un envío mayor se rechaza con 413.
const maxCuerpoWebhook = 4 << 20

// nombreWebhookRe es el nombre de un webhook en la ruta del receptor.
var nombreWebhookRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// NombreWebhookValido dice si s sirve de nombre de webhook.
func NombreWebhookValido(s string) bool { return nombreWebhookRe.MatchString(s) }

// Webhook implementa puertos.Inspeccion: guarda la petición que llegó a
// /_amnesia/webhooks/<nombre> del entorno y responde 200 con el número con el
// que quedó guardada. Se guarda siempre, esté o no activo el inspector, y no se
// reenvía a la app (Repetir lo hace cuando la persona lo pide).
func (i *Inspector) Webhook(w http.ResponseWriter, r *http.Request, slug, nombre, ruta string) {
	inicio := time.Now()
	if !origenPermitido(r) {
		responderJSON(w, http.StatusForbidden, map[string]string{"error": "origen no permitido: el receptor solo acepta servidores o páginas del propio entorno"})
		return
	}
	if i.cerrado.Load() {
		responderJSON(w, http.StatusServiceUnavailable, map[string]string{"error": ErrNoDisponible.Error()})
		return
	}
	if !NombreWebhookValido(nombre) {
		responderJSON(w, http.StatusBadRequest, map[string]string{"error": "el nombre del webhook debe ser de letras, números, «_», «.» o «-» (hasta 64)"})
		return
	}
	cuerpo, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCuerpoWebhook))
	if err != nil {
		var mb *http.MaxBytesError
		if errors.As(err, &mb) {
			responderJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "el cuerpo del webhook pasa de " + strconv.Itoa(maxCuerpoWebhook>>20) + " MB"})
			return
		}
		responderJSON(w, http.StatusBadRequest, map[string]string{"error": "no se pudo leer el cuerpo"})
		return
	}
	id := i.siguienteID()
	resp, _ := json.Marshal(map[string]any{"recibido": true, "id": id})
	guardado := cuerpo
	if len(guardado) > MaxCuerpo {
		guardado = guardado[:MaxCuerpo]
	}
	cabResp := http.Header{"Content-Type": {"application/json"}}
	i.encolar(&registro{
		ID: id, Slug: slug, Hora: i.ahora().UTC(), Origen: OrigenWebhook, Webhook: nombre,
		Metodo: r.Method, Host: r.Host, Ruta: ruta, ReqCab: r.Header.Clone(),
		ReqCuerpo: guardado, ReqTam: int64(len(cuerpo)), ReqTrunc: len(cuerpo) > MaxCuerpo,
		Estado: http.StatusOK, RespCab: cabResp, RespCuerpo: resp, RespTam: int64(len(resp)),
		RespHuella: huellaDe(crc32Bytes(resp), int64(len(resp))),
		Dur:        time.Since(inicio),
	})
	responderJSON(w, http.StatusOK, json.RawMessage(resp))
}

// origenPermitido aplica al receptor la regla de Origin de las escrituras de
// amnesia (el Enrutador queda fuera de la de proteger, así que se comprueba
// aquí). Quien envía un webhook de verdad es un servidor: no manda Origin ni
// Sec-Fetch-Site y pasa. Un navegador sí los manda, y solo se acepta el de una
// página del mismo origen que el receptor (Origin == Host); otra página, otra
// app local, un origen opaco («null») o una petición «same-site»/«cross-site»
// no pueden escribir en el almacén.
func origenPermitido(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "none", "same-origin":
		return true
	}
	return false
}

func responderJSON(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
