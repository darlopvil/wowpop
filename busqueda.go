package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// /search?keywords=…[&orden=…][&ubicacion=…][&b=…&p=…] shows a page of
// results as cards. Without b it is a new search; with it, page p of a
// search wowpop remembers (see paginacion.go). ubicacion is where the
// search is made from (see lugares.go).

// limitePalabras is well above any real search; longer ones are refused
// rather than cut, so the results always match what was typed.
const limitePalabras = 120

// ordenes are the orders offered, in the website's order_by values. Nearest
// first is only offered once the user has chosen a location: from the
// default point it would sort by distance from someone else's.
var ordenes = []struct{ clave, nombre, api string }{
	{"", "Relevancia", "most_relevance"},
	{"cercanos", "Más cercanos", "closest"},
	{"nuevos", "Más nuevos", "newest"},
	{"baratos", "Más baratos", "price_low_to_high"},
	{"caros", "Más caros", "price_high_to_low"},
}

const ordenCercanos = "cercanos"

// maxRadio is the largest radius offered, in km: the largest measured to
// work. Wallapop refuses 100000, and also 0, decimals and negatives, so only
// whole numbers from 1 are passed on. It is only sent with a chosen
// location.
const maxRadio = 1000

var reRadio = regexp.MustCompile(`^[1-9][0-9]{0,3}$`)

// leerRadio is the radius asked for, or 0 for none.
func leerRadio(s string) int {
	if !reRadio.MatchString(s) {
		return 0
	}
	n, _ := strconv.Atoi(s)
	if n > maxRadio {
		return 0
	}
	return n
}

// reToken is the shape of meta.next_page: a signed JWT, a few hundred
// characters long. Anything else is never sent back to Wallapop.
var reToken = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)

// reClave is the shape of the key of a remembered search.
var reClave = regexp.MustCompile(`^[0-9a-f]{16}$`)

const limiteToken = 4096

func tokenValido(t string) bool {
	return len(t) <= limiteToken && reToken.MatchString(t)
}

// What wowpop reads from a search answer. The date and the coordinates are
// only read to sort small result sets (see buscarPagina); the coordinates
// never reach a page.
type respuestaBusqueda struct {
	Data struct {
		Section struct {
			Items []articuloBusqueda `json:"items"`
		} `json:"section"`
	} `json:"data"`
	Meta struct {
		NextPage string `json:"next_page"`
	} `json:"meta"`
}

type bandera struct {
	Flag bool `json:"flag"`
}

