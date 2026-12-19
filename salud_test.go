package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// salud reads /salud and checks its status and the lines it must have.
func salud(t *testing.T, estado int, lineas ...string) {
	t.Helper()
	w := pedirRuta(t, "/salud")
	cuerpo := w.Body.String()
	if w.Code != estado || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Errorf("/salud: %d, want %d:\n%s", w.Code, estado, cuerpo)
	}
	for _, l := range lineas {
		if !strings.Contains(cuerpo, l) {
			t.Errorf("/salud lacks %q:\n%s", l, cuerpo)
		}
	}
}

func TestHealthWithNoTrafficYetIsFine(t *testing.T) {
	llamadas := 0
	cuenta := func(w http.ResponseWriter, r *http.Request) { llamadas++ }
	wallapopDePrueba(t, cuenta, cuenta)
	salud(t, http.StatusOK, "estado: bien\n", "api: sin peticiones todavía", "build: sin leer todavía", "freno: no")
	if llamadas != 0 {
		t.Errorf("/salud asked Wallapop %d times", llamadas)
	}
}

func TestHealthAfterGoodTrafficIsFine(t *testing.T) {
	web := &webDePrueba{build: "b1", datos: fichaDePrueba}
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if esBusqueda(w, r) {
			_, _ = w.Write([]byte(respuestaDePrueba))
		}
	}, web.ServeHTTP)
	pedirRuta(t, "/search?keywords=x")
	pedirRuta(t, rutaFicha)
	// A listing that does not exist is ordinary.
	web.estadoPagina = http.StatusNotFound
	pedirRuta(t, "/item/otro-1")
	salud(t, http.StatusOK, "estado: bien\n", "api: 200, hace menos de un minuto", "datos de la web: 404", "build: leído hace menos de un minuto")
}

func TestHealthTellsWhenWallapopPushesBack(t *testing.T) {
	fallar := true
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if !esBusqueda(w, r) {
			return
		}
		if fallar {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(respuestaDePrueba))
	}, nil)
	pedirRuta(t, "/search?keywords=x")
	salud(t, http.StatusServiceUnavailable, "estado: atención\n",
		"motivo: frenando: Wallapop answered 503; se vuelve a preguntar en un minuto",
		"motivo: api: la última petición a la API falló (503, hace menos de un minuto)",
		"freno: sí")

	// Once the back-off is over and Wallapop answers again, all is well.
	fallar = false
	wallapop.freno.hasta = time.Time{}
	pedirRuta(t, "/search?keywords=y")
	salud(t, http.StatusOK, "estado: bien\n", "api: 200")
}

func TestHealthTellsWhenTheBuildCannotBeRead(t *testing.T) {
	wallapopDePrueba(t, nil, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>no build here</html>"))
	})
	pedirRuta(t, rutaFicha)
	salud(t, http.StatusServiceUnavailable, "motivo: build: no se pudo leer el build de la web (la página ya no lo trae)", "build: nunca leído")
}

func TestHealthTellsWhenTheBuildCannotBeReadAfterItChanged(t *testing.T) {
	web := &webDePrueba{build: "b1", datos: fichaDePrueba}
	wallapopDePrueba(t, nil, web.ServeHTTP)
	pedirRuta(t, rutaFicha)
	salud(t, http.StatusOK, "estado: bien\n")
	// A release whose pages no longer carry __NEXT_DATA__.
	wallapop.mu.Lock()
	wallapop.buildID = "viejo"
	wallapop.mu.Unlock()
	web.build = "../no"
	pedirRuta(t, rutaFicha+"?recargar=1")
	salud(t, http.StatusServiceUnavailable, "motivo: build: no se pudo leer el build de la web (la página ya no lo trae)")
	// The next good read clears it.
	web.build = "b2"
	pedirRuta(t, rutaFicha+"?recargar=1")
	salud(t, http.StatusOK, "estado: bien\n")
}

func TestHealthTellsWhenTheDataFails(t *testing.T) {
	web := &webDePrueba{build: "b1", datos: fichaDePrueba}
	wallapopDePrueba(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_next/data/") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		web.ServeHTTP(w, r)
	})
	// The first visit reads the page; the reload uses its build.
	pedirRuta(t, rutaFicha)
	pedirRuta(t, rutaFicha+"?recargar=1")
	salud(t, http.StatusServiceUnavailable, "motivo: datos: la última petición a los datos de la web falló (502", "motivo: frenando")
}

func TestHealthSaysHowLongAgo(t *testing.T) {
	for d, want := range map[time.Duration]string{
		10 * time.Second: "hace menos de un minuto",
		5 * time.Minute:  "hace 5 min",
		3 * time.Hour:    "hace 3 h",
		72 * time.Hour:   "hace 3 días",
	} {
		if got := hace(d); got != want {
			t.Errorf("%v: %q", d, got)
		}
	}
	if (resultado{fallo: "sin respuesta"}).falla() != true || (resultado{estado: 404, hora: time.Now()}).falla() {
		t.Error("no answer fails; a 404 does not")
	}
}

