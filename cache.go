package main

import (
	"bytes"
	"compress/gzip"
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Asking Wallapop as little as possible. Everything here lives in memory
// only and is lost on restart:
//
//   - A cache of Wallapop's answers, so a page opened again within its time
//     costs no request. Searches keep 15 minutes, because new listings come
//     every few minutes; listings and profiles an hour, enough for a
//     browsing session and short enough that reserved and sold states stay
//     current. Filter lists and the category tree keep their own day
//     (filtros.go), and the website's build until it changes (datosweb.go).
//   - Identical requests arriving at the same time become one.
//   - When Wallapop pushes back (403, 429 or 5xx), wowpop stops asking for
//     a while and says so, instead of insisting.
//   - A limit of requests to Wallapop per visitor IP (limites.go).

const (
	vidaBusquedas = 15 * time.Minute
	vidaFichas    = time.Hour
	// maxCache caps what the cache holds, compressed: a quarter of the
	// instance's 32 MiB memory limit. The oldest entries go first.
	maxCache = 8 << 20
)

// tipoPeticion is what a request to Wallapop is for: its name in the logs,
// how long its answer is kept, and the key it is kept under.
type tipoPeticion struct {
	nombre string
	vida   time.Duration
	clave  string
}

// clasificar names a request and decides its cache time. A new search's
// key leaves out its search_id, which is new every time: the same search
// is the same answer. A listing's or profile's key leaves out the
// website's build, which changes without changing the data.
func (c *clienteWallapop) clasificar(direccion string) tipoPeticion {
	switch {
	case strings.HasPrefix(direccion, c.api+"/api/v3/search/section?"):
		clave := direccion
		if u, err := url.Parse(direccion); err == nil {
			q := u.Query()
			q.Del("search_id")
			clave = "busqueda?" + q.Encode()
		}
		return tipoPeticion{"search", vidaBusquedas, clave}
	case strings.HasPrefix(direccion, c.api+"/api/v3/search/filters/"):
		return tipoPeticion{"filters", 0, direccion}
	case strings.HasPrefix(direccion, c.api+"/api/v3/categories"):
		return tipoPeticion{"categories", 0, direccion}
	case strings.HasPrefix(direccion, c.api+"/api/v3/users/"):
		return tipoPeticion{"seller items", vidaFichas, direccion}
	case strings.HasPrefix(direccion, c.web+"/_next/data/"):
		resto := strings.TrimPrefix(direccion, c.web+"/_next/data/")
		if _, despues, ok := strings.Cut(resto, "/es/"); ok {
			if strings.HasPrefix(despues, "item/") {
				return tipoPeticion{"listing data", vidaFichas, "datos/" + despues}
			}
			return tipoPeticion{"profile data", vidaFichas, "datos/" + despues}
		}
		return tipoPeticion{"website data", 0, direccion}
	case strings.HasPrefix(direccion, c.web+"/"):
		return tipoPeticion{"website page", 0, direccion}
	}
	return tipoPeticion{"other", 0, direccion}
}

// cacheRespuestas keeps answers compressed, in the order they came.
type cacheRespuestas struct {
	mu     sync.Mutex
	m      map[string]*list.Element
	orden  *list.List
	bytes  int
	maximo int
	ahora  func() time.Time
}

type entradaCache struct {
	clave  string
	estado int
	cuerpo []byte // gzip
	hora   time.Time
	caduca time.Time
}

func nuevaCache(maximo int) *cacheRespuestas {
	return &cacheRespuestas{m: map[string]*list.Element{}, orden: list.New(), maximo: maximo, ahora: time.Now}
}

// leer returns a kept answer that has not expired.
func (c *cacheRespuestas) leer(clave string) (respuesta, bool) {
	c.mu.Lock()
	el := c.m[clave]
	if el == nil {
		c.mu.Unlock()
		return respuesta{}, false
	}
	e := el.Value.(*entradaCache)
	if !c.ahora().Before(e.caduca) {
		c.quitar(el)
		c.mu.Unlock()
		return respuesta{}, false
	}
	c.mu.Unlock()
	z, err := gzip.NewReader(bytes.NewReader(e.cuerpo))
	if err != nil {
		return respuesta{}, false
	}
	cuerpo, err := io.ReadAll(z)
	if err != nil {
		return respuesta{}, false
	}
	return respuesta{Estado: e.estado, Cuerpo: cuerpo, Hora: e.hora, DeCache: true}, true
}

// guardar keeps an answer for vida, making room by dropping the oldest.
func (c *cacheRespuestas) guardar(clave string, r respuesta, vida time.Duration) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if _, err := z.Write(r.Cuerpo); err != nil || z.Close() != nil {
		return
	}
	if b.Len() > c.maximo {
		return
	}
	e := &entradaCache{clave: clave, estado: r.Estado, cuerpo: b.Bytes(), hora: r.Hora, caduca: r.Hora.Add(vida)}

	c.mu.Lock()
	defer c.mu.Unlock()
	if el := c.m[clave]; el != nil {
		c.quitar(el)
	}
	for c.bytes+len(e.cuerpo) > c.maximo && c.orden.Len() > 0 {
		c.quitar(c.orden.Front())
	}
	c.m[clave] = c.orden.PushBack(e)
	c.bytes += len(e.cuerpo)
}

