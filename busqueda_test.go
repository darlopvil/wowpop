package main

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// respuestaDePrueba is a trimmed real answer: three items covering every
// badge, one without photos, and the seller's coordinates, which must
// never reach the page.
const respuestaDePrueba = `{"data":{"section":{"type":"organic_search_results","items":[
{"id":"e65qx5p87p6o","title":"Nintendo Game Boy Pocket Plateada","price":{"amount":30.0,"currency":"EUR"},
 "images":[{"id":"n","average_color":"13C1AC","urls":{"small":"https://cdn.wallapop.com/images/10420/lx/zr/__/c10420p1326885872/i6880198806.jpg?pictureSize=W320"}}],
 "reserved":{"flag":true},"location":{"latitude":43.49524666488559,"longitude":-8.199226283755593,"postal_code":"15570","city":"Ferrol"},
 "shipping":{"item_is_shippable":true,"user_allows_shipping":true},"bump":{"type":"none"},"has_warranty":{"flag":false},
 "web_slug":"nintendo-game-boy-pocket-plateada-1326885872"},
{"id":"b","title":"Game Boy Color <b>con juegos</b>","price":{"amount":1250.0,"currency":"EUR"},
 "images":[{"urls":{"small":"https://cdn.wallapop.com/images/10420/ab/cd/__/c1/i2.jpg?pictureSize=W320"}}],
 "reserved":{"flag":false},"location":{"city":"Sevilla"},"shipping":{"item_is_shippable":true,"user_allows_shipping":false},
 "bump":{"type":"city"},"has_warranty":{"flag":true},"web_slug":"game-boy-color-2"},
{"id":"c","title":"Cartucho","price":{"amount":12.99,"currency":"EUR"},"images":[],"reserved":{"flag":false},
 "location":{"city":""},"shipping":{},"bump":{},"has_warranty":{"flag":false},"web_slug":"cartucho-3"}
]}},"meta":{"next_page":"eyJhbGciOiJIUzI1NiJ9.eyJzIjoiZyJ9.c2lnbmF0dXJl"}}`

// esBusqueda tells a search request from the filter list and the category
// tree that search pages also ask for (once a day); fake APIs answer those
// with nothing and leave them out of what they record.
func esBusqueda(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/v3/search/section" {
		return true
	}
	_, _ = w.Write([]byte("{}"))
	return false
}

// buscar runs /search against a fake API and returns the page and the query
// that started the search: the last one without a next_page, which for a
// big sorted search is the sorted one after the look by relevance.
func buscar(t *testing.T, ruta string, estado int, cuerpo string) (*httptest.ResponseRecorder, url.Values) {
	t.Helper()
	var recibida url.Values
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if !esBusqueda(w, r) {
			return
		}
		if q := r.URL.Query(); !q.Has("next_page") {
			recibida = q
		}
		w.WriteHeader(estado)
		_, _ = w.Write([]byte(cuerpo))
	}, nil)
	return pedirRuta(t, ruta), recibida
}

func TestSearchShowsACardPerItem(t *testing.T) {
	w, _ := buscar(t, "/search?keywords=game+boy", http.StatusOK, respuestaDePrueba)
	html := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("got %d", w.Code)
	}
	for _, texto := range []string{
		`«game boy»`,
		`value="game boy"`,
		`href="/item/nintendo-game-boy-pocket-plateada-1326885872" target="_blank" rel="noopener"`,
		`src="/foto/images/10420/lx/zr/__/c10420p1326885872/i6880198806.jpg?ancho=W320"`,
		"Nintendo Game Boy Pocket Plateada",
		"30\u00a0€", "1.250\u00a0€", "12,99\u00a0€",
		"Ferrol", "Sevilla",
		`class="tarjeta tarjeta-reservada"`,
		`chapa-reservado">Reservado`, `chapa-envio">Envío`, `chapa-garantia">Garantía`, `chapa-destacado">Destacado`,
		"Game Boy Color &lt;b&gt;con juegos&lt;/b&gt;",
	} {
		if !strings.Contains(html, texto) {
			t.Errorf("missing %q", texto)
		}
	}
	if n := strings.Count(html, `<a class="tarjeta`); n != 3 {
		t.Errorf("%d cards, want 3", n)
	}
	if strings.Count(html, "chapa-envio") != 1 {
		t.Error("shipping is only offered when the seller allows it")
	}
}

