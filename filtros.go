package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Filters. Search pages carry a fold-out form with the filters the website
// offers for the search's category, as Wallapop describes them
// (search/filters/regular-filters): checkboxes, radio buttons, price boxes
// and the category tree. The form sends its values back to /search, which
// passes them on to Wallapop. The filter list of each category and the tree
// are kept a day, so they cost one request the first time and none after.
//
// Only the parameters below are ever passed on, each with its own check, so
// a URL cannot make wowpop send Wallapop anything else. Location and
// distance belong to choosing the location, and lists whose options
// Wallapop loads as you type (brand, model) need a script; both are left
// out.

var reglasFiltro = map[string]*regexp.Regexp{
	"category_id":     regexp.MustCompile(`^[0-9]{1,6}$`),
	"subcategory_ids": regexp.MustCompile(`^[0-9]{1,6}(,[0-9]{1,6}){0,19}$`),
	"is_shippable":    regexp.MustCompile(`^true$`),
	"has_warranty":    regexp.MustCompile(`^true$`),
	"time_filter":     regexp.MustCompile(`^(today|lastWeek|lastMonth)$`),
	"min_sale_price":  regexp.MustCompile(`^[0-9]{1,7}(\.[0-9]{1,2})?$`),
	"max_sale_price":  regexp.MustCompile(`^[0-9]{1,7}(\.[0-9]{1,2})?$`),
	"condition":       regexp.MustCompile(`^[a-z_]{1,30}(,[a-z_]{1,30}){0,9}$`),
	"color":           regexp.MustCompile(`^[a-z_]{1,30}(,[a-z_]{1,30}){0,29}$`),
}

// vidaCategorias is how long the category tree and the filter lists are
// kept; they hardly change.
const vidaCategorias = 24 * time.Hour

// maxListasFiltros bounds the filter lists kept, one per category and
// subcategory seen.
const maxListasFiltros = 300

// leerFiltros takes the known filters out of a request. Lists come as
// repeated parameters from the form, or already joined with commas from a
// link, and go to Wallapop joined with commas, without repeats and sorted,
// so the same filters always make the same search. Anything unknown or not
// matching its check is dropped.
func leerFiltros(q url.Values) url.Values {
	filtros := url.Values{}
	for clave, regla := range reglasFiltro {
		var valores []string
		vistos := map[string]bool{}
		for _, v := range q[clave] {
			for _, parte := range strings.Split(v, ",") {
				if parte = strings.TrimSpace(parte); parte != "" && !vistos[parte] {
					vistos[parte] = true
					valores = append(valores, parte)
				}
			}
		}
		if len(valores) == 0 {
			continue
		}
		sort.Strings(valores)
		if v := strings.Join(valores, ","); regla.MatchString(v) {
			filtros.Set(clave, v)
		}
	}
	return filtros
}

// contarFiltros is how many filters are on, the price range and a category
// with its subcategory counting once each.
func contarFiltros(f url.Values) int {
	n := len(f)
	if f.Get("min_sale_price") != "" && f.Get("max_sale_price") != "" {
		n--
	}
	if f.Get("category_id") != "" && f.Get("subcategory_ids") != "" {
		n--
	}
	return n
}

// What wowpop reads from the filter list.
type respuestaFiltros struct {
	FilterSections []struct {
		Filters []filtroWallapop `json:"filters"`
	} `json:"filter_sections"`
}

type parametroWallapop struct {
	ParamKey string `json:"param_key"`
}

type filtroWallapop struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	TypeData struct {
		Label      string `json:"label"`
		Source     string `json:"source"`
		Selection  string `json:"selection"`
		SourceData struct {
			OptionsData struct {
				Options []struct {
					ID          string `json:"id"`
					Title       string `json:"title"`
					Description string `json:"description"`
				} `json:"options"`
			} `json:"options_data"`
		} `json:"source_data"`
	} `json:"type_data"`
	SearchParams struct {
		ListParam   *parametroWallapop `json:"list_param"`
		ToggleParam *parametroWallapop `json:"toggle_param"`
		MinParam    *parametroWallapop `json:"min_param"`
		MaxParam    *parametroWallapop `json:"max_param"`
	} `json:"search_params"`
}

type categoria struct {
	ID            int         `json:"id"`
	Name          string      `json:"name"`
	Subcategories []categoria `json:"subcategories"`
}