func (c *cacheRespuestas) quitar(el *list.Element) {
	e := el.Value.(*entradaCache)
	c.orden.Remove(el)
	delete(c.m, e.clave)
	c.bytes -= len(e.cuerpo)
}

// vuelos collapses identical requests: while one is on its way, the others
// wait for its answer instead of asking again.
type vuelos struct {
	mu sync.Mutex
	m  map[string]*vuelo
}

type vuelo struct {
	listo chan struct{}
	res   respuesta
	err   error
}

func (v *vuelos) hacer(clave string, f func() (respuesta, error)) (respuesta, error) {
	v.mu.Lock()
	if v.m == nil {
		v.m = map[string]*vuelo{}
	}
	if en := v.m[clave]; en != nil {
		v.mu.Unlock()
		<-en.listo
		return en.res, en.err
	}
	en := &vuelo{listo: make(chan struct{})}
	v.m[clave] = en
	v.mu.Unlock()

	en.res, en.err = f()
	v.mu.Lock()
	delete(v.m, clave)
	v.mu.Unlock()
	close(en.listo)
	return en.res, en.err
}

// freno is the back-off after Wallapop pushes back. The first time it waits
// a minute, or what Retry-After says; every push in a row doubles it, up to
// the time a search is kept, and any good answer resets it.
type freno struct {
	mu    sync.Mutex
	hasta time.Time
	veces int
	// motivo is what Wallapop answered, for the page and /salud.
	motivo string
	ahora  func() time.Time
}

const (
	esperaInicial = time.Minute
	esperaMaxima  = vidaBusquedas
	// maxRetryAfter bounds what Wallapop may ask wowpop to wait.
	maxRetryAfter = time.Hour
)

// espera is how long wowpop still has to wait, or 0.
func (f *freno) espera() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := f.hasta.Sub(f.ahora()); d > 0 {
		return d
	}
	return 0
}

// anotar takes note of an answer.
func (f *freno) anotar(estado int, retryAfter string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case estado == 403 || estado == 429 || estado >= 500:
		espera := esperaInicial << min(f.veces, 10)
		if espera > esperaMaxima {
			espera = esperaMaxima
		}
		if s, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && s > 0 {
			espera = min(time.Duration(s)*time.Second, maxRetryAfter)
		}
		f.veces++
		f.hasta = f.ahora().Add(espera)
		f.motivo = "Wallapop answered " + strconv.Itoa(estado)
	case estado >= 200 && estado < 300:
		f.veces = 0
	}
}

// errFrenado is a request not sent because wowpop is backing off.
type errFrenado struct{ espera time.Duration }

func (e *errFrenado) Error() string {
	return fmt.Sprintf("backing off from Wallapop for %s", e.espera.Round(time.Second))
}

// errLimite is a request not sent because the visitor went over the limit.
type errLimite struct{ espera time.Duration }

func (e *errLimite) Error() string {
	return fmt.Sprintf("over the request limit for %s", e.espera.Round(time.Second))
}

// registroPagina follows the requests made for one page: whether any
// answer came from the cache and how old the oldest is, for "Actualizado
// hace…", and whether the page asked to skip the cache.
type registroPagina struct {
	mu       sync.Mutex
	sinCache bool
	deCache  bool
	masVieja time.Time
}

type claveRegistro struct{}

// conRegistro starts following the requests made with ctx.
func conRegistro(ctx context.Context, sinCache bool) (context.Context, *registroPagina) {
	r := &registroPagina{sinCache: sinCache}
	return context.WithValue(ctx, claveRegistro{}, r), r
}

