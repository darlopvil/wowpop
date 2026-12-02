package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// filtrosDePrueba is a trimmed real filter list for a search inside
// Tecnología, with every kind of filter: some wowpop shows and some it
// leaves out (location, and the brand list loaded as you type).
const filtrosDePrueba = `{"selected_filters":[{"id":"category_id","value_type":"single","value":{"value":"24200"}}],
"filter_sections":[
 {"filters":[{"type":"tree","type_data":{"selected_id":"24200"},"search_params":{"root_param":{"param_key":"category_id"},"node_param":{"param_key":"subcategory_ids"}},"id":"category","title":"Categoría"}]},
 {"filters":[
  {"type":"location","type_data":{"latitude":40.4165,"longitude":-3.70256},"search_params":{"distance_param":{"param_key":"distance_in_km"}},"id":"location","title":"Ubicación"},
  {"type":"toggle","type_data":{"label":"Envío"},"search_params":{"toggle_param":{"param_key":"is_shippable"}},"id":"is_shippable","title":"Opciones de envío"},
  {"type":"list","type_data":{"source":"local","source_data":{"options_structure":"plain","options_data":{"options":[
    {"id":"today","title":"Hoy"},{"id":"lastWeek","title":"Últimos 7 días"},{"id":"lastMonth","title":"Últimos 30 días"}]}},"selection":"single"},
   "search_params":{"list_param":{"param_key":"time_filter"}},"id":"time_filter","title":"Fecha de publicación"}]},
 {"filters":[
  {"type":"slider","type_data":{"unit":"EUR"},"search_params":{"min_param":{"param_key":"min_sale_price"},"max_param":{"param_key":"max_sale_price"}},"id":"price","title":"Precio"},
  {"type":"list","type_data":{"source":"local","source_data":{"options_data":{"options":[
    {"id":"new","title":"Nuevo","description":"Nunca se ha usado"},{"id":"good","title":"En buen estado"}]}},"selection":"multi"},
   "search_params":{"list_param":{"param_key":"condition"}},"id":"condition","title":"Estado"},
  {"type":"list","type_data":{"source":"remote","source_data":{"url":"search/filters/brand"},"selection":"multi"},"search_params":{"list_param":{"param_key":"brand"}},"id":"brand","title":"Marca"},
  {"type":"toggle","type_data":{"label":"Incluye al menos 1 año de garantía"},"search_params":{"toggle_param":{"param_key":"has_warranty"}},"id":"has_warranty","title":"Garantía incluida"},
  {"type":"list","type_data":{"source":"local","source_data":{"options_data":{"options":[{"id":"black","title":"Negro","icon":"https://catalog-assets-cdn.wallapop.com/icon_color_black"}]}},"selection":"multi"},
   "search_params":{"list_param":{"param_key":"color"}},"id":"color","title":"Color"},
  {"type":"list","type_data":{"source":"local","source_data":{"options_data":{"options":[{"id":"x","title":"X"}]}},"selection":"multi"},
   "search_params":{"list_param":{"param_key":"unknown_param"}},"id":"raro","title":"Raro"}]}]}`

const categoriasDePrueba = `{"categories":[
 {"id":100,"name":"Coches","subcategories":[]},
 {"id":24200,"name":"Tecnología y electrónica","subcategories":[
   {"id":24201,"name":"Telefonía","subcategories":[{"id":9447,"name":"Smartphones","subcategories":[]}]},
   {"id":24203,"name":"Gaming","subcategories":[]}]}]}`

// filtrosEnAPI is a fake API for search pages with their filters: a search
// answers respuestaDePrueba and records its query, and the filter list and
// the category tree answer the test data and count their requests.
type apiFiltros struct {
	busquedas        []url.Values
	consultasFiltros []url.Values
	arboles, listas  int
	fallanFiltros    bool
}

func filtrosEnAPI(t *testing.T) *apiFiltros {
	t.Helper()
	a := &apiFiltros{}
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/search/section":
			a.busquedas = append(a.busquedas, r.URL.Query())
			_, _ = w.Write([]byte(respuestaDePrueba))
		case "/api/v3/search/filters/regular-filters":
			a.listas++
			a.consultasFiltros = append(a.consultasFiltros, r.URL.Query())
			if a.fallanFiltros {
				// Not a 5xx, which would make wowpop back off.
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(filtrosDePrueba))
		case "/api/v3/categories":
			a.arboles++
			_, _ = w.Write([]byte(categoriasDePrueba))
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}, nil)
	return a
}

func TestOnlyKnownFiltersWithValidValuesAreKept(t *testing.T) {
	q, _ := url.ParseQuery("condition=new&condition=good&condition=new&is_shippable=true&has_warranty=yes" +
		"&min_sale_price=10&max_sale_price=abc&category_id=24200&subcategory_ids=9447,10088&color=black,blue" +
		"&time_filter=lastWeek&brand=Apple&latitude=1&keywords=x&orden=caros&b=x&unknown=1&color=red%3Bdrop")
	got := leerFiltros(q)
	want := url.Values{
		"condition": {"good,new"}, "is_shippable": {"true"}, "min_sale_price": {"10"},
		"category_id": {"24200"}, "subcategory_ids": {"10088,9447"}, "time_filter": {"lastWeek"},
	}
	if got.Encode() != want.Encode() {
		t.Errorf("got %s\nwant %s", got.Encode(), want.Encode())
	}
}