func TestSearchPagesNeverPointToWallapopOrShowCoordinates(t *testing.T) {
	w, _ := buscar(t, "/search?keywords=game+boy", http.StatusOK, respuestaDePrueba)
	html := w.Body.String()
	for _, prohibido := range []string{"wallapop.com", "43.49", "-8.19", "15570", "13C1AC"} {
		if strings.Contains(html, prohibido) {
			t.Errorf("the page contains %q", prohibido)
		}
	}
}

func TestSearchSendsTheChosenOrder(t *testing.T) {
	for clave, api := range map[string]string{"": "most_relevance", "nuevos": "newest", "baratos": "price_low_to_high", "caros": "price_high_to_low", "inventado": "most_relevance"} {
		w, q := buscar(t, "/search?keywords=gameboy&orden="+clave, http.StatusOK, respuestaDePrueba)
		if q.Get("order_by") != api || q.Get("keywords") != "gameboy" {
			t.Errorf("orden=%q sent order_by=%q", clave, q.Get("order_by"))
		}
		if strings.Count(w.Body.String(), `aria-current="true"`) != 1 {
			t.Errorf("orden=%q: exactly one order should be marked", clave)
		}
	}
}

func TestSearchTidiesTheKeywords(t *testing.T) {
	_, q := buscar(t, "/search?keywords=++game%09+boy++", http.StatusOK, respuestaDePrueba)
	if q.Get("keywords") != "game boy" {
		t.Errorf("sent %q", q.Get("keywords"))
	}
}

func TestEmptySearchesGoBackHome(t *testing.T) {
	for _, ruta := range []string{"/search", "/search?keywords=", "/search?keywords=+++"} {
		w := pedirRuta(t, ruta)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
			t.Errorf("%s: %d to %q", ruta, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestOverlongSearchesAreRefused(t *testing.T) {
	llamadas := 0
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) { llamadas++ }, nil)
	w := pedirRuta(t, "/search?keywords="+strings.Repeat("a", limitePalabras+1))
	if w.Code != http.StatusBadRequest || llamadas != 0 {
		t.Fatalf("%d, %d calls", w.Code, llamadas)
	}
}

func TestNoResultsSaysSo(t *testing.T) {
	w, _ := buscar(t, "/search?keywords=zzzz", http.StatusOK, `{"data":{"section":{"items":[]}},"meta":{}}`)
	html := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(html, "Sin resultados") || strings.Contains(html, "Siguiente") {
		t.Fatalf("got %d", w.Code)
	}
}

func TestAnEmptyPageStillLeadsToTheNext(t *testing.T) {
	w, _ := buscar(t, "/search?keywords=zzzz", http.StatusOK, `{"data":{"section":{"items":[]}},"meta":{"next_page":"a.b.c"}}`)
	html := w.Body.String()
	if w.Code != http.StatusOK || strings.Contains(html, "Sin resultados") || !strings.Contains(html, "Página vacía") || !strings.Contains(html, `rel="next"`) {
		t.Fatalf("got %d", w.Code)
	}
}

func TestWallapopErrorsAre502(t *testing.T) {
	for _, c := range []struct {
		estado int
		cuerpo string
	}{{http.StatusInternalServerError, "{}"}, {http.StatusForbidden, "<html>"}, {http.StatusOK, "not json"}} {
		w, _ := buscar(t, "/search?keywords=x", c.estado, c.cuerpo)
		if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "Wallapop no responde") {
			t.Errorf("Wallapop %d: got %d", c.estado, w.Code)
		}
	}
}

func TestPricesAreWrittenTheSpanishWay(t *testing.T) {
	for cantidad, want := range map[float64]string{
		0: "0\u00a0€", 5: "5\u00a0€", 12.99: "12,99\u00a0€", 12.5: "12,50\u00a0€", 999: "999\u00a0€",
		1250: "1.250\u00a0€", 1234567.8: "1.234.567,80\u00a0€", 0.1 + 0.2: "0,30\u00a0€", -1: "",
	} {
		if got := formatearPrecio(cantidad, "EUR"); got != want {
			t.Errorf("%v: %q, want %q", cantidad, got, want)
		}
	}
	if got := formatearPrecio(10, "GBP"); got != "10\u00a0GBP" {
		t.Errorf("other currencies keep their code: %q", got)
	}
}

