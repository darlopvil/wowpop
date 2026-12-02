package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// Listings and profiles come from the website's own Next.js data routes,
// /_next/data/<build>/es/<item|user>/<slug>.json: the JSON a browser loads
// when it moves between pages of es.wallapop.com. The build changes with
// every release of the website, so wowpop reads it once from an ordinary
// page and keeps it until a data URL answers 404; then it reads the page of
// what was asked for again, which also tells whether that still exists.

// pedirDatosWeb returns the data of a listing ("item") or a profile
// ("user"). A 404 means the page does not exist on the website either.
func (c *clienteWallapop) pedirDatosWeb(ctx context.Context, tipo, slug string) (respuesta, error) {
	c.mu.Lock()
	build := c.buildID
	c.mu.Unlock()

	if build != "" {
		res, err := c.pedirJSON(ctx, c.urlDatos(build, tipo, slug))
		if err == nil && res.Estado == http.StatusOK {
			c.salud.buildFunciona()
		}
		if err != nil || res.Estado != http.StatusNotFound {
			return res, err
		}
	}

	// No build yet, or it has changed: read the page itself. How that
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
	nuevo, err := leerBuildID(pagina.Cuerpo)
	if err != nil {
		c.salud.anotarBuild(time.Now(), "la página ya no lo trae")
		return respuesta{}, err
	}
	c.salud.anotarBuild(time.Now(), "")
	c.mu.Lock()
	c.buildID = nuevo
	c.mu.Unlock()
	res, err := c.pedirJSON(ctx, c.urlDatos(nuevo, tipo, slug))
	if err == nil && res.Estado == http.StatusNotFound {
		// The page exists but its data does not, even with its own build.
		c.salud.anotarBuild(time.Now(), "los datos dan 404 con el build recién leído")
	}
	return res, err
}
