package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Everything wowpop asks Wallapop goes through this file. It sends what the
// official website sends to a visitor without an account, minus anything
// that identifies the visitor: no cookies, no device id, no app version.

const (
	// Firefox on Linux, like the browser the requests were measured with.
	agenteUsuario = "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"
	idioma        = "es-ES,es;q=0.9"

	// The biggest response measured is a listing HTML page, about 176 KB.
	limiteRespuesta = 2 << 20
)

type clienteWallapop struct {
	http *http.Client
	// api serves searches, filters and a seller's items; web serves the
	// pages, whose data comes from Next.js (_next/data and __NEXT_DATA__);
	// cdn serves the photos.
	api, web, cdn string

	// buildID is the website's current Next.js build, which its data URLs
	// carry, and buildSinDatos says its data routes answered 404 while
	// its pages still hand it out; see datosweb.go.
	mu            sync.Mutex
	buildID       string
	buildSinDatos bool

	// The category tree and the filter list of each category, kept for a
	// day (filtros.go).
	categorias     []categoria
	categoriasHora time.Time
	listasFiltros  map[string]listaFiltros

	// What saves requests (cache.go and limites.go).
	cache                   *cacheRespuestas
	vuelos                  vuelos
	freno                   freno
	limite, recargas, fotos *limitador

	// What /salud reports (salud.go).
	salud estadoSalud
}

var wallapop = nuevoCliente("https://api.wallapop.com", "https://es.wallapop.com")

func nuevoCliente(api, web string) *clienteWallapop {
	c := &clienteWallapop{
		api:      strings.TrimSuffix(api, "/"),
		web:      strings.TrimSuffix(web, "/"),
		cdn:      "https://cdn.wallapop.com",
		cache:    nuevaCache(maxCache),
		limite:   nuevoLimitador(capacidadPeticiones, ritmoPeticiones),
		recargas: nuevoLimitador(capacidadRecargas, ritmoRecargas),
		fotos:    nuevoLimitador(capacidadFotos, ritmoFotos),
	}
	c.freno.ahora = time.Now
	c.http = &http.Client{
		Timeout: 15 * time.Second,
		// Redirects are followed only within Wallapop's own hosts.
		CheckRedirect: func(r *http.Request, previas []*http.Request) error {
			if len(previas) >= 3 {
				return errors.New("too many redirects")
			}
			if h := r.URL.Host; h != hostDe(c.api) && h != hostDe(c.web) && h != hostDe(c.cdn) {
				return fmt.Errorf("redirect to %s refused", r.URL.Host)
			}
			return nil
		},
	}
	return c
}

func hostDe(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		panic(err) // fixed base URLs: only a broken build gets here
	}
	return u.Host
}

// respuesta is what came back from Wallapop. Hora is when it did, which
// for an answer from the cache is some time ago.
type respuesta struct {
	Estado   int
	Cuerpo   []byte
	Duracion time.Duration
	Hora     time.Time
	// reintentar is the Retry-After header, for the back-off.
	reintentar string
}

// pedir gets an answer from Wallapop, or from the cache when it has a
// fresh one and the page did not ask to skip it. A request that does go
// out waits for an identical one already on its way, and is refused while
// wowpop backs off or when the visitor is over the limit. A non-2xx status
// is not an error here: the caller decides what it means.
func (c *clienteWallapop) pedir(ctx context.Context, direccion, acepta string) (respuesta, error) {
	tipo := c.clasificar(direccion)
	reg := registroDe(ctx)
	if tipo.vida > 0 && (reg == nil || !reg.sinCache) {
		if r, ok := c.cache.leer(tipo.clave); ok {
			reg.anotar(r.Hora, true)
			return r, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return respuesta{}, err
	}
	if espera := c.freno.espera(); espera > 0 {
		return respuesta{}, &errFrenado{espera}
	}
	if ip := ipDe(ctx); ip != "" {
		if espera, ok := c.limite.tomar(ip); !ok {
			return respuesta{}, &errLimite{espera}
		}
	}
	r, err := c.vuelos.hacer(tipo.clave, func() (respuesta, error) {
		// The request is shared, so it does not end with the page that
		// started it; the client's own timeout still bounds it.
		r, err := c.traer(context.WithoutCancel(ctx), direccion, acepta)
		c.salud.anotar(tipo.nombre, r.Estado, err, time.Now())
		if err != nil {
			err = errorSinDireccion(err, tipo.nombre)
			log.Printf("wallapop %s: %v", tipo.nombre, err)
			return r, err
		}
		log.Printf("wallapop %s: %d in %d ms", tipo.nombre, r.Estado, r.Duracion.Milliseconds())
		c.freno.anotar(r.Estado, r.reintentar)
		if r.Estado == http.StatusOK && tipo.vida > 0 {
			c.cache.guardar(tipo.clave, r, tipo.vida)
		}
		return r, nil
	})
	if err == nil {
		reg.anotar(r.Hora, false)
	}
	return r, err
}

// traer sends one GET to Wallapop and reads the whole body, refusing
// anything over limiteRespuesta.
func (c *clienteWallapop) traer(ctx context.Context, direccion, acepta string) (respuesta, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, direccion, nil)
	if err != nil {
		return respuesta{}, err
	}
	r.Header.Set("User-Agent", agenteUsuario)
	r.Header.Set("Accept", acepta)
	r.Header.Set("Accept-Language", idioma)
	// The one header the API insists on: without it, every request is a 403.
	if strings.HasPrefix(direccion, c.api+"/") {
		r.Header.Set("X-DeviceOS", "0")
	}

	inicio := time.Now()
	res, err := c.http.Do(r)
	if err != nil {
		return respuesta{}, err
	}
	defer res.Body.Close()
	cuerpo, err := io.ReadAll(io.LimitReader(res.Body, limiteRespuesta+1))
	if err != nil {
		return respuesta{}, err
	}
	if len(cuerpo) > limiteRespuesta {
		return respuesta{}, fmt.Errorf("response over %d bytes", limiteRespuesta)
	}
	return respuesta{
		Estado: res.StatusCode, Cuerpo: cuerpo, Duracion: time.Since(inicio), Hora: inicio,
		reintentar: res.Header.Get("Retry-After"),
	}, nil
}

