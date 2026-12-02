package main

import (
	"bytes"
	"crypto/rand"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRequestsAreClassifiedAndKeyedForTheCache(t *testing.T) {
	c := nuevoCliente("https://api.example", "https://web.example")
	a := c.clasificar(c.urlBusquedaID("x", "newest", "id-1", &puntoPorDefecto, 0, nil))
	b := c.clasificar(c.urlBusquedaID("x", "newest", "id-2", &puntoPorDefecto, 0, nil))
	if a.nombre != "search" || a.vida != vidaBusquedas || a.clave != b.clave || strings.Contains(a.clave, "id-1") {
		t.Errorf("a new search: %+v, %+v", a, b)
	}
	if o := c.clasificar(c.urlBusquedaID("x", "price_low_to_high", "id-1", &puntoPorDefecto, 0, nil)); o.clave == a.clave {
		t.Error("another order is another answer")
	}
	if s := c.clasificar(c.urlSiguiente("t.o.k")); s.vida != vidaBusquedas || s.clave == a.clave {
		t.Errorf("a next page: %+v", s)
	}
	d1 := c.clasificar(c.urlDatos("b1", "item", "slug"))
	d2 := c.clasificar(c.urlDatos("b2", "item", "slug"))
	if d1.nombre != "listing data" || d1.vida != vidaFichas || d1.clave != d2.clave {
		t.Errorf("listing data: %+v, %+v", d1, d2)
	}
	if p := c.clasificar(c.urlDatos("b1", "user", "slug")); p.nombre != "profile data" || p.clave == d1.clave {
		t.Errorf("profile data: %+v", p)
	}
	for direccion, nombre := range map[string]string{
		c.urlArticulosVendedor("u1", ""):   "seller items",
		c.urlFiltros("x", nil):             "filters",
		c.urlCategorias():                  "categories",
		c.urlPagina("item", "slug"):        "website page",
		"https://otro.example/api/v3/nada": "other",
	} {
		tipo := c.clasificar(direccion)
		if tipo.nombre != nombre {
			t.Errorf("%s: %q", direccion, tipo.nombre)
		}
		if nombre == "seller items" && tipo.vida != vidaFichas || nombre != "seller items" && tipo.vida != 0 {
			t.Errorf("%s keeps %v", nombre, tipo.vida)
		}
	}
}

func TestTheCacheKeepsAnswersForTheirTime(t *testing.T) {
	c := nuevaCache(1 << 20)
	ahora := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	c.ahora = func() time.Time { return ahora }
	c.guardar("k", respuesta{Estado: 200, Cuerpo: []byte(`{"a":1}`), Hora: ahora}, time.Minute)
	r, ok := c.leer("k")
	if !ok || string(r.Cuerpo) != `{"a":1}` || !r.DeCache || !r.Hora.Equal(ahora) {
		t.Fatalf("got %+v, %v", r, ok)
	}
	ahora = ahora.Add(time.Minute)
	if _, ok := c.leer("k"); ok || c.bytes != 0 {
		t.Error("an expired answer is dropped")
	}
}

func TestTheCacheDropsTheOldestWhenFull(t *testing.T) {
	c := nuevaCache(1 << 20)
	ahora := time.Now()
	c.guardar("vieja", respuesta{Estado: 200, Cuerpo: []byte("a"), Hora: ahora}, time.Hour)
	tam := c.bytes
	c.maximo = tam * 2
	c.guardar("media", respuesta{Estado: 200, Cuerpo: []byte("b"), Hora: ahora}, time.Hour)
	c.guardar("nueva", respuesta{Estado: 200, Cuerpo: []byte("c"), Hora: ahora}, time.Hour)
	if _, ok := c.leer("vieja"); ok {
		t.Error("the oldest should have gone")
	}
	for _, k := range []string{"media", "nueva"} {
		if _, ok := c.leer(k); !ok {
			t.Errorf("%s should stay", k)
		}
	}
	// Kept again, an entry counts as new and its old copy is gone.
	c.guardar("media", respuesta{Estado: 200, Cuerpo: []byte("d"), Hora: ahora}, time.Hour)
	if c.orden.Len() != 2 || c.bytes > c.maximo {
		t.Errorf("%d entries, %d bytes", c.orden.Len(), c.bytes)
	}
	// Nothing bigger than the whole cache is kept.
	enorme := make([]byte, 4096)
	_, _ = rand.Read(enorme) // random bytes do not compress
	c.guardar("enorme", respuesta{Estado: 200, Cuerpo: enorme, Hora: ahora}, time.Hour)
	if _, ok := c.leer("enorme"); ok {
		t.Error("an answer bigger than the cache is not kept")
	}
}

func TestIdenticalRequestsAtTheSameTimeBecomeOne(t *testing.T) {
	var v vuelos
	var llamadas atomic.Int32
	soltar := make(chan struct{})
	var grupo sync.WaitGroup
	for i := 0; i < 10; i++ {
		grupo.Add(1)
		go func() {
			defer grupo.Done()
			r, err := v.hacer("k", func() (respuesta, error) {
				llamadas.Add(1)
				<-soltar
				return respuesta{Estado: 200}, nil
			})
			if err != nil || r.Estado != 200 {
				t.Errorf("got %+v, %v", r, err)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(soltar)
	grupo.Wait()
	if llamadas.Load() != 1 {
		t.Errorf("%d requests went out", llamadas.Load())
	}
}

func TestTheBackOffGrowsAndResets(t *testing.T) {
	ahora := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	f := &freno{ahora: func() time.Time { return ahora }}
	f.anotar(404, "")
	if f.espera() != 0 {
		t.Fatal("a 404 is no push back")
	}
	for _, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		f.anotar(503, "")
		if got := f.espera(); got != want {
			t.Errorf("waits %v, want %v", got, want)
		}
	}
	f.anotar(429, "120")
	if f.espera() != 2*time.Minute || !strings.Contains(f.motivo, "429") {
		t.Errorf("Retry-After: %v, %q", f.espera(), f.motivo)
	}
	f.anotar(403, "999999")
	if f.espera() != maxRetryAfter {
		t.Errorf("a huge Retry-After is capped: %v", f.espera())
	}
	ahora = ahora.Add(2 * time.Hour)
	f.anotar(200, "")
	f.anotar(500, "")
	if f.espera() != time.Minute {
		t.Errorf("after a good answer it starts again: %v", f.espera())
	}
}

func TestAgesAreSaidInMinutes(t *testing.T) {
	ahora := time.Now()
	for edad, want := range map[time.Duration]string{0: "hace menos de un minuto", 90 * time.Second: "hace 1 minuto", 14 * time.Minute: "hace 14 minutos"} {
		reg := &registroPagina{}
		reg.anotar(ahora.Add(-edad), true)
		reg.anotar(ahora, false)
		if got := reg.edad(ahora); got != want {
			t.Errorf("%v: %q", edad, got)
		}
	}
	reg := &registroPagina{}
	reg.anotar(ahora.Add(-time.Hour), false)
	if reg.edad(ahora) != "" {
		t.Error("a page asked just now has no age")
	}
}

func TestAPageSeenAgainComesFromTheCache(t *testing.T) {
	recibidas := 0
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if esBusqueda(w, r) {
			recibidas++
			_, _ = w.Write([]byte(respuestaDePrueba))
		}
	}, nil)
	primera := pedirRuta(t, "/search?keywords=game+boy")
	if primera.Header().Get("Cache-Control") != "private, max-age=900" || strings.Contains(primera.Body.String(), "Actualizado") {
		t.Errorf("a fresh page: %q", primera.Header().Get("Cache-Control"))
	}
	segunda := pedirRuta(t, "/search?keywords=game+boy")
	html := segunda.Body.String()
	if recibidas != 1 || !strings.Contains(html, "Actualizado hace menos de un minuto") || !strings.Contains(html, "recargar=1") {
		t.Fatalf("%d requests; the page from the cache must say so", recibidas)
	}
	recargada := pedirRuta(t, "/search?keywords=game+boy&recargar=1")
	if recibidas != 2 || recargada.Header().Get("Cache-Control") != "no-store" || strings.Contains(recargada.Body.String(), "Actualizado") {
		t.Errorf("a reload asks Wallapop: %d requests", recibidas)
	}
	// Past the reload limit, the page comes from the cache.
	for i := 0; i < capacidadRecargas+2; i++ {
		pedirRuta(t, "/search?keywords=game+boy&recargar=1")
	}
	if recibidas != 1+capacidadRecargas {
		t.Errorf("%d requests for %d reloads allowed", recibidas, capacidadRecargas)
	}
}

func TestABurstOfIdenticalPagesReachesWallapopOnce(t *testing.T) {
	var recibidas atomic.Int32
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if esBusqueda(w, r) {
			recibidas.Add(1)
			time.Sleep(100 * time.Millisecond)
			_, _ = w.Write([]byte(respuestaDePrueba))
		}
	}, nil)
	var grupo sync.WaitGroup
	for i := 0; i < 8; i++ {
		grupo.Add(1)
		go func() {
			defer grupo.Done()
			if w := pedirRuta(t, "/search?keywords=rafaga"); w.Code != http.StatusOK {
				t.Errorf("got %d", w.Code)
			}
		}()
	}
	grupo.Wait()
	if recibidas.Load() != 1 {
		t.Errorf("%d searches reached Wallapop", recibidas.Load())
	}
}

