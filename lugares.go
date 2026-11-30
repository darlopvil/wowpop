package main

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Locations. Wallapop sorts and filters by distance from a point, and the
// point decides much of what a search shows even without a radius. The
// user chooses it, and wowpop works it out by itself: it never asks
// Wallapop's place suggestions or any other geocoder. The choice travels in
// the URL as "ubicacion", in one of these forms:
//
//	(none)               the default point, Puerta del Sol
//	ip                   no point at all: Wallapop places the IP the
//	                     instance connects from, not the visitor's
//	37.3886,-5.9823      coordinates, kept to four decimals (about 11 m),
//	                     the precision of the postal code data
//	41001                a Spanish postal code
//	Sevilla (Sevilla)    a place and its province, as wowpop names them
//
// Anything else is taken as typed by hand and looked up among the places:
// one match goes to its own address, several make the user choose.
//
// Places and postal codes are GeoNames' postal codes for Spain (CC BY 4.0),
// bundled exactly as downloaded and read the first time they are needed.

//go:embed datos/geonames-ES.zip
var geonamesES []byte

// punto is a latitude and longitude.
type punto struct{ Lat, Lon float64 }

// Puerta del Sol, Madrid. It is what the website sends when "Madrid" is
// chosen as the location, and wowpop sends it until the user picks another,
// so Wallapop never locates anyone by IP unasked.
var puntoPorDefecto = punto{40.4165, -3.70256}

// ubicacion is where a search is made from: Valor is what goes in the URL,
// "" for the default point, and Nombre what the page shows. Punto is nil
// when Wallapop is left to place the instance's IP.
type ubicacion struct {
	Valor, Nombre string
	Punto         *punto
}

// Elegida says the user chose a location: only then are the nearest first
// order and the radius offered.
func (u ubicacion) Elegida() bool { return u.Valor != "" }

var ubicacionPorDefecto = ubicacion{Nombre: "Madrid, por defecto", Punto: &puntoPorDefecto}

// limiteUbicacion is longer than any real place name and province.
const limiteUbicacion = 120

// maxOpciones is how many places a choice page lists, as many as a page of
// results; past that, the user is asked to say more.
const maxOpciones = 40

// reCoordenadas is a latitude and a longitude typed by hand: with dots or,
// separated by a space or a semicolon, with Spanish decimal commas.
var reCoordenadas = regexp.MustCompile(`^(-?[0-9]{1,2}(?:[.,][0-9]{1,10})?)\s*[,; ]\s*(-?[0-9]{1,3}(?:[.,][0-9]{1,10})?)$`)

var reCodigoPostal = regexp.MustCompile(`^[0-9]{4,5}$`)

// resolverUbicacion turns the value of "ubicacion" into a location. When
// several places match, they come back as opciones, the biggest first; with
// neither, nothing matched. mas says more places matched than listed.
func resolverUbicacion(texto string) (u ubicacion, opciones []ubicacion, mas, hallada bool) {
	texto = strings.Join(strings.Fields(texto), " ")
	switch {
	case texto == "":
		return ubicacionPorDefecto, nil, false, true
	case utf8.RuneCountInString(texto) > limiteUbicacion:
		return ubicacion{}, nil, false, false
	case strings.EqualFold(texto, "ip"):
		return ubicacion{Valor: "ip", Nombre: "la IP del servidor"}, nil, false, true
	}
	if m := reCoordenadas.FindStringSubmatch(texto); m != nil {
		lat, err1 := strconv.ParseFloat(strings.Replace(m[1], ",", ".", 1), 64)
		lon, err2 := strconv.ParseFloat(strings.Replace(m[2], ",", ".", 1), 64)
		if err1 != nil || err2 != nil || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
			return ubicacion{}, nil, false, false
		}
		p := punto{math.Round(lat*1e4) / 1e4, math.Round(lon*1e4) / 1e4}
		// -0.0000 and 0.0000 are the same point and must be the same URL.
		if p.Lat == 0 {
			p.Lat = 0
		}
		if p.Lon == 0 {
			p.Lon = 0
		}
		valor := strconv.FormatFloat(p.Lat, 'f', 4, 64) + "," + strconv.FormatFloat(p.Lon, 'f', 4, 64)
		return ubicacion{Valor: valor, Nombre: strings.Replace(valor, ",", ", ", 1), Punto: &p}, nil, false, true
	}

	indice, err := lugaresES()
	if err != nil {
		log.Printf("places: %v", err)
		return ubicacion{}, nil, false, false
	}
	if reCodigoPostal.MatchString(texto) {
		codigo := fmt.Sprintf("%05s", texto)
		c, ok := indice.codigoPostal(codigo)
		if !ok {
			return ubicacion{}, nil, false, false
		}
		p := c.punto
		return ubicacion{Valor: codigo, Nombre: codigo + " " + c.nombre, Punto: &p}, nil, false, true
	}
	encontrados := indice.buscar(texto)
	switch {
	case len(encontrados) == 1:
		return indice.ubicacion(encontrados[0]), nil, false, true
	case len(encontrados) == 0:
		return ubicacion{}, nil, false, false
	}
	if len(encontrados) > maxOpciones {
		encontrados, mas = encontrados[:maxOpciones], true
	}
	for _, i := range encontrados {
		opciones = append(opciones, indice.ubicacion(i))
	}
	return ubicacion{}, opciones, mas, false
}