// paginasDePrueba is a fake API with endless pages: page n is one item,
// "Pagina n", and its next_page token is "a.b.<n+1>". It records the
// queries it receives.
func paginasDePrueba(t *testing.T) *[]url.Values {
	t.Helper()
	recibidas := &[]url.Values{}
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if !esBusqueda(w, r) {
			return
		}
		q := r.URL.Query()
		*recibidas = append(*recibidas, q)
		n := 1
		if tok := q.Get("next_page"); tok != "" {
			_, _ = fmt.Sscanf(tok, "a.b.%d", &n)
		}
		fmt.Fprintf(w, `{"data":{"section":{"items":[{"title":"Pagina %d","web_slug":"s"}]}},"meta":{"next_page":"a.b.%d"}}`, n, n+1)
	}, nil)
	return recibidas
}

var reClaveEnPagina = regexp.MustCompile(`b=([0-9a-f]{16})`)

func claveDe(t *testing.T, html string) string {
	t.Helper()
	m := reClaveEnPagina.FindStringSubmatch(html)
	if m == nil {
		t.Fatal("no page links")
	}
	return m[1]
}

func TestFirstPageLinksTheSecond(t *testing.T) {
	paginasDePrueba(t)
	html := pedirRuta(t, "/search?keywords=game+boy&orden=baratos").Body.String()
	clave := claveDe(t, html)
	for _, texto := range []string{
		`href="/search?b=` + clave + `&amp;keywords=game&#43;boy&amp;orden=baratos&amp;p=2" rel="next"`,
		`aria-current="page">1<`,
	} {
		if !strings.Contains(html, texto) {
			t.Errorf("missing %s", texto)
		}
	}
	if strings.Contains(html, `rel="prev"`) {
		t.Error("the first page has no previous one")
	}
}

func TestPagesCanBeRevisitedWithoutLosingTheOthers(t *testing.T) {
	recibidas := paginasDePrueba(t)
	clave := claveDe(t, pedirRuta(t, "/search?keywords=x").Body.String())
	pagina := func(n int) string {
		t.Helper()
		w := pedirRuta(t, fmt.Sprintf("/search?keywords=x&b=%s&p=%d", clave, n))
		if w.Code != http.StatusOK {
			t.Fatalf("page %d: %d", n, w.Code)
		}
		return w.Body.String()
	}
	pagina(2)
	html := pagina(3)
	if !strings.Contains(html, "Pagina 3") || !strings.Contains(html, `p=4" rel="next"`) || !strings.Contains(html, `p=2" rel="prev"`) {
		t.Fatal("page 3 is wrong")
	}
	html = pagina(1)
	if !strings.Contains(html, "Pagina 1") || !strings.Contains(html, `p=4">4<`) {
		t.Error("back on page 1, the later pages must still be linked")
	}
	html = pagina(2)
	if !strings.Contains(html, "Pagina 2") || !strings.Contains(html, `aria-current="page">2<`) {
		t.Error("page 2 revisited")
	}

	// The token of each page is sent alone, and pages seen again come from
	// the cache.
	q := *recibidas
	if len(q) != 3 || q[1].Get("next_page") != "a.b.2" || len(q[1]) != 1 || q[2].Get("next_page") != "a.b.3" {
		t.Fatalf("sent %v", q)
	}
	// Reloaded, page 1 is the same search for Wallapop.
	pedirRuta(t, fmt.Sprintf("/search?keywords=x&b=%s&p=1&recargar=1", clave))
	q = *recibidas
	if len(q) != 4 || q[3].Get("search_id") != q[0].Get("search_id") || q[3].Get("next_page") != "" {
		t.Errorf("page 1 reloaded should repeat search_id %q, sent %v", q[0].Get("search_id"), q[len(q)-1])
	}
}

