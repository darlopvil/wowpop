package main

import (
	"bytes"
	"html/template"
	"log"
	"net/http"
)

// datosPagina is what every template receives. Each new page adds its own
// fields here.
type datosPagina struct {
	Titulo   string
	Mensaje  string
	Consulta string
	// Inicio hides the header search box on the home page, which has its own
	// big one.
	Inicio bool
	// Resultados is a page of search results.
	Resultados *resultadosBusqueda
	// Ficha is a listing.
	Ficha *ficha
	// Perfil is a seller and a page of their items.
	Perfil *perfil
	// Frescura says how old a page from the cache is.
	Frescura *frescura
	// Lugares lists the places a typed location may mean.
	Lugares *eleccionLugar
	// Volver, on an error page, links a fresh copy of what failed instead
	// of the home page; TextoVolver is its button, "Volver a buscar" if
	// empty.
	Volver, TextoVolver string
	// Ocultos goes with the header search box: the location and radius
	// of the search being shown, so a new search keeps them.
	Ocultos []campoOculto
}

var funciones = template.FuncMap{
	"estatico": estatico,
}

// Each page is parsed into its own set together with the base template and
// the shared pieces (tarjetas.html, filtros.html, ubicacion.html), because
// every page defines the same "contenido" block.
func cargarPlantilla(pagina string) *template.Template {
	archivos := []string{"templates/base.html", "templates/tarjetas.html", "templates/filtros.html", "templates/ubicacion.html", "templates/" + pagina + ".html"}
	return template.Must(template.New("base.html").Funcs(funciones).ParseFS(plantillasFS, archivos...))
}

var plantillas = map[string]*template.Template{
	"inicio":   cargarPlantilla("inicio"),
	"about":    cargarPlantilla("about"),
	"error":    cargarPlantilla("error"),
	"busqueda": cargarPlantilla("busqueda"),
	"ficha":    cargarPlantilla("ficha"),
	"vendedor": cargarPlantilla("vendedor"),
	"lugares":  cargarPlantilla("lugares"),
}

// renderizar executes the template into a buffer before writing anything, so
// a failure halfway through the page becomes a clean 500 instead of half a
// page served with a 200.
func renderizar(w http.ResponseWriter, estado int, pagina string, datos datosPagina) {
	var buf bytes.Buffer
	if err := plantillas[pagina].ExecuteTemplate(&buf, "base.html", datos); err != nil {
		log.Printf("error rendering %s: %v", pagina, err)
		http.Error(w, "Error interno", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(estado)
	_, _ = buf.WriteTo(w)
}
