package main

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// /search?keywords=…[&orden=…][&b=…&p=…] shows a page of results as cards.
// Without b it is a new search; with it, page p of a search wowpop remembers
// (see paginacion.go).

// limitePalabras is well above any real search; longer ones are refused
// rather than cut, so the results always match what was typed.
const limitePalabras = 120

// ordenes are the orders offered, in the website's order_by values. Nearest
// first is left out until the location can be chosen.
var ordenes = []struct{ clave, nombre, api string }{
	{"", "Relevancia", "most_relevance"},
	{"nuevos", "Más nuevos", "newest"},
	{"baratos", "Más baratos", "price_low_to_high"},
	{"caros", "Más caros", "price_high_to_low"},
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

// What wowpop reads from a search answer. Fields it does not show, such as
// the seller's coordinates, are not even decoded.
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
		City string `json:"city"`
	} `json:"location"`
}

// resultadosBusqueda is what the search template shows.
type resultadosBusqueda struct {
	Palabras string
	// Filtros is the fold-out filters form.
	Filtros   *vistaFiltros
	Ordenes   []opcionOrden
	Articulos []tarjeta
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
	orden := ordenDe(q.Get("orden"))
	filtros := leerFiltros(q)
	// The filters form sends every box, empty or not: go to the clean
	// address of what it asks for, a new search.
	if q.Has("panel") {
		wallapop.podarSubcategoria(filtros)
		http.Redirect(w, r, enlaceBusqueda(palabras, orden.clave, filtros, "", 0), http.StatusSeeOther)
		return
	}
	// What the search is, for the store of pages: the same words with other
	// filters are another search.
	huella := palabras + "\n" + filtros.Encode()

	// A known search opens the page asked for; anything else is a new
	// search, from its first page.
	clave, n := q.Get("b"), 1
	if v, err := strconv.Atoi(q.Get("p")); err == nil {
		n = v
	}
	token, id, conocida := "", "", false
	if reClave.MatchString(clave) {
		token, id, _, conocida = busquedas.pagina(clave, huella, orden.clave, n)
	}
	if !conocida {
		if clave != "" && n > 1 {
			resultadosCaducados(w, palabras, orden.clave, filtros)
			return
		}
		n, id = 1, nuevoUUID()
		clave = busquedas.crear(huella, orden.clave, id)
	}
	direccion := wallapop.urlBusquedaID(palabras, orden.api, id, latitudPorDefecto, longitudPorDefecto, filtros)
	if n > 1 {
		direccion = wallapop.urlSiguiente(token)
	}

	ctx, cancelar := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancelar()
	res, err := wallapop.pedirJSON(ctx, direccion)
	var datos respuestaBusqueda
	if err == nil && res.Estado == http.StatusOK {
		err = json.Unmarshal(res.Cuerpo, &datos)
	}
	switch {
	case err != nil:
		log.Printf("search: %v", err)
		errorWallapop(w, palabras)
		return
	case n > 1 && res.Estado >= 400 && res.Estado < 500:
		// The usual reason is a token older than a day.
		resultadosCaducados(w, palabras, orden.clave, filtros)
		return
	case res.Estado != http.StatusOK:
		log.Printf("search: Wallapop answered %d", res.Estado)
		errorWallapop(w, palabras)
		return
	}

	vista := &resultadosBusqueda{
		Palabras: palabras,
		Filtros:  panelFiltros(ctx, palabras, orden.clave, filtros),
	}
	for _, o := range ordenes {
		vista.Ordenes = append(vista.Ordenes, opcionOrden{
			Nombre: o.nombre,
			Enlace: enlaceBusqueda(palabras, o.clave, filtros, "", 0),
			Activa: o.clave == orden.clave,
		})
	}
	for _, a := range datos.Data.Section.Items {
		vista.Articulos = append(vista.Articulos, nuevaTarjeta(a))
	}
	total := busquedas.conocidas(clave)
	if t := datos.Meta.NextPage; t != "" && len(vista.Articulos) > 0 && tokenValido(t) {
		total = busquedas.anotar(clave, n, t)
	}
	vista.Paginacion = paginar(n, total, func(i int) string { return enlaceBusqueda(palabras, orden.clave, filtros, clave, i) })

	titulo := "«" + palabras + "»"
	if n > 1 {
		titulo += " · página " + strconv.Itoa(n)
	}
	renderizar(w, http.StatusOK, "busqueda", datosPagina{
		Titulo:     titulo,
		Consulta:   palabras,
		Resultados: vista,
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

func resultadosCaducados(w http.ResponseWriter, palabras, orden string, filtros url.Values) {
	renderizar(w, http.StatusGone, "error", datosPagina{
		Titulo:   "Resultados caducados",
		Mensaje:  "Esta página de resultados ha caducado. Vuelve a buscar para verla al día.",
		Consulta: palabras,
		Volver:   enlaceBusqueda(palabras, orden, filtros, "", 0),
	})
}

func errorWallapop(w http.ResponseWriter, palabras string) {
	renderizar(w, http.StatusBadGateway, "error", datosPagina{
		Titulo:   "Wallapop no responde",
		Mensaje:  "No se ha podido buscar en Wallapop ahora mismo. Prueba de nuevo en un rato.",
		Consulta: palabras,
	})
}

// enlaceBusqueda links a search in an order, with its filters and, with a
// key, one of its pages; without a key, a new search.
func enlaceBusqueda(palabras, orden string, filtros url.Values, clave string, n int) string {
	return "/search?" + consultaBusqueda(palabras, orden, filtros, clave, n).Encode()
}

func consultaBusqueda(palabras, orden string, filtros url.Values, clave string, n int) url.Values {
	q := url.Values{"keywords": {palabras}}
	for k, v := range filtros {
		q[k] = v
	}
	if orden != "" {
		q.Set("orden", orden)
	}
	if clave != "" {
		q.Set("b", clave)
		q.Set("p", strconv.Itoa(n))
	}
	return q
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
	if a.WebSlug != "" {
		t.Enlace = "/item/" + url.PathEscape(a.WebSlug)
	}
	if len(a.Images) > 0 {
		t.Foto = rutaFoto(a.Images[0].URLs.Small, "W320")
	}
	return t
}

// formatearPrecio writes a price the Spanish way: 1.250 €, 12,99 €. Whole
// amounts go without decimals, as on the website.
func formatearPrecio(cantidad float64, moneda string) string {
	if math.IsNaN(cantidad) || math.IsInf(cantidad, 0) || cantidad < 0 {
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