func (c *clienteWallapop) pedirJSON(ctx context.Context, direccion string) (respuesta, error) {
	return c.pedir(ctx, direccion, "application/json")
}

func (c *clienteWallapop) pedirHTML(ctx context.Context, direccion string) (respuesta, error) {
	return c.pedir(ctx, direccion, "text/html,application/xhtml+xml")
}

// urlBusqueda is a new search with the parameters the website sends. Only
// the organic results are asked for: never the "similar items" filler.
// orden is one of the website's order_by values, most_relevance by default,
// and donde the point to search from (see lugares.go).
func (c *clienteWallapop) urlBusqueda(palabras, orden string, donde *punto) string {
	return c.urlBusquedaID(palabras, orden, nuevoUUID(), donde, 0, nil)
}

// urlBusquedaID is urlBusqueda with a given search_id, so going back to the
// first page of a search is the same search for Wallapop, not a new one,
// with a radius in km (0 for none) and with filters (already checked by
// leerFiltros). Without a point, no coordinates are sent and Wallapop
// places the IP the request comes from.
func (c *clienteWallapop) urlBusquedaID(palabras, orden, id string, donde *punto, radio int, filtros url.Values) string {
	q := url.Values{
		"keywords":       {palabras},
		"source":         {"search_box"},
		"order_by":       {orden},
		"search_id":      {id},
		"search_country": {"ES"},
		"search_section": {"organic_search_results"},
		"section_type":   {"keyword_search"},
	}
	if donde != nil {
		q.Set("latitude", strconv.FormatFloat(donde.Lat, 'f', -1, 64))
		q.Set("longitude", strconv.FormatFloat(donde.Lon, 'f', -1, 64))
	}
	if radio > 0 {
		q.Set("distance_in_km", strconv.Itoa(radio))
	}
	for k, v := range filtros {
		q[k] = v
	}
	return c.api + "/api/v3/search/section?" + q.Encode()
}

// urlFiltros is the list of filters the website offers for a search, which
// depends on its category, not on where it is made from: it is always
// asked for from the default point, and kept for every location.
func (c *clienteWallapop) urlFiltros(palabras string, filtros url.Values) string {
	q := url.Values{
		"keywords":  {palabras},
		"latitude":  {strconv.FormatFloat(puntoPorDefecto.Lat, 'f', -1, 64)},
		"longitude": {strconv.FormatFloat(puntoPorDefecto.Lon, 'f', -1, 64)},
	}
	for _, k := range []string{"category_id", "subcategory_ids"} {
		if v := filtros.Get(k); v != "" {
			q.Set(k, v)
		}
	}
	return c.api + "/api/v3/search/filters/regular-filters?" + q.Encode()
}

// urlCategorias is the whole category tree, about 240 KB.
func (c *clienteWallapop) urlCategorias() string {
	return c.api + "/api/v3/categories"
}

// urlSiguiente is the next page of a search. The token, meta.next_page of
// the previous page, already carries the keywords, the order and the
// location, so nothing else is sent; Wallapop lets it expire after a day.
func (c *clienteWallapop) urlSiguiente(token string) string {
	return c.api + "/api/v3/search/section?next_page=" + url.QueryEscape(token)
}

// urlFoto is a photo on the image server, at one of the widths it serves.
func (c *clienteWallapop) urlFoto(ruta, ancho string) string {
	return c.cdn + "/" + ruta + "?pictureSize=" + url.QueryEscape(ancho)
}

// urlArticulosVendedor is a page of a seller's items: the first one without
// cursor, the next ones with the meta.next of the previous page.
func (c *clienteWallapop) urlArticulosVendedor(id, cursor string) string {
	u := c.api + "/api/v3/users/" + url.PathEscape(id) + "/items"
	if cursor != "" {
		u += "?since=" + url.QueryEscape(cursor)
	}
	return u
}

// urlPagina is a Wallapop page, "item" or "user", as a browser opens it.
func (c *clienteWallapop) urlPagina(tipo, slug string) string {
	return c.web + "/" + tipo + "/" + url.PathEscape(slug)
}

// urlDatos is the data of that same page, as the website loads it when it
// moves between pages without a full reload. buildId changes with every
// deployment of the website.
func (c *clienteWallapop) urlDatos(buildID, tipo, slug string) string {
	return c.web + "/_next/data/" + url.PathEscape(buildID) + "/es/" + tipo + "/" + url.PathEscape(slug) + ".json"
}

var reBuildID = regexp.MustCompile(`"buildId":"([A-Za-z0-9_-]{1,64})"`)

// leerBuildID takes the buildId out of the __NEXT_DATA__ of a Wallapop page.
func leerBuildID(html []byte) (string, error) {
	m := reBuildID.FindSubmatch(html)
	if m == nil {
		return "", errors.New("no buildId in the page")
	}
	return string(m[1]), nil
}

// nuevoUUID is a random version 4 UUID, as the website makes one for every
// new search.
func nuevoUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
