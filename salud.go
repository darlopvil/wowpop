package main

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// /salud tells an uptime monitor whether Wallapop is answering wowpop,
// from what the instance's own recent traffic saw: it never asks Wallapop
// anything itself, so checking it costs no request. It answers 200 with
// "estado: bien" when nothing needs attention, and 503 with "estado:
// atención" and one "motivo:" line per problem otherwise, each starting
// with a word a monitor can match: frenando, api, datos or build. With no
// traffic yet there is nothing wrong to tell.

// estadoSalud is what /salud reports, in memory only.
type estadoSalud struct {
	mu sync.Mutex
	// api is the last request to the API, datos the last one to the
	// website's data routes.
	api, datos resultado
	// buildLeido is when the website's build was last read, and
	// buildFallo why the last attempt to read it failed, empty if it did
	// not.
	buildLeido time.Time
	buildFallo string
}

type resultado struct {
	hora   time.Time
	estado int
	// fallo is "sin respuesta" for a request that got no answer.
	fallo string
}

// anotar takes note of a request to Wallapop that went out.
func (s *estadoSalud) anotar(tipo string, estado int, err error, hora time.Time) {
	r := resultado{hora: hora, estado: estado}
	if err != nil {
		r.fallo = "sin respuesta"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch tipo {
	case "search", "filters", "categories", "seller items":
		s.api = r
	case "listing data", "profile data", "website data":
		s.datos = r
	}
}

// anotarBuild takes note of an attempt to read the website's build.
func (s *estadoSalud) anotarBuild(hora time.Time, fallo string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fallo == "" {
		s.buildLeido = hora
	}
	s.buildFallo = fallo
}

// buildFunciona clears a build failure: data came with the build wowpop
// has.
func (s *estadoSalud) buildFunciona() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buildFallo = ""
}

// falla says a result needs attention: no answer, or Wallapop pushing
// back. A 404 or a 4xx for an old page token is ordinary.
func (r resultado) falla() bool {
	return r.fallo != "" || r.estado == http.StatusForbidden || r.estado == http.StatusTooManyRequests || r.estado >= 500
}

func (r resultado) String() string {
	if r.hora.IsZero() {
		return "sin peticiones todavía"
	}
	que := r.fallo
	if que == "" {
		que = strconv.Itoa(r.estado)
	}
	return que + ", " + hace(time.Since(r.hora))
}

// hace says how long ago, roughly.
func hace(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "hace menos de un minuto"
	case d < time.Hour:
		return "hace " + strconv.Itoa(int(d/time.Minute)) + " min"
	case d < 48*time.Hour:
		return "hace " + strconv.Itoa(int(d/time.Hour)) + " h"
	default:
		return "hace " + strconv.Itoa(int(d/(24*time.Hour))) + " días"
	}
}

func paginaSalud(w http.ResponseWriter, _ *http.Request) {
	c := wallapop
	espera := c.freno.espera()
	c.freno.mu.Lock()
	motivoFreno := c.freno.motivo
	c.freno.mu.Unlock()

	s := &c.salud
	s.mu.Lock()
	api, datos, leido, fallo := s.api, s.datos, s.buildLeido, s.buildFallo
	s.mu.Unlock()

	var motivos []string
	if espera > 0 {
		motivos = append(motivos, "frenando: "+motivoFreno+"; se vuelve a preguntar "+cuanto(espera))
	}
	if api.falla() {
		motivos = append(motivos, "api: la última petición a la API falló ("+api.String()+")")
	}
	if datos.falla() {
		motivos = append(motivos, "datos: la última petición a los datos de la web falló ("+datos.String()+")")
	}
	if fallo != "" {
		motivos = append(motivos, "build: no se pudo leer el build de la web ("+fallo+")")
	}

	var b strings.Builder
	estado := http.StatusOK
	if len(motivos) == 0 {
		b.WriteString("estado: bien\n")
	} else {
		estado = http.StatusServiceUnavailable
		b.WriteString("estado: atención\n")
		for _, m := range motivos {
			b.WriteString("motivo: " + m + "\n")
		}
	}
	b.WriteString("\napi: " + api.String() + "\n")
	b.WriteString("datos de la web: " + datos.String() + "\n")
	switch {
	case leido.IsZero() && fallo == "":
		b.WriteString("build: sin leer todavía\n")
	case leido.IsZero():
		b.WriteString("build: nunca leído\n")
	default:
		b.WriteString("build: leído " + hace(time.Since(leido)) + "\n")
	}
	if espera > 0 {
		b.WriteString("freno: sí, " + cuanto(espera) + "\n")
	} else {
		b.WriteString("freno: no\n")
	}

	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(estado)
	_, _ = w.Write([]byte(b.String()))
}