func TestSearchesPassTheFiltersOnToWallapop(t *testing.T) {
	a := filtrosEnAPI(t)
	html := pedirRuta(t, "/search?keywords=iphone&condition=new&condition=good&is_shippable=true&min_sale_price=100&max_sale_price=300&brand=Apple&distance_in_km=1").Body.String()
	q := a.busquedas[0]
	for clave, valor := range map[string]string{"condition": "good,new", "is_shippable": "true", "min_sale_price": "100", "max_sale_price": "300", "keywords": "iphone"} {
		if q.Get(clave) != valor {
			t.Errorf("%s = %q, want %q", clave, q.Get(clave), valor)
		}
	}
	for _, clave := range []string{"brand", "distance_in_km"} {
		if q.Has(clave) {
			t.Errorf("%s must not be passed on", clave)
		}
	}
	for _, texto := range []string{
		`<summary class="orden orden-filtros orden-filtros-activos">Filtros · 3</summary>`,
		`<a class="orden quitar-filtros" href="/search?keywords=iphone">Quitar filtros</a>`,
		`href="/search?condition=good%2Cnew&amp;is_shippable=true&amp;keywords=iphone&amp;max_sale_price=300&amp;min_sale_price=100&amp;orden=caros">Más caros</a>`,
	} {
		if !strings.Contains(html, texto) {
			t.Errorf("missing %s", texto)
		}
	}
}

func TestASearchWithoutFiltersOffersThem(t *testing.T) {
	filtrosEnAPI(t)
	html := pedirRuta(t, "/search?keywords=iphone").Body.String()
	if !strings.Contains(html, `<summary class="orden orden-filtros">Filtros</summary>`) || strings.Contains(html, "Quitar filtros") {
		t.Error("the filters button")
	}
}

func TestTheFiltersFormGoesToACleanAddress(t *testing.T) {
	a := filtrosEnAPI(t)
	w := pedirRuta(t, "/search?keywords=iphone+13&orden=baratos&panel=1&category_id=&subcategory_ids=&time_filter=&min_sale_price=&max_sale_price=200&condition=new&brand=x")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/search?condition=new&keywords=iphone+13&max_sale_price=200&orden=baratos" {
		t.Fatalf("got %d to %q", w.Code, w.Header().Get("Location"))
	}
	if len(a.busquedas)+a.listas+a.arboles != 0 {
		t.Error("the redirect itself asks Wallapop nothing")
	}
}

func TestFilteredSearchesHaveTheirOwnPages(t *testing.T) {
	recibidas := paginasDePrueba(t)
	clave := claveDe(t, pedirRuta(t, "/search?keywords=x&is_shippable=true").Body.String())
	antes := len(*recibidas)
	if w := pedirRuta(t, "/search?keywords=x&b="+clave+"&p=2"); w.Code != http.StatusGone || len(*recibidas) != antes {
		t.Errorf("the key of a filtered search opened the unfiltered one: %d", w.Code)
	}
	w := pedirRuta(t, "/search?keywords=x&is_shippable=true&b="+clave+"&p=2")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `is_shippable=true&amp;keywords=x&amp;p=3" rel="next"`) {
		t.Errorf("page 2 of the filtered search: %d", w.Code)
	}
}

func TestTheFiltersFormShowsWhatWallapopOffers(t *testing.T) {
	a := filtrosEnAPI(t)
	w := pedirRuta(t, "/search?keywords=iphone+13&orden=baratos&category_id=24200&subcategory_ids=9447&condition=new&time_filter=lastWeek&min_sale_price=50&is_shippable=true")
	html := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("got %d", w.Code)
	}
	for _, texto := range []string{
		`<details class="panel-filtros">`,
		`<form class="formulario-filtros cristal" action="/search" method="get">`,
		`<input type="hidden" name="keywords" value="iphone 13">`,
		`<input type="hidden" name="orden" value="baratos">`,
		`<input type="hidden" name="panel" value="1">`,
		`<option value="24200" selected>Tecnología y electrónica</option>`,
		`<option value="100">Coches</option>`,
		`<option value="9447" selected>· Smartphones</option>`,
		`<option value="24201">Telefonía</option>`,
		`name="is_shippable" value="true" checked> Envío`,
		`<input type="radio" name="time_filter" value=""> Cualquiera`,
		`name="time_filter" value="lastWeek" checked> Últimos 7 días`,
		`name="min_sale_price" value="50"`,
		`name="max_sale_price" value=""`,
		`title="Nunca se ha usado"><input type="checkbox" name="condition" value="new" checked> Nuevo`,
		`<input type="checkbox" name="condition" value="good"> En buen estado`,
		`name="has_warranty" value="true"> Incluye al menos 1 año de garantía`,
		`name="color" value="black"> Negro`,
		`Filtros · 5`,
	} {
		if !strings.Contains(html, texto) {
			t.Errorf("missing %s", texto)
		}
	}
	for _, prohibido := range []string{"Ubicación", "Marca", `name="brand"`, "unknown_param", "catalog-assets", "formaction"} {
		if strings.Contains(panelDeFiltros(t, html), prohibido) {
			t.Errorf("the page contains %q", prohibido)
		}
	}
	q := a.consultasFiltros[0]
	if q.Get("keywords") != "iphone 13" || q.Get("category_id") != "24200" || q.Get("subcategory_ids") != "9447" || q.Has("condition") {
		t.Errorf("filter list asked with %v", q)
	}
}

