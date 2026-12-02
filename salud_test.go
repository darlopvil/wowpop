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

func TestHealthTellsWhenTheDataDoesNotMatchTheBuild(t *testing.T) {
	web := &webDePrueba{build: "b1", datos: fichaDePrueba}
	wallapopDePrueba(t, nil, web.ServeHTTP)
	// The page exists, but its data answers 404 even with its own build.
	pedirRuta(t, "/item/sin-datos-1")
	salud(t, http.StatusServiceUnavailable, "motivo: build: no se pudo leer el build de la web (los datos dan 404 con el build recién leído)")
	// The next good read clears it.
	pedirRuta(t, rutaFicha)
	salud(t, http.StatusOK, "estado: bien\n")
}

func TestHealthTellsWhenTheDataFails(t *testing.T) {
	wallapopDePrueba(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_next/data/") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`<script id="__NEXT_DATA__">{"buildId":"b1"}</script>`))
	})
	pedirRuta(t, rutaFicha)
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