// The index keeps what lookups need and little else: the data is about
// 37,900 rows, and the instance runs in a few tens of MB.
type indiceLugares struct {
	lugares []lugar
	// formas are every normalised way of writing every place's name,
	// sorted, so exact names and names that start with a text are both a
	// binary search away.
	formas []forma
	// zonas are the provinces and regions, as shown and normalised;
	// places point to them.
	zonas, zonasNorm []string
	// codigos are the postal codes, sorted.
	codigos []codigoPostal
}

// lugar is a place: every row of the data with the same name in the same
// province, which in GeoNames is one town and its postal codes.
type lugar struct {
	Nombre string
	punto
	// filas is how many rows it had, to list towns before hamlets.
	filas                int32
	provincia, comunidad uint8
}

type forma struct {
	texto string
	lugar int32
	// propia says texto is the place's own name, not another way of
	// writing it.
	propia bool
}

type codigoPostal struct {
	codigo, nombre string
	punto
}

func (ind *indiceLugares) etiqueta(i int) string {
	return ind.lugares[i].Nombre + " (" + ind.zonas[ind.lugares[i].provincia] + ")"
}

func (ind *indiceLugares) ubicacion(i int) ubicacion {
	p := ind.lugares[i].punto
	e := ind.etiqueta(i)
	return ubicacion{Valor: e, Nombre: e, Punto: &p}
}

// codigoPostal finds a postal code.
func (ind *indiceLugares) codigoPostal(codigo string) (codigoPostal, bool) {
	i := sort.Search(len(ind.codigos), func(i int) bool { return ind.codigos[i].codigo >= codigo })
	if i < len(ind.codigos) && ind.codigos[i].codigo == codigo {
		return ind.codigos[i], true
	}
	return codigoPostal{}, false
}

var (
	cargaLugares sync.Once
	indiceES     *indiceLugares
	errLugares   error
)

// lugaresES reads the bundled places once, the first time a location is
// looked up.
func lugaresES() (*indiceLugares, error) {
	cargaLugares.Do(func() {
		indiceES, errLugares = leerGeoNames(geonamesES)
	})
	return indiceES, errLugares
}

// maxTextoGeoNames bounds ES.txt, about 3.2 MB.
const maxTextoGeoNames = 16 << 20

// filaGeoNames is one row of ES.txt, its strings pointing into the text.
type filaGeoNames struct {
	codigo, nombre, municipio string
	// clave is the normalised name and the province code: rows with the
	// same clave are one place.
	clave                string
	provincia, comunidad uint8
	punto
}