func registroDe(ctx context.Context) *registroPagina {
	r, _ := ctx.Value(claveRegistro{}).(*registroPagina)
	return r
}

func (r *registroPagina) anotar(hora time.Time, deCache bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deCache = r.deCache || deCache
	if r.masVieja.IsZero() || hora.Before(r.masVieja) {
		r.masVieja = hora
	}
}

// edad is "hace …" for a page that came at least partly from the cache,
// or "" for one asked to Wallapop just now.
func (r *registroPagina) edad(ahora time.Time) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.deCache {
		return ""
	}
	switch m := int(ahora.Sub(r.masVieja) / time.Minute); {
	case m < 1:
		return "hace menos de un minuto"
	case m == 1:
		return "hace 1 minuto"
	default:
		return "hace " + strconv.Itoa(m) + " minutos"
	}
}

// errorSinDireccion keeps the address out of an error, because it may hold
// a search, a slug or an id, which never go to the logs.
func errorSinDireccion(err error, tipo string) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s %s: %w", ue.Op, tipo, ue.Err)
	}
	return err
}

// paraPagina prepares the context of a page that talks to Wallapop: it
// follows the page's requests and, with recargar=1 in the address, skips
// the cache if the visitor is within the reload limit. Past it, the page
// just comes from the cache.
func paraPagina(r *http.Request, ctx context.Context) (context.Context, *registroPagina, bool) {
	recargar := r.URL.Query().Get("recargar") == "1"
	if recargar {
		if _, ok := wallapop.recargas.tomar(ipDe(ctx)); !ok {
			recargar = false
		}
	}
	ctx, reg := conRegistro(ctx, recargar)
	return ctx, reg, recargar
}

// frescura is the "Actualizado hace…" line of a page that came from the
// cache, with its "Recargar" link.
type frescura struct{ Edad, Recargar string }

// frescuraDe is that line for a page, or nil if it was asked just now.
// enlace is the page's own address.
func frescuraDe(reg *registroPagina, enlace string) *frescura {
	edad := reg.edad(time.Now())
	if edad == "" {
		return nil
	}
	sep := "?"
	if strings.Contains(enlace, "?") {
		sep = "&"
	}
	return &frescura{Edad: edad, Recargar: enlace + sep + "recargar=1"}
}

// cachePrivada lets the browser keep a page for as long as wowpop keeps its
// data, so going back and forward asks nothing. A reloaded page is not
// kept: its address is only for reloading.
func cachePrivada(w http.ResponseWriter, vida time.Duration, recargada bool) {
	if recargada {
		w.Header().Set("Cache-Control", "no-store")
		return
	}
	w.Header().Set("Cache-Control", "private, max-age="+strconv.Itoa(int(vida.Seconds())))
}

// falloContenido answers a request that was not sent because wowpop is
// backing off or the visitor went over the limit; it says false for any
// other error.
func falloContenido(w http.ResponseWriter, err error, consulta string) bool {
	var frenado *errFrenado
	var limite *errLimite
	switch {
	case errors.As(err, &frenado):
		w.Header().Set("Retry-After", strconv.Itoa(segundos(frenado.espera)))
		renderizar(w, http.StatusServiceUnavailable, "error", datosPagina{
			Titulo:   "Wallapop pide calma",
			Mensaje:  "Wallapop ha empezado a rechazar peticiones, así que wowpop ha dejado de preguntarle un rato para no empeorarlo. Las páginas que ya tiene guardadas siguen abriéndose. Prueba de nuevo " + cuanto(frenado.espera) + ".",
			Consulta: consulta,
		})
		return true
	case errors.As(err, &limite):
		w.Header().Set("Retry-After", strconv.Itoa(segundos(limite.espera)))
		renderizar(w, http.StatusTooManyRequests, "error", datosPagina{
			Titulo:   "Demasiado deprisa",
			Mensaje:  "Se han pedido muchas páginas seguidas desde tu conexión. Las que ya están guardadas siguen abriéndose; para las demás, espera " + cuanto(limite.espera) + ".",
			Consulta: consulta,
		})
		return true
	}
	return false
}

func segundos(d time.Duration) int {
	return int((d + time.Second - 1) / time.Second)
}

// cuanto says a wait in words.
func cuanto(d time.Duration) string {
	switch m := int((d + time.Minute - 1) / time.Minute); {
	case d <= 30*time.Second:
		return "en unos segundos"
	case m == 1:
		return "en un minuto"
	default:
		return "en " + strconv.Itoa(m) + " minutos"
	}
}