// vistaFiltros is what the filters form shows. Numero is how many filters
// are on, and Quitar the same search without them; Falta says the filter
// list could not be had.
type vistaFiltros struct {
	// Ocultos carries the rest of the search: words, order and location.
	Ocultos                   []campoOculto
	Categorias, Subcategorias []opcion
	Grupos                    []grupoFiltro
	Numero                    int
	Quitar                    string
	Falta                     bool
}

// listaFiltros is the filter list of a category, with when it was had.
type listaFiltros struct {
	filtros []filtroWallapop
	hora    time.Time
}

// grupoFiltro is one filter: Tipo is "toggle", "precio" or "lista".
type grupoFiltro struct {
	Titulo, Tipo, Param, Etiqueta string
	Multiple, Activo, HayElegida  bool
	Opciones                      []opcion
	ParamMin, ParamMax, Min, Max  string
}

type opcion struct {
	Valor, Nombre, Descripcion string
	Elegida                    bool
}

// panelFiltros makes the filters form of a search. It never fails: what it
// cannot get is left out of the form.
func panelFiltros(ctx context.Context, c consulta) *vistaFiltros {
	palabras, filtros := c.palabras, c.filtros
	sinFiltros := c
	sinFiltros.filtros = nil
	v := &vistaFiltros{
		Ocultos: camposOcultos(sinFiltros.valores("", 0)),
		Numero:  contarFiltros(filtros),
		Quitar:  sinFiltros.enlace("", 0),
	}
	if arbol, err := wallapop.arbolCategorias(ctx); err != nil {
		log.Printf("categories: %v", err)
	} else {
		v.Categorias, v.Subcategorias = opcionesCategoria(arbol, filtros.Get("category_id"), filtros.Get("subcategory_ids"))
	}
	lista, err := wallapop.pedirListaFiltros(ctx, palabras, filtros)
	if err != nil {
		log.Printf("filters: %v", err)
		v.Falta = true
	}
	for _, f := range lista {
		if g, ok := nuevoGrupo(f, filtros); ok {
			v.Grupos = append(v.Grupos, g)
		}
	}
	return v
}

// pedirListaFiltros returns the filters Wallapop offers for the category and
// subcategory of a search, asking at most once a day for each.
func (c *clienteWallapop) pedirListaFiltros(ctx context.Context, palabras string, filtros url.Values) ([]filtroWallapop, error) {
	clave := filtros.Get("category_id") + "/" + filtros.Get("subcategory_ids")
	c.mu.Lock()
	guardada, hay := c.listasFiltros[clave]
	c.mu.Unlock()
	if hay && time.Since(guardada.hora) < vidaCategorias {
		return guardada.filtros, nil
	}

	res, err := c.pedirJSON(ctx, c.urlFiltros(palabras, filtros))
	var datos respuestaFiltros
	if err == nil && res.Estado != http.StatusOK {
		err = errEstado(res.Estado)
	}
	if err == nil {
		err = json.Unmarshal(res.Cuerpo, &datos)
	}
	if err != nil {
		if hay {
			return guardada.filtros, nil
		}
		return nil, err
	}
	var lista []filtroWallapop
	for _, s := range datos.FilterSections {
		lista = append(lista, s.Filters...)
	}
	c.mu.Lock()
	if c.listasFiltros == nil || len(c.listasFiltros) >= maxListasFiltros {
		c.listasFiltros = map[string]listaFiltros{}
	}
	c.listasFiltros[clave] = listaFiltros{filtros: lista, hora: time.Now()}
	c.mu.Unlock()
	return lista, nil
}