// leerGeoNames reads ES.txt out of a GeoNames postal code zip: tab
// separated, with the postal code, place name, region, region code,
// province, province code, municipality, municipality code, latitude,
// longitude and accuracy. The text is read whole into one string and the
// rows point into it, so reading costs a few MB for a moment and the index
// keeps only copies of what it needs.
func leerGeoNames(datos []byte) (*indiceLugares, error) {
	texto, err := textoGeoNames(datos)
	if err != nil {
		return nil, err
	}

	ind := &indiceLugares{}
	zona := map[string]uint8{}
	numeroZona := func(nombre string) (uint8, error) {
		if n, ok := zona[nombre]; ok {
			return n, nil
		}
		if len(ind.zonas) > math.MaxUint8 {
			return 0, errors.New("too many provinces and regions")
		}
		n := uint8(len(ind.zonas))
		nombre = strings.Clone(nombre)
		zona[nombre] = n
		ind.zonas = append(ind.zonas, nombre)
		ind.zonasNorm = append(ind.zonasNorm, normalizar(nombre))
		return n, nil
	}

	filas := make([]filaGeoNames, 0, strings.Count(texto, "\n")+1)
	var c [12]string
	for linea := range strings.SplitSeq(texto, "\n") {
		n := 0
		for campo := range strings.SplitSeq(strings.TrimSuffix(linea, "\r"), "\t") {
			if n == len(c) {
				break
			}
			c[n] = campo
			n++
		}
		if n < 11 || c[1] == "" || c[2] == "" {
			continue
		}
		lat, err1 := strconv.ParseFloat(c[9], 64)
		lon, err2 := strconv.ParseFloat(c[10], 64)
		if err1 != nil || err2 != nil {
			continue
		}
		prov, err := numeroZona(c[5])
		if err != nil {
			return nil, err
		}
		com, err := numeroZona(c[3])
		if err != nil {
			return nil, err
		}
		filas = append(filas, filaGeoNames{
			codigo: c[1], nombre: c[2], municipio: c[7],
			clave:     normalizar(c[2]) + "\x00" + c[6],
			provincia: prov, comunidad: com,
			punto: punto{lat, lon},
		})
	}
	if len(filas) == 0 {
		return nil, errors.New("no places in the GeoNames data")
	}

	// Places: runs of rows with the same clave, in the order they first
	// appear in the data.
	orden := make([]int32, len(filas))
	for i := range orden {
		orden[i] = int32(i)
	}
	sort.SliceStable(orden, func(a, b int) bool { return filas[orden[a]].clave < filas[orden[b]].clave })
	lugarDe := make([]int32, len(filas))
	var puntos []punto
	for inicio := 0; inicio < len(orden); {
		fin := inicio + 1
		for fin < len(orden) && filas[orden[fin]].clave == filas[orden[inicio]].clave {
			fin++
		}
		grupo := orden[inicio:fin]
		puntos = puntos[:0]
		var nombres, municipios []string
		for _, f := range grupo {
			puntos = append(puntos, filas[f].punto)
			nombres = append(nombres, filas[f].nombre)
			municipios = append(municipios, filas[f].municipio)
		}
		primera := filas[grupo[0]]
		nombre := strings.Clone(mejorNombre(nombres, municipios))
		i := int32(len(ind.lugares))
		ind.lugares = append(ind.lugares, lugar{
			Nombre:    nombre,
			punto:     centro(puntos),
			filas:     int32(len(grupo)),
			provincia: primera.provincia,
			comunidad: primera.comunidad,
		})
		propia := normalizar(nombre)
		for _, f := range formasDeNombre(nombres) {
			ind.formas = append(ind.formas, forma{texto: f, lugar: i, propia: f == propia})
		}
		for _, f := range grupo {
			lugarDe[f] = i
		}
		inicio = fin
	}
	sort.Slice(ind.formas, func(a, b int) bool {
		if ind.formas[a].texto != ind.formas[b].texto {
			return ind.formas[a].texto < ind.formas[b].texto
		}
		return ind.formas[a].lugar < ind.formas[b].lugar
	})

	// Postal codes: runs of rows with the same code. The name shown with
	// it is that of the first place the data lists for it.
	sort.SliceStable(orden, func(a, b int) bool {
		fa, fb := filas[orden[a]], filas[orden[b]]
		if fa.codigo != fb.codigo {
			return fa.codigo < fb.codigo
		}
		return orden[a] < orden[b]
	})
	for inicio := 0; inicio < len(orden); {
		fin := inicio + 1
		for fin < len(orden) && filas[orden[fin]].codigo == filas[orden[inicio]].codigo {
			fin++
		}
		puntos = puntos[:0]
		for _, f := range orden[inicio:fin] {
			puntos = append(puntos, filas[f].punto)
		}
		primera := orden[inicio]
		ind.codigos = append(ind.codigos, codigoPostal{
			codigo: strings.Clone(filas[primera].codigo),
			nombre: ind.lugares[lugarDe[primera]].Nombre,
			punto:  centro(puntos),
		})
		inicio = fin
	}
	return ind, nil
}

// textoGeoNames is ES.txt from the zip, as one string.
func textoGeoNames(datos []byte) (string, error) {
	z, err := zip.NewReader(bytes.NewReader(datos), int64(len(datos)))
	if err != nil {
		return "", err
	}
	for _, f := range z.File {
		if f.Name != "ES.txt" {
			continue
		}
		if f.UncompressedSize64 > maxTextoGeoNames {
			return "", errors.New("ES.txt is too big")
		}
		r, err := f.Open()
		if err != nil {
			return "", err
		}
		defer r.Close()
		var b strings.Builder
		b.Grow(int(f.UncompressedSize64))
		if _, err := io.Copy(&b, io.LimitReader(r, maxTextoGeoNames)); err != nil {
			return "", err
		}
		return b.String(), nil
	}
	return "", errors.New("no ES.txt in the GeoNames zip")
}