// completaDePrueba sets up a fake Wallapop for the end-to-end check: a
// search that finds the test listing (or busqueda, if given), the
// listing's data on the website (web), and an image server answering
// foto. It counts every request.
func completaDePrueba(t *testing.T, busqueda string, web http.HandlerFunc, foto http.HandlerFunc) *int {
	t.Helper()
	llamadas := new(int)
	if busqueda == "" {
		busqueda = `{"data":{"section":{"items":[{"title":"iPhone","web_slug":"iphone-13-blanco-nuevo-1326730384"}]}}}`
	}
	contar := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { *llamadas++; h(w, r) }
	}
	if web == nil {
		web = (&webDePrueba{build: "b1", datos: fichaDePrueba}).ServeHTTP
	}
	if foto == nil {
		foto = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write([]byte("WEBP"))
		}
	}
	wallapopDePrueba(t, contar(func(w http.ResponseWriter, r *http.Request) {
		if esBusqueda(w, r) {
			_, _ = w.Write([]byte(busqueda))
		}
	}), contar(web))
	fotosDePrueba(t, contar(foto))
	return llamadas
}

func completa(t *testing.T, estado int, lineas ...string) {
	t.Helper()
	w := pedirRuta(t, "/salud/completa")
	cuerpo := w.Body.String()
	if w.Code != estado || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("/salud/completa: %d, want %d:\n%s", w.Code, estado, cuerpo)
	}
	for _, l := range lineas {
		if !strings.Contains(cuerpo, l) {
			t.Errorf("/salud/completa lacks %q:\n%s", l, cuerpo)
		}
	}
}

func TestTheEndToEndCheckDoesWhatAVisitorDoes(t *testing.T) {
	llamadas := completaDePrueba(t, "", nil, nil)
	completa(t, http.StatusOK, "estado: bien\n", "búsqueda: 200, 1 anuncios", "ficha: 200", "foto: 200, image/webp", "comprobado hace menos de un minuto")
	// Search, listing page (data and build), photo.
	if *llamadas != 3 {
		t.Errorf("%d requests", *llamadas)
	}
	// Checked again soon, it answers the last run without asking.
	completa(t, http.StatusOK, "estado: bien\n")
	if *llamadas != 3 {
		t.Errorf("a second check within %v asked again: %d requests", vidaPrueba, *llamadas)
	}
	// It skips the cache: the search and the listing were asked for, not
	// taken from a visitor's earlier pages.
	pruebas.Lock()
	pruebas.ultimo.hora = time.Now().Add(-vidaPrueba)
	pruebas.Unlock()
	// Search, listing data with the build already known, photo.
	completa(t, http.StatusOK, "estado: bien\n")
	if *llamadas != 6 {
		t.Errorf("a run after %v made %d requests in all, want 6", vidaPrueba, *llamadas)
	}
}

func TestTheEndToEndCheckSaysWhichStepFailed(t *testing.T) {
	for _, c := range []struct {
		nombre, busqueda string
		web, foto        http.HandlerFunc
		motivo           string
		// conBuild starts with the build known, so the data route is
		// asked.
		conBuild bool
	}{
		{nombre: "no listings", busqueda: `{"data":{"section":{"items":[]}}}`, motivo: "motivo: api: la búsqueda de «nintendo» no trajo ningún anuncio"},
		{nombre: "no build", web: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html></html>")) }, motivo: "motivo: build: no se pudo leer el build de la web (la página ya no lo trae)"},
		{nombre: "data fails", conBuild: true, web: func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/_next/data/") {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			(&webDePrueba{build: "b1", datos: fichaDePrueba}).ServeHTTP(w, r)
		}, motivo: "motivo: datos: la ficha del primer anuncio respondió 502"},
		{nombre: "page fails", web: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) }, motivo: "motivo: build: no se pudo leer el build de la web (la página respondió 502)"},
		{nombre: "photo fails", foto: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) }, motivo: "motivo: fotos: la foto del anuncio respondió 500"},
		{nombre: "not an image", foto: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>")) }, motivo: "motivo: fotos: la foto del anuncio no es una imagen"},
	} {
		t.Run(c.nombre, func(t *testing.T) {
			completaDePrueba(t, c.busqueda, c.web, c.foto)
			if c.conBuild {
				wallapop.buildID = "b1"
			}
			completa(t, http.StatusServiceUnavailable, "estado: atención\n", c.motivo)
		})
	}
}

func TestTheEndToEndCheckTellsWhenWallapopPushesBack(t *testing.T) {
	wallapopDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		if esBusqueda(w, r) {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}, nil)
	completa(t, http.StatusServiceUnavailable, "motivo: api: la búsqueda respondió 429")
	pruebas.Lock()
	pruebas.ultimo.hora = time.Time{}
	pruebas.Unlock()
	completa(t, http.StatusServiceUnavailable, "motivo: frenando:")
}

func TestHealthTracksPhotosFromRealTraffic(t *testing.T) {
	wallapopDePrueba(t, nil, nil)
	fotosDePrueba(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	pedirRuta(t, "/foto/images/a/b.jpg?ancho=W320")
	salud(t, http.StatusServiceUnavailable, "motivo: fotos: la última foto pedida falló (503")
	fotosDePrueba(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("JPEG"))
	})
	pedirRuta(t, "/foto/images/a/b.jpg?ancho=W320")
	salud(t, http.StatusOK, "estado: bien\n", "fotos: 200")
}