func TestWhenWallapopPushesBackWowpopStopsAsking(t *testing.T) {
	recibidas := 0
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if esBusqueda(w, r) {
			recibidas++
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}, nil)
	pedirRuta(t, "/search?keywords=uno")
	w := pedirRuta(t, "/search?keywords=dos")
	if recibidas != 1 || w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "Wallapop pide calma") || w.Header().Get("Retry-After") != "120" {
		t.Errorf("%d requests, got %d, Retry-After %q", recibidas, w.Code, w.Header().Get("Retry-After"))
	}
	if w.Header().Get("Cache-Control") != "no-cache" {
		t.Error("an error page is not kept by the browser")
	}
}

func TestAVisitorOverTheLimitIsToldToWait(t *testing.T) {
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if esBusqueda(w, r) {
			_, _ = w.Write([]byte(respuestaDePrueba))
		}
	}, nil)
	wallapop.limite = nuevoLimitador(2, ritmoPeticiones)
	pedirRuta(t, "/search?keywords=uno")
	pedirRuta(t, "/search?keywords=dos")
	w := pedirRuta(t, "/search?keywords=tres")
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "Demasiado deprisa") || w.Header().Get("Retry-After") == "" {
		t.Errorf("got %d", w.Code)
	}
	// What is in the cache is still served.
	if w := pedirRuta(t, "/search?keywords=uno"); w.Code != http.StatusOK {
		t.Errorf("a cached page over the limit: %d", w.Code)
	}
}