// centro is the point of the group nearest the median latitude and
// longitude: always a real point of the data, and a stray postal code
// filed far away does not drag it.
func centro(puntos []punto) punto {
	lats := make([]float64, len(puntos))
	lons := make([]float64, len(puntos))
	for i, p := range puntos {
		lats[i], lons[i] = p.Lat, p.Lon
	}
	sort.Float64s(lats)
	sort.Float64s(lons)
	m := punto{lats[len(lats)/2], lons[len(lons)/2]}
	mejor := puntos[0]
	for _, p := range puntos[1:] {
		if distanciaKm(m, p) < distanciaKm(m, mejor) {
			mejor = p
		}
	}
	return mejor
}

// distanciaKm is the great-circle distance between two points.
func distanciaKm(a, b punto) float64 {
	const radio = 6371
	la1, la2 := a.Lat*math.Pi/180, b.Lat*math.Pi/180
	dla, dlo := la2-la1, (b.Lon-a.Lon)*math.Pi/180
	h := math.Sin(dla/2)*math.Sin(dla/2) + math.Cos(la1)*math.Cos(la2)*math.Sin(dlo/2)*math.Sin(dlo/2)
	return 2 * radio * math.Asin(math.Sqrt(h))
}

// mejorNombre picks how to show a place: the most common spelling among its
// rows, or a municipality's when it is the same name with its accents
// (GeoNames writes "Almeria" for the place and "Almería" for the
// municipality).
func mejorNombre(nombres, municipios []string) string {
	mejor, veces := "", 0
	for _, n := range nombres {
		v := 0
		for _, otro := range nombres {
			if otro == n {
				v++
			}
		}
		if v > veces || (v == veces && n < mejor) {
			mejor, veces = n, v
		}
	}
	elegido := mejor
	for _, m := range municipios {
		if m == "" || normalizar(m) != normalizar(mejor) {
			continue
		}
		if noASCII(m) > noASCII(elegido) || (noASCII(m) == noASCII(elegido) && elegido != mejor && m < elegido) {
			elegido = m
		}
	}
	return elegido
}

func noASCII(s string) int {
	n := 0
	for _, r := range s {
		if r > unicode.MaxASCII {
			n++
		}
	}
	return n
}

// articulos are the articles GeoNames moves behind the name ("Alcudia,
// L'", "Escorial, El"), which people type in front.
var articulos = map[string]bool{
	"el": true, "la": true, "los": true, "las": true, "lo": true,
	"l": true, "els": true, "les": true, "es": true, "sa": true, "ses": true, "s": true,
	"a": true, "o": true, "as": true, "os": true, "era": true,
}

// formasDeNombre lists the normalised ways of writing a place's names: as
// they are, each half of the bilingual ones ("Alicante/Alacant"), and with
// the article in front.
func formasDeNombre(nombres []string) []string {
	var formas []string
	anadir := func(s string) {
		if n := normalizar(s); n != "" && !slices.Contains(formas, n) {
			formas = append(formas, n)
		}
	}
	for _, nombre := range nombres {
		anadir(nombre)
		for _, parte := range strings.Split(nombre, "/") {
			anadir(parte)
			base, _, _ := strings.Cut(parte, " (")
			if i := strings.LastIndex(base, ", "); i > 0 {
				if art := normalizar(base[i+2:]); articulos[art] {
					anadir(art + " " + base[:i])
				}
			}
		}
	}
	return formas
}

// buscar finds the places a typed text means. "Name, province" and "Name
// (province)", which is also how wowpop names places, narrow the name to a
// province or region. Exact names come first; failing those, names that
// start with the text. The result is sorted with the biggest places first.
func (ind *indiceLugares) buscar(texto string) []int {
	nombre, zona := texto, ""
	if i := strings.LastIndex(texto, " ("); i > 0 && strings.HasSuffix(texto, ")") {
		nombre, zona = texto[:i], texto[i+2:len(texto)-1]
	} else if i := strings.LastIndex(texto, ","); i > 0 {
		nombre, zona = texto[:i], texto[i+1:]
	}
	n, z := normalizar(nombre), normalizar(zona)
	if alias, ok := provinciasAlias[z]; ok {
		z = alias
	}
	hallados, exacto := ind.coincidencias(n, z)
	// A name and its province is one place, even if another place there
	// can also be written that way.
	if exacto >= 0 && z != "" {
		return []int{exacto}
	}
	// A comma can belong to the name itself ("Alcudia, L'"): when the part
	// after it narrows to nothing, try the whole text as a name.
	if len(hallados) == 0 && z != "" {
		hallados, _ = ind.coincidencias(normalizar(texto), "")
	}
	// Provincial capitals by their province's other name: Lérida, La Coruña.
	if alias, ok := provinciasAlias[n]; ok && len(hallados) == 0 {
		hallados, _ = ind.coincidencias(alias, z)
	}
	sort.SliceStable(hallados, func(a, b int) bool {
		la, lb := ind.lugares[hallados[a]], ind.lugares[hallados[b]]
		if la.filas != lb.filas {
			return la.filas > lb.filas
		}
		return ind.etiqueta(hallados[a]) < ind.etiqueta(hallados[b])
	})
	return hallados
}