func TestDistantPagesAreShortened(t *testing.T) {
	paginasDePrueba(t)
	clave := claveDe(t, pedirRuta(t, "/search?keywords=x").Body.String())
	for n := 2; n <= 9; n++ {
		pedirRuta(t, fmt.Sprintf("/search?keywords=x&b=%s&p=%d", clave, n))
	}
	html := pedirRuta(t, fmt.Sprintf("/search?keywords=x&b=%s&p=5", clave)).Body.String()
	for _, n := range []int{1, 3, 4, 5, 6, 7, 10} {
		if !strings.Contains(html, fmt.Sprintf(`>%d<`, n)) {
			t.Errorf("page %d is not linked", n)
		}
	}
	for _, n := range []int{2, 8, 9} {
		if strings.Contains(html, fmt.Sprintf(`>%d<`, n)) {
			t.Errorf("page %d should be left out", n)
		}
	}
	if strings.Count(html, "paginas-hueco") != 2 {
		t.Error("each gap gets one ellipsis")
	}
}

func TestUnknownSearchesStartAgain(t *testing.T) {
	recibidas := paginasDePrueba(t)
	for _, ruta := range []string{
		"/search?keywords=x&b=0123456789abcdef&p=3",
		"/search?keywords=x&b=nope&p=2",
		"/search?keywords=x&p=7",
	} {
		antes := len(*recibidas)
		w := pedirRuta(t, ruta)
		switch {
		case strings.Contains(ruta, "b=0123456789abcdef") || strings.Contains(ruta, "b=nope"):
			if w.Code != http.StatusGone || len(*recibidas) != antes || !strings.Contains(w.Body.String(), "Volver a buscar") {
				t.Errorf("%s: %d, %d calls", ruta, w.Code, len(*recibidas)-antes)
			}
		default:
			if w.Code != http.StatusOK || (*recibidas)[antes].Get("keywords") != "x" {
				t.Errorf("%s should be a new search", ruta)
			}
		}
	}
}

func TestAKeyOnlyOpensItsOwnSearch(t *testing.T) {
	recibidas := paginasDePrueba(t)
	clave := claveDe(t, pedirRuta(t, "/search?keywords=x").Body.String())
	pedirRuta(t, "/search?keywords=x&b="+clave+"&p=2")
	for _, ruta := range []string{"/search?keywords=otra&b=" + clave + "&p=2", "/search?keywords=x&orden=caros&b=" + clave + "&p=2"} {
		antes := len(*recibidas)
		if w := pedirRuta(t, ruta); w.Code != http.StatusGone || len(*recibidas) != antes {
			t.Errorf("%s: %d", ruta, w.Code)
		}
	}
	if w := pedirRuta(t, "/search?keywords=x&b="+clave+"&p=9"); w.Code != http.StatusGone {
		t.Errorf("a page not reached yet: %d", w.Code)
	}
}

func TestBadTokensFromWallapopAreNeverSentBack(t *testing.T) {
	w, _ := buscar(t, "/search?keywords=x", http.StatusOK, `{"data":{"section":{"items":[{"title":"a"}]}},"meta":{"next_page":"../../x?y"}}`)
	if strings.Contains(w.Body.String(), "Siguiente") {
		t.Error("an invalid token must not become a next page")
	}
}

