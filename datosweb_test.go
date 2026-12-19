package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// sinCache is a context that skips the cache, as a reload does.
func sinCache() context.Context {
	ctx, _ := conRegistro(context.Background(), true)
	return ctx
}

func TestTheFirstVisitTakesTheDataFromThePage(t *testing.T) {
	web := &webDePrueba{build: "b1", datos: `{"pageProps":{"ok":1}}`}
	wallapopDePrueba(t, nil, web.ServeHTTP)
	res, err := wallapop.pedirDatosWeb(context.Background(), "item", "iphone-13-blanco-nuevo-1326730384")
	if err != nil || res.Estado != http.StatusOK || string(res.Cuerpo) != `{"pageProps":{"ok":1}}` {
		t.Fatalf("%v %d %q", err, res.Estado, res.Cuerpo)
	}
	if web.paginas != 1 || web.pedidos != 0 {
		t.Errorf("%d pages and %d data requests, want only the page", web.paginas, web.pedidos)
	}
	// Kept like the data route's answer: a second visit costs nothing.
	if _, err := wallapop.pedirDatosWeb(context.Background(), "item", "iphone-13-blanco-nuevo-1326730384"); err != nil || web.paginas+web.pedidos != 1 {
		t.Errorf("a second visit asked again: %v, %d pages, %d data requests", err, web.paginas, web.pedidos)
	}
}

func TestDataRequestsReuseTheBuildUntilItFails(t *testing.T) {
	web := &webDePrueba{build: "b1", datos: `{"pageProps":{"ok":1}}`}
	wallapopDePrueba(t, nil, web.ServeHTTP)
	for i := 0; i < 3; i++ {
		res, err := wallapop.pedirDatosWeb(sinCache(), "item", "iphone-13-blanco-nuevo-1326730384")
		if err != nil || res.Estado != http.StatusOK || string(res.Cuerpo) != `{"pageProps":{"ok":1}}` {
			t.Fatalf("request %d: %v %d %q", i, err, res.Estado, res.Cuerpo)
		}
	}
	if web.paginas != 1 || web.pedidos != 2 {
		t.Errorf("%d pages and %d data requests, want the page once and then the data", web.paginas, web.pedidos)
	}
}

// What happened on 18-dic-2026: the pages handed out a build whose data
// routes answered 404.
func TestWhileTheBuildHasNoDataListingsComeFromTheirPages(t *testing.T) {
	web := &webDePrueba{build: "b1", datos: fichaDePrueba, sinDatos: true}
	wallapopDePrueba(t, nil, web.ServeHTTP)
	pedir := func(paso string) {
		t.Helper()
		if w := pedirRuta(t, rutaFicha+"?recargar=1"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "iPhone 13 Blanco") {
			t.Fatalf("%s: %d", paso, w.Code)
		}
	}
	pedir("first visit")
	pedir("the data of b1 fails")
	if web.paginas != 2 || web.pedidos != 1 {
		t.Fatalf("%d pages and %d data requests, want 2 and 1", web.paginas, web.pedidos)
	}
	// No visitor sees a problem, so /salud has none to report.
	salud(t, http.StatusOK, "estado: bien\n", "sus datos dan 404, así que las fichas salen de su página")

	// From then on, one request per visit: the page.
	pedir("while b1 has no data")
	if web.paginas != 3 || web.pedidos != 1 {
		t.Fatalf("%d pages and %d data requests, want 3 and 1", web.paginas, web.pedidos)
	}
	// Without a reload, a listing already seen comes from the cache.
	if w := pedirRuta(t, rutaFicha); w.Code != http.StatusOK || web.paginas != 3 {
		t.Fatalf("a second visit asked again: %d, %d pages", w.Code, web.paginas)
	}

	// The next release: its page brings another build, whose data works.
	web.build, web.sinDatos = "b2", false
	pedir("the page brings b2")
	pedir("b2 has data")
	if web.paginas != 4 || web.pedidos != 2 {
		t.Errorf("%d pages and %d data requests, want 4 and 2", web.paginas, web.pedidos)
	}
	salud(t, http.StatusOK, "estado: bien\n")
	if strings.Contains(pedirRuta(t, "/salud").Body.String(), "sus datos dan 404") {
		t.Error("/salud still says the data fails")
	}
}

func TestAPageThatDoesNotExistIsAnswered404(t *testing.T) {
	web := &webDePrueba{build: "b1", estadoPagina: http.StatusNotFound}
	wallapopDePrueba(t, nil, web.ServeHTTP)
	res, err := wallapop.pedirDatosWeb(context.Background(), "item", "nada-1")
	if err != nil || res.Estado != http.StatusNotFound || web.pedidos != 0 {
		t.Fatalf("%v %d, %d data requests", err, res.Estado, web.pedidos)
	}
}

func TestAPageWithoutBuildIsAnError(t *testing.T) {
	wallapopDePrueba(t, nil, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>no build here</html>"))
	})
	if _, err := wallapop.pedirDatosWeb(context.Background(), "item", "x-1"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestThePageDataIsTheDataRoutesJSON(t *testing.T) {
	html := []byte(`<html><head><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"item":{"id":"x","title":"a</b>"}},"__N_SSP":true},"page":"/item/[itemSlug]","query":{"itemSlug":"a-1"},"buildId":"gKdtPagaccA6noAvD0lym","isFallback":false,"gssp":true,"locale":"es"}</script></head></html>`)
	datos, build, err := leerDatosPagina(html)
	if err != nil || build != "gKdtPagaccA6noAvD0lym" || string(datos) != `{"pageProps":{"item":{"id":"x","title":"a</b>"}},"__N_SSP":true}` {
		t.Fatalf("got %q, %q, %v", datos, build, err)
	}
	for _, malo := range []string{
		`<html></html>`,
		`<script id="__NEXT_DATA__">{"props":{"pageProps":{}},"buildId":"../../etc"}</script>`,
		`<script id="__NEXT_DATA__">{"props":{"pageProps":{}},"buildId":""}</script>`,
		`<script id="__NEXT_DATA__">{"props":{},"buildId":"b1"}</script>`,
		`<script id="__NEXT_DATA__">{"props":{"pageProps":null},"buildId":"b1"}</script>`,
		`<script id="__NEXT_DATA__">{"props":</script>`,
	} {
		if _, _, err := leerDatosPagina([]byte(malo)); err == nil {
			t.Errorf("%s should not give data", malo)
		}
	}
}