// panelDeFiltros is the filters form alone, without the location form next
// to it, which has its own "Ubicación" and carries the filters as hidden
// fields.
func panelDeFiltros(t *testing.T, html string) string {
	t.Helper()
	inicio := strings.Index(html, `<details class="panel-filtros">`)
	if inicio < 0 {
		t.Fatal("no filters form")
	}
	fin := strings.Index(html[inicio:], "</details>")
	return html[inicio : inicio+fin]
}

func TestFilterListsAndTheTreeAreAskedForOnceADay(t *testing.T) {
	a := filtrosEnAPI(t)
	for _, ruta := range []string{"/search?keywords=x", "/search?keywords=y", "/search?keywords=x&orden=caros", "/search?keywords=x&category_id=24200", "/search?keywords=z&category_id=24200&is_shippable=true"} {
		if w := pedirRuta(t, ruta); w.Code != http.StatusOK {
			t.Fatalf("%s: %d", ruta, w.Code)
		}
	}
	// Five searches; the sorted one first asks by relevance, which the
	// cache already has. The bands after each start do not count.
	inicios := 0
	for _, q := range a.busquedas {
		if !q.Has("next_page") {
			inicios++
		}
	}
	if a.arboles != 1 || a.listas != 2 || inicios != 5 {
		t.Errorf("tree %d times, filter lists %d (one per category), searches %d", a.arboles, a.listas, inicios)
	}
}

func TestASubcategoryOfAnotherCategoryIsIgnored(t *testing.T) {
	filtrosEnAPI(t)
	html := panelDeFiltros(t, pedirRuta(t, "/search?keywords=x&category_id=100&subcategory_ids=9447").Body.String())
	if strings.Contains(html, "Smartphones") || strings.Contains(html, `name="subcategory_ids"`) {
		t.Error("Coches has no subcategories")
	}
	if !strings.Contains(html, "Cada categoría tiene sus propios filtros") {
		t.Error("a category without subcategories says how to see its filters")
	}
}

func TestSearchesWorkWhenTheFiltersCannotBeHad(t *testing.T) {
	a := filtrosEnAPI(t)
	a.fallanFiltros = true
	w := pedirRuta(t, "/search?keywords=x")
	html := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(html, "Nintendo Game Boy") || !strings.Contains(html, "Wallapop no da el resto de filtros") || !strings.Contains(html, `name="category_id"`) {
		t.Fatalf("got %d", w.Code)
	}
	// A failure is not kept: the next search asks again.
	a.fallanFiltros = false
	if html := pedirRuta(t, "/search?keywords=x").Body.String(); !strings.Contains(html, `name="condition"`) || a.listas != 2 {
		t.Error("the filters should be back")
	}
}

func TestTheFilterCountTakesRangesAndSubcategoriesAsOne(t *testing.T) {
	for consulta, want := range map[string]int{
		"": 0, "min_sale_price=1": 1, "min_sale_price=1&max_sale_price=2": 1, "min_sale_price=1&max_sale_price=2&color=black": 2,
		"category_id=24200": 1, "category_id=24200&subcategory_ids=9447": 1, "category_id=24200&subcategory_ids=9447&is_shippable=true": 2,
	} {
		q, _ := url.ParseQuery(consulta)
		if got := contarFiltros(leerFiltros(q)); got != want {
			t.Errorf("%q: %d, want %d", consulta, got, want)
		}
	}
}

func TestChangingTheCategoryDropsTheOldSubcategory(t *testing.T) {
	filtrosEnAPI(t)
	pedirRuta(t, "/search?keywords=x&category_id=24200&subcategory_ids=9447") // keeps the tree
	for consulta, want := range map[string]string{
		"category_id=100&subcategory_ids=9447":   "/search?category_id=100&keywords=x",
		"category_id=24200&subcategory_ids=9447": "/search?category_id=24200&keywords=x&subcategory_ids=9447",
		"category_id=&subcategory_ids=9447":      "/search?keywords=x",
	} {
		w := pedirRuta(t, "/search?keywords=x&panel=1&"+consulta)
		if w.Header().Get("Location") != want {
			t.Errorf("%s: went to %q, want %q", consulta, w.Header().Get("Location"), want)
		}
	}
}