func TestExpiredTokensExplainWhy(t *testing.T) {
	paso := 0
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if !esBusqueda(w, r) {
			return
		}
		paso++
		if paso > 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"section":{"items":[{"title":"a"}]}},"meta":{"next_page":"a.b.c"}}`))
	}, nil)
	clave := claveDe(t, pedirRuta(t, "/search?keywords=x").Body.String())
	w := pedirRuta(t, "/search?keywords=x&b="+clave+"&p=2")
	if w.Code != http.StatusGone || !strings.Contains(w.Body.String(), "caducado") {
		t.Fatalf("got %d", w.Code)
	}
}

func TestATypedLocationGoesToItsCleanAddress(t *testing.T) {
	llamadas := 0
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) { llamadas++ }, nil)
	for ruta, want := range map[string]string{
		"/search?keywords=x&ubicacion=bilbao&orden=cercanos":          "/search?keywords=x&orden=cercanos&ubicacion=Bilbao+%28Vizcaya%29",
		"/search?keywords=x&ubicacion=43.263,-2.935&distance_in_km=5": "/search?distance_in_km=5&keywords=x&ubicacion=43.2630%2C-2.9350",
		"/search?keywords=x&ubicacion=8001":                           "/search?keywords=x&ubicacion=08001",
		"/search?keywords=x&ubicacion=+++&orden=cercanos":             "/search?keywords=x",
		"/search?keywords=x&panel=1&modo=ip&ubicacion=Bilbao":         "/search?keywords=x&ubicacion=ip",
		"/search?keywords=x&panel=1&modo=texto&ubicacion=":            "/search?keywords=x",
	} {
		w := pedirRuta(t, ruta)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("%s: %d to %q, want %q", ruta, w.Code, w.Header().Get("Location"), want)
		}
	}
	if llamadas != 0 {
		t.Errorf("resolving a location asked Wallapop %d times", llamadas)
	}
}

func TestTheChosenPlaceIsSentAndNearestFirstIsOffered(t *testing.T) {
	w, q := buscar(t, "/search?keywords=x&orden=cercanos&ubicacion=Bilbao+%28Vizcaya%29&distance_in_km=10", http.StatusOK, respuestaDePrueba)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d", w.Code)
	}
	for clave, valor := range map[string]string{"latitude": "43.2633", "longitude": "-2.9286", "order_by": "closest", "distance_in_km": "10"} {
		if q.Get(clave) != valor {
			t.Errorf("%s = %q, want %q", clave, q.Get(clave), valor)
		}
	}
	html := w.Body.String()
	for _, texto := range []string{
		`aria-current="true">Más cercanos`,
		`Desde Bilbao (Vizcaya) · 10 km`,
		`<input type="hidden" name="ubicacion" value="Bilbao (Vizcaya)">`,
		`<input type="hidden" name="distance_in_km" value="10">`,
		`name="ubicacion" value="Bilbao (Vizcaya)" maxlength="120"`,
		`ubicacion=Bilbao&#43;%28Vizcaya%29`,
		`Volver a Madrid`,
	} {
		if !strings.Contains(html, texto) {
			t.Errorf("missing %s", texto)
		}
	}
}

func TestWithoutALocationTheDefaultPointIsSent(t *testing.T) {
	w, q := buscar(t, "/search?keywords=x&distance_in_km=10", http.StatusOK, respuestaDePrueba)
	if q.Get("latitude") != "40.4165" || q.Get("longitude") != "-3.70256" || q.Has("distance_in_km") {
		t.Errorf("sent %v", q)
	}
	html := w.Body.String()
	if strings.Contains(html, ">Más cercanos</a>") || !strings.Contains(html, "Desde Madrid, por defecto") || strings.Contains(html, `type="hidden" name="ubicacion"`) {
		t.Error("nearest first and the radius wait for a chosen location")
	}
	_, q = buscar(t, "/search?keywords=x&orden=cercanos", http.StatusOK, respuestaDePrueba)
	if q.Get("order_by") != "most_relevance" {
		t.Errorf("nearest first without a location sent %q", q.Get("order_by"))
	}
}

func TestTheIPLeavesOutTheCoordinates(t *testing.T) {
	w, q := buscar(t, "/search?keywords=x&ubicacion=ip&orden=cercanos", http.StatusOK, respuestaDePrueba)
	if q.Has("latitude") || q.Has("longitude") || q.Get("order_by") != "closest" {
		t.Errorf("sent %v", q)
	}
	html := w.Body.String()
	if !strings.Contains(html, "Desde la IP del servidor") || !strings.Contains(html, `value="ip" checked`) {
		t.Error("the page should say the IP is used")
	}
}

func TestOnlyRadiiWallapopTakesArePassedOn(t *testing.T) {
	for radio, enviado := range map[string]string{"1": "1", "1000": "1000", "0": "", "2.5": "", "1001": "", "-3": "", "abc": "", "007": ""} {
		_, q := buscar(t, "/search?keywords=x&ubicacion=48001&distance_in_km="+url.QueryEscape(radio), http.StatusOK, respuestaDePrueba)
		if q.Get("distance_in_km") != enviado {
			t.Errorf("%q sent %q", radio, q.Get("distance_in_km"))
		}
	}
}

