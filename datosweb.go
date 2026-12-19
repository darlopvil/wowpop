package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

// Listings and profiles come from the website's own Next.js data routes,
// /_next/data/<build>/es/<item|user>/<slug>.json: the JSON a browser loads
// when it moves between pages of es.wallapop.com. The build changes with
// every release of the website, so wowpop keeps the last one it saw and
// uses it until a data URL answers 404.
//
// The page of a listing or a profile carries that same JSON in its
// __NEXT_DATA__ (measured on 18-dic-2026: identical pageProps for a listing
// and a profile). So when wowpop has to read a page, because it has no
// build yet or the one it had stopped working, it takes the data from the
// page itself and keeps the page's build for the next request: one request
// instead of two.
//
// While the website is between releases, its pages can hand out a build
// whose data routes still answer 404 (seen on 3-5 and 18 Dec 2026). Then
// wowpop takes every listing and profile from its page, until a page
// brings another build.

// pedirDatosWeb returns the data of a listing ("item") or a profile
// ("user"), as the data route would. A 404 means the page does not exist
// on the website either.
func (c *clienteWallapop) pedirDatosWeb(ctx context.Context, tipo, slug string) (respuesta, error) {
	c.mu.Lock()
	build, sinDatos := c.buildID, c.buildSinDatos
	c.mu.Unlock()

	if build != "" && !sinDatos {
		res, err := c.pedirJSON(ctx, c.urlDatos(build, tipo, slug))
		if err == nil && res.Estado == http.StatusOK {
			c.salud.buildFunciona()
		}
		if err != nil || res.Estado != http.StatusNotFound {
			return res, err
		}
	} else if build != "" {
		// The data of this build answered 404 before: the page is the
		// one request that can work, and it tells whether the build
		// has changed.
		reg := registroDe(ctx)
		if reg == nil || !reg.sinCache {
			if r, ok := c.cache.leer(c.clasificar(c.urlDatos(build, tipo, slug)).clave); ok {
				reg.anotar(r.Hora, true)
				return r, nil
			}
		}
	}

	// No build yet, or it no longer works: read the page itself. How that
	// goes is what /salud says about the build.
	pagina, err := c.pedirHTML(ctx, c.urlPagina(tipo, slug))
	var frenado *errFrenado
	var limite *errLimite
	switch {
	case err != nil && !errors.As(err, &frenado) && !errors.As(err, &limite) && ctx.Err() == nil:
		c.salud.anotarBuild(time.Now(), "la página no respondió")
		return respuesta{}, err
	case err != nil:
		return respuesta{}, err
	case pagina.Estado == http.StatusNotFound || pagina.Estado == http.StatusGone:
		// What was asked for does not exist: nothing to say about the build.
		return pagina, nil
	case pagina.Estado != http.StatusOK:
		c.salud.anotarBuild(time.Now(), "la página respondió "+strconv.Itoa(pagina.Estado))
		return pagina, nil
	}
	datos, nuevo, err := leerDatosPagina(pagina.Cuerpo)
	if err != nil {
		c.salud.anotarBuild(time.Now(), "la página ya no lo trae")
		return respuesta{}, err
	}
	c.salud.anotarBuild(time.Now(), "")
	c.mu.Lock()
	c.buildID = nuevo
	// The data route failed (or was skipped) with the very build the page
	// hands out: keep using the pages until that changes.
	c.buildSinDatos = nuevo == build
	c.mu.Unlock()

	res := respuesta{Estado: http.StatusOK, Cuerpo: datos, Duracion: pagina.Duracion, Hora: pagina.Hora}
	// Kept like the data route's answer, so a second visit costs nothing.
	tipoDatos := c.clasificar(c.urlDatos(nuevo, tipo, slug))
	c.cache.guardar(tipoDatos.clave, res, tipoDatos.vida)
	return res, nil
}

var reNextData = regexp.MustCompile(`(?s)<script id="__NEXT_DATA__"[^>]*>(.*?)</script>`)

var reBuild = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// leerDatosPagina takes out of the __NEXT_DATA__ of a Wallapop page the
// same JSON its data route gives ({"pageProps":…}) and its buildId.
func leerDatosPagina(html []byte) (datos []byte, build string, err error) {
	m := reNextData.FindSubmatch(html)
	if m == nil {
		return nil, "", errors.New("no __NEXT_DATA__ in the page")
	}
	var nd struct {
		BuildID string          `json:"buildId"`
		Props   json.RawMessage `json:"props"`
	}
	if err := json.Unmarshal(m[1], &nd); err != nil {
		return nil, "", errors.New("the page's __NEXT_DATA__ is not JSON")
	}
	if !reBuild.MatchString(nd.BuildID) {
		return nil, "", errors.New("no buildId in the page")
	}
	var props struct {
		PageProps json.RawMessage `json:"pageProps"`
	}
	if json.Unmarshal(nd.Props, &props) != nil || len(props.PageProps) == 0 || props.PageProps[0] != '{' {
		return nil, "", errors.New("no pageProps in the page")
	}
	return nd.Props, nd.BuildID, nil
}