func TestSearchesAndSlugsNeverReachTheLogs(t *testing.T) {
	var registro bytes.Buffer
	anterior := log.Writer()
	log.SetOutput(&registro)
	t.Cleanup(func() { log.SetOutput(anterior) })
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		// A broken connection: the client's error carries the address.
		h, _ := w.(http.Hijacker)
		conn, _, err := h.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}, func(w http.ResponseWriter, r *http.Request) {
		h, _ := w.(http.Hijacker)
		conn, _, err := h.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	})
	pedirRuta(t, "/search?keywords=secretisimo")
	pedirRuta(t, "/item/anuncio-secreto-123")
	pedirRuta(t, "/user/vendedor-secreto-9")
	texto := registro.String()
	if !strings.Contains(texto, "wallapop search") {
		t.Fatalf("nothing logged: %q", texto)
	}
	for _, secreto := range []string{"secretisimo", "anuncio-secreto", "vendedor-secreto", "keywords"} {
		if strings.Contains(texto, secreto) {
			t.Errorf("the log has %q: %s", secreto, texto)
		}
	}
}

func TestWaitsAreSaidInWords(t *testing.T) {
	for d, want := range map[time.Duration]string{30 * time.Second: "en unos segundos", 59 * time.Second: "en un minuto", 60 * time.Second: "en un minuto", 61 * time.Second: "en 2 minutos", 15 * time.Minute: "en 15 minutos"} {
		if got := cuanto(d); got != want {
			t.Errorf("%v: %q", d, got)
		}
	}
}