func TestSeveralPlacesAreListedToChooseFrom(t *testing.T) {
	llamadas := 0
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) { llamadas++ }, nil)
	w := pedirRuta(t, "/search?keywords=x&ubicacion=La+Zarza&orden=cercanos&distance_in_km=20")
	html := w.Body.String()
	if w.Code != http.StatusOK || llamadas != 0 {
		t.Fatalf("got %d, %d calls", w.Code, llamadas)
	}
	for _, texto := range []string{
		"¿Qué «La Zarza»?",
		`href="/search?distance_in_km=20&amp;keywords=x&amp;orden=cercanos&amp;ubicacion=La&#43;Zarza&#43;%28Badajoz%29">La Zarza (Badajoz)</a>`,
		`href="/search?keywords=x">Buscar desde Madrid</a>`,
	} {
		if !strings.Contains(html, texto) {
			t.Errorf("missing %s", texto)
		}
	}
}

func TestUnknownPlacesSaySo(t *testing.T) {
	llamadas := 0
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) { llamadas++ }, nil)
	w := pedirRuta(t, "/search?keywords=x&ubicacion=Zzzzzz&orden=caros")
	html := w.Body.String()
	if w.Code != http.StatusNotFound || llamadas != 0 || !strings.Contains(html, "No encuentro «Zzzzzz»") || !strings.Contains(html, `href="/search?keywords=x&amp;orden=caros">Volver a buscar`) {
		t.Errorf("got %d, %d calls", w.Code, llamadas)
	}
}

func TestAnotherLocationIsAnotherSearch(t *testing.T) {
	paginasDePrueba(t)
	clave := claveDe(t, pedirRuta(t, "/search?keywords=x&ubicacion=48001").Body.String())
	if w := pedirRuta(t, "/search?keywords=x&ubicacion=48001&b="+clave+"&p=2"); w.Code != http.StatusOK {
		t.Fatalf("its own page 2: %d", w.Code)
	}
	for _, ruta := range []string{
		"/search?keywords=x&ubicacion=48002&b=" + clave + "&p=2",
		"/search?keywords=x&b=" + clave + "&p=2",
		"/search?keywords=x&ubicacion=48001&distance_in_km=5&b=" + clave + "&p=2",
	} {
		if w := pedirRuta(t, ruta); w.Code != http.StatusGone {
			t.Errorf("%s: %d", ruta, w.Code)
		}
	}
}

// franjaDePrueba makes n items called <prefijo><i>.
func franjaDePrueba(prefijo string, n int) string {
	var partes []string
	for i := 0; i < n; i++ {
		partes = append(partes, fmt.Sprintf(`{"title":"%s%d","web_slug":"s%d"}`, prefijo, i, i))
	}
	return strings.Join(partes, ",")
}

// ordenesDePrueba is a fake API for sorted searches. By relevance it
// answers relevancia (the whole JSON answer). Sorted, band n (from 1) holds
// franjas[n-1] items called "Franja n.i", with next_page "f.b.<n+1>" while
// there are bands left; a band set in fallan answers 500. It records the
// queries.
func ordenesDePrueba(t *testing.T, relevancia string, franjas []int, fallan map[int]bool) *[]url.Values {
	t.Helper()
	recibidas := &[]url.Values{}
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if !esBusqueda(w, r) {
			return
		}
		q := r.URL.Query()
		*recibidas = append(*recibidas, q)
		if q.Get("order_by") == "most_relevance" || strings.HasPrefix(q.Get("next_page"), "r.") {
			_, _ = w.Write([]byte(relevancia))
			return
		}
		n := 1
		if tok := q.Get("next_page"); tok != "" {
			_, _ = fmt.Sscanf(tok, "f.b.%d", &n)
		}
		if fallan[n] || n > len(franjas) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		siguiente := ""
		if n < len(franjas) {
			siguiente = fmt.Sprintf(`,"meta":{"next_page":"f.b.%d"}`, n+1)
		}
		fmt.Fprintf(w, `{"data":{"section":{"items":[%s]}}%s}`, franjaDePrueba(fmt.Sprintf("Franja %d.", n), franjas[n-1]), siguiente)
	}, nil)
	return recibidas
}