// nuevoGrupo turns one of Wallapop's filters into a form group, if it is of
// a kind wowpop can show without a script and sets a known parameter.
func nuevoGrupo(f filtroWallapop, filtros url.Values) (grupoFiltro, bool) {
	conocido := func(p *parametroWallapop) bool { return p != nil && reglasFiltro[p.ParamKey] != nil }
	g := grupoFiltro{Titulo: f.Title}
	switch {
	case f.Type == "toggle" && conocido(f.SearchParams.ToggleParam):
		g.Tipo, g.Param, g.Etiqueta = "toggle", f.SearchParams.ToggleParam.ParamKey, valorO(f.TypeData.Label, f.Title)
		g.Activo = filtros.Get(g.Param) == "true"
	case f.Type == "slider" && conocido(f.SearchParams.MinParam) && conocido(f.SearchParams.MaxParam):
		g.Tipo = "precio"
		g.ParamMin, g.ParamMax = f.SearchParams.MinParam.ParamKey, f.SearchParams.MaxParam.ParamKey
		g.Min, g.Max = filtros.Get(g.ParamMin), filtros.Get(g.ParamMax)
	case f.Type == "list" && f.TypeData.Source == "local" && conocido(f.SearchParams.ListParam):
		g.Tipo, g.Param, g.Multiple = "lista", f.SearchParams.ListParam.ParamKey, f.TypeData.Selection == "multi"
		elegidas := map[string]bool{}
		for _, e := range strings.Split(filtros.Get(g.Param), ",") {
			elegidas[e] = e != ""
		}
		for _, o := range f.TypeData.SourceData.OptionsData.Options {
			if o.ID == "" || o.Title == "" {
				continue
			}
			g.Opciones = append(g.Opciones, opcion{Valor: o.ID, Nombre: o.Title, Descripcion: o.Description, Elegida: elegidas[o.ID]})
			g.HayElegida = g.HayElegida || elegidas[o.ID]
		}
		if len(g.Opciones) == 0 {
			return g, false
		}
	default:
		return g, false
	}
	return g, true
}

// opcionesCategoria lists the top categories, and the subcategories of the
// chosen one at every depth, marking what is chosen. A subcategory that is
// not under the chosen category is ignored.
func opcionesCategoria(arbol []categoria, elegida, subElegida string) (categorias, subcategorias []opcion) {
	for _, c := range arbol {
		valor := strconv.Itoa(c.ID)
		categorias = append(categorias, opcion{Valor: valor, Nombre: c.Name, Elegida: valor == elegida})
		if valor != elegida {
			continue
		}
		var bajar func([]categoria, string)
		bajar = func(hijas []categoria, sangria string) {
			for _, h := range hijas {
				v := strconv.Itoa(h.ID)
				subcategorias = append(subcategorias, opcion{Valor: v, Nombre: sangria + h.Name, Elegida: v == subElegida})
				bajar(h.Subcategories, sangria+"· ")
			}
		}
		bajar(c.Subcategories, "")
	}
	return categorias, subcategorias
}

// podarSubcategoria drops the subcategory when it is not under the chosen
// category: changing the category in the form also sends the subcategory
// of the old one. It only looks at the tree already kept, never asks for it.
func (c *clienteWallapop) podarSubcategoria(filtros url.Values) {
	sub := filtros.Get("subcategory_ids")
	if sub == "" {
		return
	}
	categoria := filtros.Get("category_id")
	if categoria == "" {
		filtros.Del("subcategory_ids")
		return
	}
	c.mu.Lock()
	arbol := c.categorias
	c.mu.Unlock()
	if arbol == nil {
		return
	}
	if _, subs := opcionesCategoria(arbol, categoria, ""); !todasEn(strings.Split(sub, ","), subs) {
		filtros.Del("subcategory_ids")
	}
}

func todasEn(valores []string, opciones []opcion) bool {
	hay := map[string]bool{}
	for _, o := range opciones {
		hay[o.Valor] = true
	}
	for _, v := range valores {
		if !hay[v] {
			return false
		}
	}
	return true
}

// arbolCategorias returns the category tree, asking Wallapop at most once a
// day; if asking fails, an older copy is better than none.
func (c *clienteWallapop) arbolCategorias(ctx context.Context) ([]categoria, error) {
	c.mu.Lock()
	arbol, hora := c.categorias, c.categoriasHora
	c.mu.Unlock()
	if arbol != nil && time.Since(hora) < vidaCategorias {
		return arbol, nil
	}

	res, err := c.pedirJSON(ctx, c.urlCategorias())
	var datos struct {
		Categories []categoria `json:"categories"`
	}
	if err == nil && res.Estado != http.StatusOK {
		err = errEstado(res.Estado)
	}
	if err == nil {
		err = json.Unmarshal(res.Cuerpo, &datos)
	}
	if err != nil || len(datos.Categories) == 0 {
		if arbol != nil {
			return arbol, nil
		}
		if err == nil {
			err = errEstado(0)
		}
		return nil, err
	}
	c.mu.Lock()
	c.categorias, c.categoriasHora = datos.Categories, time.Now()
	c.mu.Unlock()
	return datos.Categories, nil
}

type errEstado int

func (e errEstado) Error() string {
	if e == 0 {
		return "no categories in the answer"
	}
	return "Wallapop answered " + strconv.Itoa(int(e))
}