// coincidencias are the places that can be written n, or failing that
// whose name starts with n, in the province or region z if there is one.
// exacto is the one among them whose own name is n, or -1.
func (ind *indiceLugares) coincidencias(n, z string) (hallados []int, exacto int) {
	exacto = -1
	if n == "" {
		return nil, exacto
	}
	enZona := func(i int32) bool {
		l := ind.lugares[i]
		return z == "" || ind.zonasNorm[l.provincia] == z || ind.zonasNorm[l.comunidad] == z
	}
	vistos := map[int32]bool{}
	desde := sort.Search(len(ind.formas), func(i int) bool { return ind.formas[i].texto >= n })
	for _, f := range ind.formas[desde:] {
		if f.texto != n {
			break
		}
		if enZona(f.lugar) && !vistos[f.lugar] {
			vistos[f.lugar] = true
			hallados = append(hallados, int(f.lugar))
			if f.propia {
				exacto = int(f.lugar)
			}
		}
	}
	if len(hallados) > 0 {
		return hallados, exacto
	}
	prefijo := n + " "
	desde = sort.Search(len(ind.formas), func(i int) bool { return ind.formas[i].texto >= prefijo })
	for _, f := range ind.formas[desde:] {
		if !strings.HasPrefix(f.texto, prefijo) {
			break
		}
		if enZona(f.lugar) && !vistos[f.lugar] {
			vistos[f.lugar] = true
			hallados = append(hallados, int(f.lugar))
		}
	}
	return hallados, exacto
}

// provinciasAlias are the other names of the provinces and regions people
// type, pointing to the one GeoNames uses, normalised.
var provinciasAlias = map[string]string{
	"bizkaia": "vizcaya", "gipuzkoa": "guipuzcoa", "araba": "alava", "araba alava": "alava",
	"illes balears": "baleares", "islas baleares": "baleares", "balears": "baleares",
	"la coruna": "a coruna", "coruna": "a coruna", "castello": "castellon", "alacant": "alicante",
	"lerida": "lleida", "gerona": "girona", "orense": "ourense", "nafarroa": "navarra",
	"tenerife": "santa cruz de tenerife", "gran canaria": "las palmas", "rioja": "la rioja",
	"euskadi": "pais vasco", "catalunya": "cataluna", "comunitat valenciana": "comunidad valenciana",
	"castilla y leon": "castilla leon",
}

// plegado takes the accents off the letters of Spain's languages.
var plegado = map[rune]rune{
	'á': 'a', 'à': 'a', 'â': 'a', 'ä': 'a', 'ã': 'a', 'ª': 'a',
	'é': 'e', 'è': 'e', 'ê': 'e', 'ë': 'e',
	'í': 'i', 'ì': 'i', 'î': 'i', 'ï': 'i',
	'ó': 'o', 'ò': 'o', 'ô': 'o', 'ö': 'o', 'õ': 'o', 'º': 'o',
	'ú': 'u', 'ù': 'u', 'û': 'u', 'ü': 'u',
	'ñ': 'n', 'ç': 'c',
}

// normalizar makes names comparable: lower case, no accents, and anything
// that is not a letter or a digit turned into single spaces. The Catalan
// middle dot is dropped, so "Col·legi" and "Collegi" are the same.
func normalizar(s string) string {
	var b strings.Builder
	espacio := false
	for _, r := range strings.ToLower(s) {
		if p, ok := plegado[r]; ok {
			r = p
		}
		switch {
		case r == '·':
			continue
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if espacio && b.Len() > 0 {
				b.WriteByte(' ')
			}
			espacio = false
			b.WriteRune(r)
		default:
			espacio = true
		}
	}
	return b.String()
}