// pocosDePrueba is a whole small result set by relevance: three items with
// prices, dates and places.
const pocosDePrueba = `{"data":{"section":{"items":[
{"title":"Medio","web_slug":"m","price":{"amount":30},"created_at":2000,"location":{"latitude":43.30,"longitude":-2.93}},
{"title":"Caro","web_slug":"c","price":{"amount":1250},"created_at":3000,"location":{"latitude":40.42,"longitude":-3.70}},
{"title":"Barato","web_slug":"b","price":{"amount":12.99},"created_at":1000,"location":{"latitude":43.26,"longitude":-2.93}}]}},"meta":{}}`

// titulos lists the card titles of a page in order.
func titulos(html string) []string {
	var t []string
	for _, m := range regexp.MustCompile(`class="tarjeta-titulo">([^<]*)<`).FindAllStringSubmatch(html, -1) {
		t = append(t, m[1])
	}
	return t
}

func TestSmallSortedSearchesAreSortedHere(t *testing.T) {
	for ruta, want := range map[string]string{
		"/search?keywords=x&orden=baratos":                                 "Barato Medio Caro",
		"/search?keywords=x&orden=caros":                                   "Caro Medio Barato",
		"/search?keywords=x&orden=nuevos":                                  "Caro Medio Barato",
		"/search?keywords=x&orden=cercanos&ubicacion=Bilbao+%28Vizcaya%29": "Barato Medio Caro",
	} {
		recibidas := ordenesDePrueba(t, pocosDePrueba, []int{1}, nil)
		w := pedirRuta(t, ruta)
		html := w.Body.String()
		if got := strings.Join(titulos(html), " "); w.Code != http.StatusOK || got != want {
			t.Errorf("%s: %d, %q, want %q", ruta, w.Code, got, want)
		}
		if len(*recibidas) != 1 || (*recibidas)[0].Get("order_by") != "most_relevance" {
			t.Errorf("%s: %d requests, the first %v", ruta, len(*recibidas), (*recibidas)[0])
		}
		if !strings.Contains(html, "Son todos los resultados") || strings.Contains(html, `rel="next"`) {
			t.Errorf("%s: all results go on one page and say so", ruta)
		}
	}
}

func TestTwoPagesByRelevanceAreStillSortedHere(t *testing.T) {
	recibidas := &[]url.Values{}
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if !esBusqueda(w, r) {
			return
		}
		*recibidas = append(*recibidas, r.URL.Query())
		if r.URL.Query().Get("next_page") == "" {
			fmt.Fprintf(w, `{"data":{"section":{"items":[{"title":"A","price":{"amount":9}}]}},"meta":{"next_page":"r.b.2"}}`)
			return
		}
		fmt.Fprintf(w, `{"data":{"section":{"items":[{"title":"B","price":{"amount":1}}]}}}`)
	}, nil)
	html := pedirRuta(t, "/search?keywords=x&orden=baratos").Body.String()
	if got := strings.Join(titulos(html), " "); got != "B A" || len(*recibidas) != paginasLocales {
		t.Errorf("got %q in %d requests", got, len(*recibidas))
	}
}

func TestBigSortedSearchesGatherBandsIntoAPage(t *testing.T) {
	// 0, 1 and 39 items: three bands make a page of 40.
	recibidas := ordenesDePrueba(t, respuestaDePrueba, []int{0, 1, 39, 5, 50}, nil)
	html := pedirRuta(t, "/search?keywords=x&orden=baratos").Body.String()
	if n := len(titulos(html)); n != 40 || strings.Contains(html, "Son todos los resultados") {
		t.Fatalf("page 1 has %d results", n)
	}
	// Two by relevance to see it is big, then three bands.
	if len(*recibidas) != paginasLocales+3 {
		t.Errorf("%d requests", len(*recibidas))
	}
	clave := claveDe(t, html)
	html = pedirRuta(t, "/search?keywords=x&orden=baratos&b="+clave+"&p=2").Body.String()
	if got := titulos(html); len(got) != 55 || got[0] != "Franja 4.0" {
		t.Errorf("page 2 starts with %v, %d results", got[:1], len(got))
	}
	if strings.Contains(html, `rel="next"`) {
		t.Error("the last band has no next page")
	}
	// Page 1 again is not looked at by relevance a second time.
	antes := len(*recibidas)
	pedirRuta(t, "/search?keywords=x&orden=baratos&b="+clave+"&p=1")
	for _, q := range (*recibidas)[antes:] {
		if q.Get("order_by") == "most_relevance" {
			t.Error("a big search was asked by relevance again")
		}
	}
}

