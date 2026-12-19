package main

import (
	"context"
	"encoding/json"
	"errors"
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
// with a word a monitor can match: frenando, api, datos, build or fotos.
// With no traffic yet there is nothing wrong to tell.
//
// /salud/completa does instead what a visitor does, for when there is no
// traffic: see paginaSaludCompleta.

// estadoSalud is what /salud reports, in memory only.
type estadoSalud struct {
	mu sync.Mutex
	// api is the last request to the API, datos the last one to the
	// website's data routes, fotos the last one to the image server.
	api, datos, fotos resultado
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

// anotarFoto takes note of a request to the image server. A photo that is
// not an image counts as a failure.
func (s *estadoSalud) anotarFoto(estado int, err error, imagen bool, hora time.Time) {
	r := resultado{hora: hora, estado: estado}
	switch {
	case err != nil:
		r.fallo = "sin respuesta"
	case estado == http.StatusOK && !imagen:
		r.fallo = "no es una imagen"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fotos = r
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
	api, datos, fotos, leido, fallo := s.api, s.datos, s.fotos, s.buildLeido, s.buildFallo
	s.mu.Unlock()
	c.mu.Lock()
	sinDatos := c.buildSinDatos
	c.mu.Unlock()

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
	if fotos.falla() {
		motivos = append(motivos, "fotos: la última foto pedida falló ("+fotos.String()+")")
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
	b.WriteString("fotos: " + fotos.String() + "\n")
	switch {
	case leido.IsZero() && fallo == "":
		b.WriteString("build: sin leer todavía\n")
	case leido.IsZero():
		b.WriteString("build: nunca leído\n")
	case sinDatos:
		// Not a problem for visitors: listings come from their pages.
		b.WriteString("build: leído " + hace(time.Since(leido)) + "; sus datos dan 404, así que las fichas salen de su página\n")
	default:
		b.WriteString("build: leído " + hace(time.Since(leido)) + "\n")
	}
	if espera > 0 {
		b.WriteString("freno: sí, " + cuanto(espera) + "\n")
	} else {
		b.WriteString("freno: no\n")
	}

	escribirSalud(w, estado, b.String())
}

func escribirSalud(w http.ResponseWriter, estado int, texto string) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(estado)
	_, _ = w.Write([]byte(texto))
}

// The end-to-end check. It searches for palabrasPrueba, opens the first
// listing found and asks for one of its photos, skipping the cache so it
// really asks Wallapop, through the back-off and the limits like any page.
// The listing is taken from the search each time, so the check never fails
// because one listing was sold. A run is kept for vidaPrueba: checked more
// often, it answers the last run without asking again, so a monitor set
// too often cannot spend more than one search, one listing and one photo
// every 15 minutes.
const (
	palabrasPrueba = "nintendo"
	vidaPrueba     = vidaBusquedas
)

// informePrueba is one run of the end-to-end check.
type informePrueba struct {
	hora   time.Time
	estado int
	texto  string
}

// pruebas keeps the last run; its lock also makes simultaneous checks
// wait for one run.
var pruebas struct {
	sync.Mutex
	cliente *clienteWallapop
	ultimo  informePrueba
}

func paginaSaludCompleta(w http.ResponseWriter, r *http.Request) {
	pruebas.Lock()
	defer pruebas.Unlock()
	// A run belongs to the client it was made with.
	if pruebas.cliente != wallapop || pruebas.ultimo.hora.IsZero() || time.Since(pruebas.ultimo.hora) >= vidaPrueba {
		pruebas.cliente, pruebas.ultimo = wallapop, wallapop.probarTodo(r.Context())
	}
	u := pruebas.ultimo
	escribirSalud(w, u.estado, u.texto+"\ncomprobado "+hace(time.Since(u.hora))+"\n")
}

// probarTodo runs the end-to-end check.
func (c *clienteWallapop) probarTodo(ctx context.Context) informePrueba {
	ctx, cancelar := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
	defer cancelar()
	ctx, _ = conRegistro(ctx, true)
	inicio := time.Now()
	var pasos []string
	terminar := func(motivo string) informePrueba {
		texto := "estado: bien\n"
		estado := http.StatusOK
		if motivo != "" {
			texto, estado = "estado: atención\nmotivo: "+motivo+"\n", http.StatusServiceUnavailable
		}
		return informePrueba{hora: inicio, estado: estado, texto: texto + "\n" + strings.Join(pasos, "\n") + "\n"}
	}

	// 1. The search.
	res, err := c.pedirJSON(ctx, c.urlBusqueda(palabrasPrueba, ordenes[0].api, &puntoPorDefecto))
	if m := motivoPaso("api", "la búsqueda", res, err); m != "" {
		return terminar(m)
	}
	var busqueda respuestaBusqueda
	if err := json.Unmarshal(res.Cuerpo, &busqueda); err != nil {
		return terminar("api: la búsqueda no se entiende (" + err.Error() + ")")
	}
	slug := ""
	for _, a := range busqueda.Data.Section.Items {
		if reSlug.MatchString(a.WebSlug) {
			slug = a.WebSlug
			break
		}
	}
	if slug == "" {
		return terminar("api: la búsqueda de «" + palabrasPrueba + "» no trajo ningún anuncio")
	}
	pasos = append(pasos, "búsqueda: 200, "+strconv.Itoa(len(busqueda.Data.Section.Items))+" anuncios")

	// 2. Its first listing, which also proves the build.
	res, err = c.pedirDatosWeb(ctx, "item", slug)
	c.salud.mu.Lock()
	fallo := c.salud.buildFallo
	c.salud.mu.Unlock()
	if fallo != "" {
		return terminar("build: no se pudo leer el build de la web (" + fallo + ")")
	}
	if m := motivoPaso("datos", "la ficha del primer anuncio", res, err); m != "" {
		return terminar(m)
	}
	var ficha datosFicha
	if err := json.Unmarshal(res.Cuerpo, &ficha); err != nil || ficha.PageProps.Item.Title.Original == "" {
		return terminar("datos: la ficha del primer anuncio no se entiende")
	}
	ruta := ""
	for _, img := range ficha.PageProps.Item.Images {
		if enlace := rutaFoto(img.URLs.Small, "W320"); enlace != "" {
			ruta = strings.TrimPrefix(strings.TrimSuffix(enlace, "?ancho=W320"), "/foto/")
			break
		}
	}
	if ruta == "" {
		return terminar("datos: la ficha del primer anuncio no trae fotos del servidor de imágenes")
	}
	pasos = append(pasos, "ficha: 200")

	// 3. One of its photos.
	estado, cabeceras, cuerpo, err := c.pedirFoto(ctx, c.urlFoto(ruta, "W320"))
	switch {
	case err != nil:
		return terminar("fotos: la foto del anuncio no llegó (sin respuesta)")
	case estado != http.StatusOK:
		return terminar("fotos: la foto del anuncio respondió " + strconv.Itoa(estado))
	case !strings.HasPrefix(cabeceras.Get("Content-Type"), "image/"):
		return terminar("fotos: la foto del anuncio no es una imagen")
	}
	pasos = append(pasos, "foto: 200, "+cabeceras.Get("Content-Type")+", "+strconv.Itoa(len(cuerpo)/1024)+" KB")
	return terminar("")
}

// motivoPaso says why a step of the check failed, or "" if it did not.
func motivoPaso(palabra, que string, res respuesta, err error) string {
	var frenado *errFrenado
	var limite *errLimite
	switch {
	case errors.As(err, &frenado):
		return "frenando: wowpop no pregunta a Wallapop durante un rato tras sus quejas; se vuelve a preguntar " + cuanto(frenado.espera)
	case errors.As(err, &limite):
		return "límite: demasiadas peticiones desde la IP del monitor"
	case err != nil:
		return palabra + ": " + que + " no tuvo respuesta"
	case res.Estado != http.StatusOK:
		return palabra + ": " + que + " respondió " + strconv.Itoa(res.Estado)
	}
	return ""
}
