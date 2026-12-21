package gitvista

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EnvAskpass lleva al ayudante la ruta del socket por el que pregunta. Si el
// binario arranca con ella puesta, es el ayudante: ver Ayudar.
const EnvAskpass = "AMNESIA_ASKPASS"

// ErrSinPregunta: la pregunta ya no está abierta (se respondió o git terminó).
var ErrSinPregunta = errors.New("no hay esa pregunta pendiente")

// Pregunta es lo que git o ssh preguntan durante push, pull o fetch: usuario,
// contraseña o token de HTTPS, passphrase de la clave SSH, confirmar la clave de un host.
type Pregunta struct {
	ID      string `json:"id"`
	Texto   string `json:"texto"`
	Secreto bool   `json:"secreto"`
}

type respuesta struct {
	texto string
	ok    bool
}

type abierta struct {
	Pregunta
	resp chan respuesta
}

// Preguntas guarda las preguntas abiertas por tarjeta hasta que alguien
// responde desde la interfaz. Las respuestas no se guardan: van directo a git.
type Preguntas struct {
	mu       sync.Mutex
	seq      int
	abiertas map[string]*abierta // por clave de tarjeta
}

func NuevasPreguntas() *Preguntas { return &Preguntas{abiertas: map[string]*abierta{}} }

// Pendiente da la pregunta abierta de la tarjeta, o nil.
func (p *Preguntas) Pendiente(clave string) *Pregunta {
	p.mu.Lock()
	defer p.mu.Unlock()
	if a := p.abiertas[clave]; a != nil {
		q := a.Pregunta
		return &q
	}
	return nil
}

// Responder contesta (o cancela) la pregunta id de la tarjeta.
func (p *Preguntas) Responder(clave, id, texto string, cancelar bool) error {
	p.mu.Lock()
	a := p.abiertas[clave]
	if a == nil || a.ID != id {
		p.mu.Unlock()
		return ErrSinPregunta
	}
	delete(p.abiertas, clave)
	p.mu.Unlock()
	a.resp <- respuesta{texto: texto, ok: !cancelar}
	return nil
}

// preguntar abre la pregunta y espera la respuesta o el fin de ctx.
func (p *Preguntas) preguntar(ctx context.Context, clave, texto string) respuesta {
	p.mu.Lock()
	p.seq++
	a := &abierta{Pregunta: Pregunta{ID: strconv.Itoa(p.seq), Texto: texto, Secreto: esSecreto(texto)}, resp: make(chan respuesta, 1)}
	p.abiertas[clave] = a // git pregunta de a una; una nueva reemplaza a la vieja
	p.mu.Unlock()
	select {
	case r := <-a.resp:
		return r
	case <-ctx.Done():
		p.mu.Lock()
		if p.abiertas[clave] == a {
			delete(p.abiertas, clave)
		}
		p.mu.Unlock()
		return respuesta{}
	}
}

// esSecreto: todo se oculta menos el usuario y las confirmaciones sí/no de ssh.
func esSecreto(texto string) bool {
	t := strings.ToLower(texto)
	return !strings.Contains(t, "username") && !strings.Contains(t, "yes/no")
}

// sesionAskpass prepara el entorno para que git y ssh pregunten por el
// ayudante. Sin Preguntas o sin Ayudante devuelve nil: el comando corre sin
// poder preguntar y falla en vez de colgarse.
func (v Vista) sesionAskpass(ctx context.Context, clave string) ([]string, func(), error) {
	if v.Preguntas == nil || v.Ayudante == "" || clave == "" {
		return nil, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "amnesia-askpass-") // 0700: sólo el usuario llega al socket
	if err != nil {
		return nil, nil, err
	}
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			v.atender(ctx, clave, c)
		}
	}()
	cerrar := func() {
		cancel()
		ln.Close()
		wg.Wait()
		os.RemoveAll(dir)
	}
	env := []string{
		"GIT_ASKPASS=" + v.Ayudante, "SSH_ASKPASS=" + v.Ayudante, "SSH_ASKPASS_REQUIRE=force", EnvAskpass + "=" + sock,
	}
	return env, cerrar, nil
}

type mensajeAskpass struct {
	Texto     string `json:"texto,omitempty"`
	Ok        bool   `json:"ok,omitempty"`
	Respuesta string `json:"respuesta,omitempty"`
}

func (v Vista) atender(ctx context.Context, clave string, c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var m mensajeAskpass
	if err := json.NewDecoder(bufio.NewReader(io.LimitReader(c, 8<<10))).Decode(&m); err != nil {
		return
	}
	r := v.Preguntas.preguntar(ctx, clave, strings.TrimSpace(m.Texto))
	_ = json.NewEncoder(c).Encode(mensajeAskpass{Ok: r.ok, Respuesta: r.texto})
}

// Ayudar es el ayudante askpass: manda la pregunta al daemon por el socket y
// escribe la respuesta en out. Si la persona cancela devuelve error y git aborta.
func Ayudar(sock, texto string, out io.Writer) error {
	c, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := json.NewEncoder(c).Encode(mensajeAskpass{Texto: texto}); err != nil {
		return err
	}
	var r mensajeAskpass
	if err := json.NewDecoder(c).Decode(&r); err != nil {
		return err
	}
	if !r.Ok {
		return errors.New("cancelado")
	}
	_, err = fmt.Fprintln(out, r.Respuesta)
	return err
}