type articuloBusqueda struct {
	Title   string `json:"title"`
	WebSlug string `json:"web_slug"`
	Price   struct {
		Amount   float64 `json:"amount"`
		Currency string  `json:"currency"`
	} `json:"price"`
	Images []struct {
		URLs struct {
			Small string `json:"small"`
		} `json:"urls"`
	} `json:"images"`
	Reserved bandera `json:"reserved"`
	Shipping struct {
		ItemIsShippable    bool `json:"item_is_shippable"`
		UserAllowsShipping bool `json:"user_allows_shipping"`
	} `json:"shipping"`
	HasWarranty bandera `json:"has_warranty"`
	Bump        struct {
		Type string `json:"type"`
	} `json:"bump"`
	Location struct {
		City      string   `json:"city"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
	} `json:"location"`
	// CreatedAt is in milliseconds. It is what Wallapop sorts "newest" by:
	// in 110 results sorted that way it was never out of order, while
	// modified_at was 27 times.
	CreatedAt int64 `json:"created_at"`
}

// consulta is everything that makes a search, all of it carried by its
// links: the words, the order, the filters, the location and the radius.
type consulta struct {
	palabras string
	// orden is the key of one of ordenes.
	orden   string
	filtros url.Values
	lugar   ubicacion
	radio   int
}

// enlace links the search: without a key, a new one; with a key, page n of
// it as wowpop remembers it.
func (c consulta) enlace(clave string, n int) string {
	return "/search?" + c.valores(clave, n).Encode()
}

func (c consulta) valores(clave string, n int) url.Values {
	q := url.Values{"keywords": {c.palabras}}
	for k, v := range c.filtros {
		q[k] = v
	}
	if c.orden != "" {
		q.Set("orden", c.orden)
	}
	if c.lugar.Valor != "" {
		q.Set("ubicacion", c.lugar.Valor)
	}
	if c.radio > 0 {
		q.Set("distance_in_km", strconv.Itoa(c.radio))
	}
	if clave != "" {
		q.Set("b", clave)
		q.Set("p", strconv.Itoa(n))
	}
	return q
}

// huella is what the search is for the store of pages: the same words with
// other filters, from another place or with another radius are another
// search. The order is checked apart.
func (c consulta) huella() string {
	return c.palabras + "\n" + c.filtros.Encode() + "\n" + c.lugar.Valor + "\n" + strconv.Itoa(c.radio)
}

// campoOculto is a hidden form field: forms that change one part of a
// search carry the rest this way.
type campoOculto struct{ Nombre, Valor string }

func camposOcultos(q url.Values) []campoOculto {
	var campos []campoOculto
	for k, vs := range q {
		for _, v := range vs {
			campos = append(campos, campoOculto{k, v})
		}
	}
	sort.Slice(campos, func(i, j int) bool { return campos[i].Nombre < campos[j].Nombre })
	return campos
}

// resultadosBusqueda is what the search template shows.
type resultadosBusqueda struct {
	Palabras string
	// Filtros is the fold-out filters form, Ubicacion the location one.
	Filtros   *vistaFiltros
	Ubicacion *vistaUbicacion
	Ordenes   []opcionOrden
	Articulos []tarjeta
	// Todos says these are all the results, sorted by wowpop.
	Todos bool
	Paginacion
}

// Paginacion is the numbered page links, shown once there is more than one;
// Anterior and Siguiente are empty on the first and last pages. Searches and
// sellers' items share it, and the "paginas" template.
type Paginacion struct {
	Paginas             []enlacePagina
	Anterior, Siguiente string
}

type enlacePagina struct {
	Numero int
	Enlace string
	// Activa is the page being shown; Hueco stands for the pages left out
	// between distant numbers.
	Activa, Hueco bool
}

type opcionOrden struct {
	Nombre, Enlace string
	Activa         bool
}

type tarjeta struct {
	Titulo, Enlace, Foto, Precio, Ciudad string
	// Destacado means the seller paid to push the listing up the results:
	// it is shown, so nobody takes it for the most relevant one.
	Reservado, Envio, Garantia, Destacado bool
}

func paginaBusqueda(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	palabras := strings.Join(strings.Fields(q.Get("keywords")), " ")
	if palabras == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if utf8.RuneCountInString(palabras) > limitePalabras {
		renderizar(w, http.StatusBadRequest, "error", datosPagina{
			Titulo:   "Búsqueda demasiado larga",
			Mensaje:  "Prueba con menos palabras.",
			Consulta: palabras,
		})
		return
	}
	c := consulta{palabras: palabras, orden: ordenDe(q.Get("orden")).clave, filtros: leerFiltros(q)}
	texto := q.Get("ubicacion")
	// The location form chooses between the text box and the IP.
	if q.Has("panel") && q.Get("modo") == "ip" {
		texto = "ip"
	}
	lugar, opciones, mas, hallada := resolverUbicacion(texto)
	if !hallada {
		c.radio = leerRadio(q.Get("distance_in_km"))
		elegirUbicacion(w, c, strings.Join(strings.Fields(texto), " "), opciones, mas)
		return
	}
	c.lugar = lugar
	if lugar.Elegida() {
		c.radio = leerRadio(q.Get("distance_in_km"))
	} else if c.orden == ordenCercanos {
		c.orden = ""
	}
	// The forms send every box, empty or not, and a location may be typed
	// by hand: go to the clean address of what they ask for, a new search.
	if q.Has("panel") || q.Get("ubicacion") != lugar.Valor {
		wallapop.podarSubcategoria(c.filtros)
		http.Redirect(w, r, c.enlace("", 0), http.StatusSeeOther)
		return
	}
	orden := ordenDe(c.orden)

	// A known search opens the page asked for; anything else is a new
	// search, from its first page.
	clave, n := q.Get("b"), 1
	if v, err := strconv.Atoi(q.Get("p")); err == nil {
		n = v
	}
	token, id, conocida := "", "", false
	if reClave.MatchString(clave) {
		token, id, _, conocida = busquedas.pagina(clave, c.huella(), c.orden, n)
	}
	if !conocida {
		if clave != "" && n > 1 {
			resultadosCaducados(w, c)
			return
		}
		n = 1
		clave, id = busquedas.crear(c.huella(), c.orden, nuevoUUID())
	}
	// A sorted page may take several requests; the context stays within
	// the server's 30 s to write the answer.
	ctx, cancelar := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancelar()
	ctx, reg, recargada := paraPagina(r, ctx)
	pagina, err := buscarPagina(ctx, c, orden, id, token, n, clave)
	switch {
	case errors.Is(err, errCaducada):
		resultadosCaducados(w, c)
		return
	case falloContenido(w, err, palabras):
		return
	case err != nil:
		log.Printf("search: %v", err)
		errorWallapop(w, palabras)
		return
	}

	vista := &resultadosBusqueda{
		Palabras:  palabras,
		Filtros:   panelFiltros(ctx, c),
		Ubicacion: panelUbicacion(c),
	}
	for _, o := range ordenes {
		if o.clave == ordenCercanos && !c.lugar.Elegida() {
			continue
		}
		otra := c
		otra.orden = o.clave
		vista.Ordenes = append(vista.Ordenes, opcionOrden{
			Nombre: o.nombre,
			Enlace: otra.enlace("", 0),
			Activa: o.clave == c.orden,
		})
	}
	for _, a := range pagina.articulos {
		vista.Articulos = append(vista.Articulos, nuevaTarjeta(a))
	}
	total := busquedas.conocidas(clave)
	switch {
	case pagina.local:
		vista.Todos, total = true, 1
	case pagina.siguiente != "":
		// Even an empty page has a next one while Wallapop says so.
		total = busquedas.anotar(clave, n, pagina.siguiente)
	}
	vista.Paginacion = paginar(n, total, func(i int) string { return c.enlace(clave, i) })

	titulo := "«" + palabras + "»"
	if n > 1 {
		titulo += " · página " + strconv.Itoa(n)
	}
	cachePrivada(w, vidaBusquedas, recargada)
	renderizar(w, http.StatusOK, "busqueda", datosPagina{
		Titulo:     titulo,
		Consulta:   palabras,
		Ocultos:    ocultosCabecera(c),
		Resultados: vista,
		Frescura:   frescuraDe(reg, c.enlace(clave, n)),
	})
}

// Sorted orders. By relevance, each next_page of Wallapop is 40 more
// results. Sorted any other way it is the next band of the sort key: one
// euro of price, one day of "newest". Bands are often empty, so a page per
// band shows empty pages, and for uncommon searches nothing at all. Two
// things fix it, measured on an uncommon search (13 results) and a common
// one (hundreds):
//
//   - Small result sets are asked for by relevance and sorted by wowpop:
//     the uncommon search came whole in one request by relevance, while
//     sorted it took 16 requests or more of bands holding 0 or 1 item.
//   - Big ones keep Wallapop's order, and a page gathers bands until it has
//     as many results as a page by relevance, within a cap of requests.
const (
	// paginasLocales is how many pages by relevance are asked for first:
	// when the results end within them (up to about 80), they are sorted
	// by wowpop and shown together, for at most two requests. A big search
	// pays them once: it is then remembered as big.
	paginasLocales = 2
	// minArticulos is what a page of a sorted order gathers: a page by
	// relevance. Bands are never split, so a page may hold more.
	minArticulos = 40
	// maxFranjas caps the bands asked for one page: what the first page of
	// "Más caros" needed for the common search, the most measured.
	maxFranjas = 8
)

// errCaducada is a later page whose token Wallapop no longer takes.
var errCaducada = errors.New("the page token has expired")

// paginaWallapop is what a page of wowpop shows. siguiente opens the next
// one, empty at the end; local says these are all the results, sorted by
// wowpop.
type paginaWallapop struct {
	articulos []articuloBusqueda
	siguiente string
	local     bool
}

// buscarPagina gets page n of a search: from its start for page 1, from
// token for later ones.
func buscarPagina(ctx context.Context, c consulta, orden struct{ clave, nombre, api string }, id, token string, n int, clave string) (paginaWallapop, error) {
	if orden.clave != "" && n == 1 && !busquedas.esGrande(clave) && ordenableAqui(c, orden.clave) {
		articulos, todos, err := pedirFranjas(ctx, wallapop.urlBusquedaID(c.palabras, ordenes[0].api, nuevoUUID(), c.lugar.Punto, c.radio, c.filtros), paginasLocales, math.MaxInt, false)
		if err != nil {
			return paginaWallapop{}, err
		}
		if todos.siguiente == "" {
			ordenarAqui(articulos, c, orden.clave)
			return paginaWallapop{articulos: articulos, local: true}, nil
		}
		busquedas.marcarGrande(clave)
	}

	direccion := wallapop.urlBusquedaID(c.palabras, orden.api, id, c.lugar.Punto, c.radio, c.filtros)
	if n > 1 {
		direccion = wallapop.urlSiguiente(token)
	}
	limite, minimo := 1, 0
	if orden.clave != "" {
		limite, minimo = maxFranjas, minArticulos
	}
	articulos, p, err := pedirFranjas(ctx, direccion, limite, minimo, n > 1)
	p.articulos = articulos
	return p, err
}

// pedirFranjas asks for a page and the ones after it, up to limite
// requests, until it has minimo results or there are no more. It returns
// them together with the token of the next. With caduca, a 4xx on the
// first request means its token has expired.
func pedirFranjas(ctx context.Context, direccion string, limite, minimo int, caduca bool) ([]articuloBusqueda, paginaWallapop, error) {
	var articulos []articuloBusqueda
	// pendiente is the token of the band being asked for: if it fails
	// after others came, the next page starts again from it.
	pendiente := ""
	for i := 0; i < limite; i++ {
		res, err := wallapop.pedirJSON(ctx, direccion)
		var datos respuestaBusqueda
		if err == nil && res.Estado == http.StatusOK {
			err = json.Unmarshal(res.Cuerpo, &datos)
		}
		switch {
		case err != nil && i > 0:
			// What came so far is still good; the next page tries again.
			log.Printf("search band: %v", err)
			return articulos, paginaWallapop{siguiente: pendiente}, nil
		case err != nil:
			return nil, paginaWallapop{}, err
		case res.Estado >= 400 && res.Estado < 500 && caduca && i == 0:
			// The usual reason is a token older than a day.
			return nil, paginaWallapop{}, errCaducada
		case res.Estado != http.StatusOK && i > 0:
			log.Printf("search band: Wallapop answered %d", res.Estado)
			return articulos, paginaWallapop{siguiente: pendiente}, nil
		case res.Estado != http.StatusOK:
			return nil, paginaWallapop{}, errEstado(res.Estado)
		}
		articulos = append(articulos, datos.Data.Section.Items...)
		t := datos.Meta.NextPage
		if t == "" || !tokenValido(t) {
			return articulos, paginaWallapop{}, nil
		}
		if len(articulos) >= minimo || i == limite-1 {
			return articulos, paginaWallapop{siguiente: t}, nil
		}
		direccion, pendiente = wallapop.urlSiguiente(t), t
	}
	return articulos, paginaWallapop{}, nil
}

// ordenableAqui says wowpop can sort the results itself: by distance only
// from a known point, not from the instance's IP.
func ordenableAqui(c consulta, orden string) bool {
	return orden != ordenCercanos || c.lugar.Punto != nil
}

// ordenarAqui sorts results the way Wallapop's order would. Ties keep
// their order by relevance.
func ordenarAqui(a []articuloBusqueda, c consulta, orden string) {
	distancia := func(x articuloBusqueda) float64 {
		if x.Location.Latitude == nil || x.Location.Longitude == nil || c.lugar.Punto == nil {
			return math.Inf(1)
		}
		return distanciaKm(*c.lugar.Punto, punto{*x.Location.Latitude, *x.Location.Longitude})
	}
	menor := map[string]func(x, y articuloBusqueda) bool{
		"baratos":     func(x, y articuloBusqueda) bool { return x.Price.Amount < y.Price.Amount },
		"caros":       func(x, y articuloBusqueda) bool { return x.Price.Amount > y.Price.Amount },
		"nuevos":      func(x, y articuloBusqueda) bool { return x.CreatedAt > y.CreatedAt },
		ordenCercanos: func(x, y articuloBusqueda) bool { return distancia(x) < distancia(y) },
	}[orden]
	if menor != nil {
		sort.SliceStable(a, func(i, j int) bool { return menor(a[i], a[j]) })
	}
}

// ocultosCabecera keeps the location and the radius when a new search is
// typed in the header box.
func ocultosCabecera(c consulta) []campoOculto {
	q := consulta{lugar: c.lugar, radio: c.radio}.valores("", 0)
	q.Del("keywords")
	return camposOcultos(q)
}

// vistaUbicacion is what the location form shows. Valor fills the text
// box with the chosen place; Ocultos carries the rest of the search, and
// Quitar is the same search from the default point.
type vistaUbicacion struct {
	Nombre, Valor   string
	Elegida, PorIP  bool
	Radio, MaxRadio int
	Ocultos         []campoOculto
	Quitar          string
}

func panelUbicacion(c consulta) *vistaUbicacion {
	v := &vistaUbicacion{
		Nombre:   c.lugar.Nombre,
		Elegida:  c.lugar.Elegida(),
		PorIP:    c.lugar.Valor == "ip",
		Radio:    c.radio,
		MaxRadio: maxRadio,
	}
	if v.Elegida && !v.PorIP {
		v.Valor = c.lugar.Valor
	}
	resto := consulta{palabras: c.palabras, orden: c.orden, filtros: c.filtros}
	v.Ocultos = camposOcultos(resto.valores("", 0))
	if resto.orden == ordenCercanos {
		resto.orden = ""
	}
	v.Quitar = resto.enlace("", 0)
	return v
}

// eleccionLugar is the page that lists the places a typed text may mean.
type eleccionLugar struct {
	Texto    string
	Opciones []opcionLugar
	Mas      bool
}

type opcionLugar struct{ Nombre, Enlace string }

// elegirUbicacion answers a location that is not one place: a list to
// choose from when several match, a page saying so when none does.
func elegirUbicacion(w http.ResponseWriter, c consulta, texto string, opciones []ubicacion, mas bool) {
	sinLugar := c
	sinLugar.radio = 0
	if sinLugar.orden == ordenCercanos {
		sinLugar.orden = ""
	}
	if len(opciones) == 0 {
		renderizar(w, http.StatusNotFound, "error", datosPagina{
			Titulo:   "Lugar no encontrado",
			Mensaje:  "No encuentro «" + texto + "». Prueba con el nombre del pueblo, con «pueblo, provincia», con el código postal o con unas coordenadas.",
			Consulta: c.palabras,
			Volver:   sinLugar.enlace("", 0),
		})
		return
	}
	e := &eleccionLugar{Texto: texto, Mas: mas}
	for _, o := range opciones {
		con := c
		con.lugar = o
		e.Opciones = append(e.Opciones, opcionLugar{Nombre: o.Nombre, Enlace: con.enlace("", 0)})
	}
	renderizar(w, http.StatusOK, "lugares", datosPagina{
		Titulo:   "¿Qué «" + texto + "»?",
		Consulta: c.palabras,
		Lugares:  e,
		Volver:   sinLugar.enlace("", 0),
	})
}

// paginar makes the page links for page n of total known pages, enlace
// being the address of each: always the first and the last, and two on each
// side of the current one.
func paginar(n, total int, enlace func(int) string) Paginacion {
	var p Paginacion
	if total <= 1 {
		return p
	}
	if n > 1 {
		p.Anterior = enlace(n - 1)
	}
	if n < total {
		p.Siguiente = enlace(n + 1)
	}
	for i := 1; i <= total; i++ {
		switch {
		case i == 1 || i == total || (i >= n-2 && i <= n+2):
			p.Paginas = append(p.Paginas, enlacePagina{Numero: i, Enlace: enlace(i), Activa: i == n})
		case len(p.Paginas) > 0 && !p.Paginas[len(p.Paginas)-1].Hueco:
			p.Paginas = append(p.Paginas, enlacePagina{Hueco: true})
		}
	}
	return p
}

func resultadosCaducados(w http.ResponseWriter, c consulta) {
	renderizar(w, http.StatusGone, "error", datosPagina{
		Titulo:   "Resultados caducados",
		Mensaje:  "Esta página de resultados ha caducado. Vuelve a buscar para verla al día.",
		Consulta: c.palabras,
		Ocultos:  ocultosCabecera(c),
		Volver:   c.enlace("", 0),
	})
}

func errorWallapop(w http.ResponseWriter, palabras string) {
	renderizar(w, http.StatusBadGateway, "error", datosPagina{
		Titulo:   "Wallapop no responde",
		Mensaje:  "No se ha podido buscar en Wallapop ahora mismo. Prueba de nuevo en un rato.",
		Consulta: palabras,
	})
}

// ordenDe is the order with that key, relevance if there is none.
func ordenDe(clave string) struct{ clave, nombre, api string } {
	for _, o := range ordenes {
		if o.clave == clave {
			return o
		}
	}
	return ordenes[0]
}

func nuevaTarjeta(a articuloBusqueda) tarjeta {
	t := tarjeta{
		Titulo:    a.Title,
		Precio:    formatearPrecio(a.Price.Amount, a.Price.Currency),
		Ciudad:    a.Location.City,
		Reservado: a.Reserved.Flag,
		Envio:     a.Shipping.ItemIsShippable && a.Shipping.UserAllowsShipping,
		Garantia:  a.HasWarranty.Flag,
		Destacado: a.Bump.Type != "" && a.Bump.Type != "none",
	}
	if reSlug.MatchString(a.WebSlug) {
		t.Enlace = "/item/" + a.WebSlug
	}
	if len(a.Images) > 0 {
		t.Foto = rutaFoto(a.Images[0].URLs.Small, "W320")
	}
	return t
}

// maxPrecio bounds what formatearPrecio writes: far above any real price,
// and far below where counting cents would overflow an int64.
const maxPrecio = 1e12

// formatearPrecio writes a price the Spanish way: 1.250 €, 12,99 €. Whole
// amounts go without decimals, as on the website.
func formatearPrecio(cantidad float64, moneda string) string {
	if math.IsNaN(cantidad) || cantidad < 0 || cantidad > maxPrecio {
		return ""
	}
	centimos := int64(math.Round(cantidad * 100))
	entero := strconv.FormatInt(centimos/100, 10)
	for i := len(entero) - 3; i > 0; i -= 3 {
		entero = entero[:i] + "." + entero[i:]
	}
	if c := centimos % 100; c != 0 {
		entero += "," + strconv.FormatInt(100+c, 10)[1:]
	}
	simbolo := moneda
	if moneda == "EUR" || moneda == "" {
		simbolo = "€"
	}
	return entero + "\u00a0" + simbolo
}