func TestSortedPagesNeverStopWhileThereIsMore(t *testing.T) {
	franjas := make([]int, maxFranjas+1)
	franjas[maxFranjas] = 2
	recibidas := ordenesDePrueba(t, respuestaDePrueba, franjas, nil)
	html := pedirRuta(t, "/search?keywords=x&orden=nuevos").Body.String()
	if len(titulos(html)) != 0 || !strings.Contains(html, "Página vacía") || !strings.Contains(html, `rel="next"`) {
		t.Fatal("a page of empty bands must still lead to the next")
	}
	if len(*recibidas) != paginasLocales+maxFranjas {
		t.Errorf("%d requests, the cap is %d bands", len(*recibidas), maxFranjas)
	}
	html = pedirRuta(t, "/search?keywords=x&orden=nuevos&b="+claveDe(t, html)+"&p=2").Body.String()
	if got := strings.Join(titulos(html), " "); got != "Franja 9.0 Franja 9.1" {
		t.Errorf("page 2: %q", got)
	}
}

func TestABandThatFailsIsAskedAgainOnTheNextPage(t *testing.T) {
	ordenesDePrueba(t, respuestaDePrueba, []int{2, 3, 4}, map[int]bool{2: true})
	html := pedirRuta(t, "/search?keywords=x&orden=caros").Body.String()
	if got := strings.Join(titulos(html), " "); got != "Franja 1.0 Franja 1.1" || !strings.Contains(html, `p=2" rel="next"`) {
		t.Fatalf("page 1: %q", got)
	}
}

func TestNearestFirstByIPKeepsWallapopsOrder(t *testing.T) {
	recibidas := ordenesDePrueba(t, pocosDePrueba, []int{3}, nil)
	pedirRuta(t, "/search?keywords=x&orden=cercanos&ubicacion=ip")
	for _, q := range *recibidas {
		if q.Get("order_by") == "most_relevance" {
			t.Error("without a point wowpop cannot sort by distance itself")
		}
	}
}

func TestRepeatingASearchKeepsItsPages(t *testing.T) {
	paginasDePrueba(t)
	clave := claveDe(t, pedirRuta(t, "/search?keywords=x").Body.String())
	pedirRuta(t, "/search?keywords=x&b="+clave+"&p=2")
	// The same search again, typed anew: same key, and page 3 is already
	// offered, since page 2 is known.
	html := pedirRuta(t, "/search?keywords=x").Body.String()
	if claveDe(t, html) != clave || !strings.Contains(html, "b="+clave+"&amp;keywords=x&amp;p=3") {
		t.Errorf("a repeated search should keep key %s and its pages", clave)
	}
	if otra := claveDe(t, pedirRuta(t, "/search?keywords=y").Body.String()); otra == clave {
		t.Error("another search gets another key")
	}
}

func TestSearchCardsOnlyLinkWellFormedSlugs(t *testing.T) {
	if got := nuevaTarjeta(articuloBusqueda{WebSlug: "consola-123"}).Enlace; got != "/item/consola-123" {
		t.Errorf("good slug: %q", got)
	}
	for _, slug := range []string{"", "a/b", "../x", "café-1"} {
		if got := nuevaTarjeta(articuloBusqueda{WebSlug: slug}).Enlace; got != "" {
			t.Errorf("%q links %q", slug, got)
		}
	}
}

func TestAbsurdPricesAreLeftOut(t *testing.T) {
	for _, p := range []float64{1e13, 1e300, math.Inf(1), math.Inf(-1), math.NaN(), -1} {
		if got := formatearPrecio(p, "EUR"); got != "" {
			t.Errorf("%v: %q", p, got)
		}
	}
	if got := formatearPrecio(1e12, "EUR"); got != "1.000.000.000.000 €" {
		t.Errorf("the largest price shown: %q", got)
	}
}
