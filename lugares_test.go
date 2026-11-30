package main

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// These tests read the bundled GeoNames data, which never leaves the
// binary: they need no network.

func TestTheBundledDataIsWholeAndMatchesGeoNames(t *testing.T) {
	ind, err := lugaresES()
	if err != nil {
		t.Fatal(err)
	}
	// What the issue measured on the downloaded file: 37,867 rows and
	// 11,150 postal codes.
	if len(ind.codigos) != 11150 {
		t.Errorf("%d postal codes, want 11150", len(ind.codigos))
	}
	filas := 0
	for _, l := range ind.lugares {
		filas += int(l.filas)
	}
	if filas != 37867 {
		t.Errorf("%d rows, want 37867", filas)
	}
}

func TestPlacesTypedByHandResolveToTheRightPoint(t *testing.T) {
	for _, c := range []struct {
		texto, valor string
		cerca        punto
	}{
		{"Bilbao", "Bilbao (Vizcaya)", punto{43.2630, -2.9350}},
		{"  bilbao ", "Bilbao (Vizcaya)", punto{43.2630, -2.9350}},
		{"SEVILLA", "Sevilla (Sevilla)", punto{37.3891, -5.9845}},
		{"Sevilla (Sevilla)", "Sevilla (Sevilla)", punto{37.3891, -5.9845}},
		{"Alicante", "Alicante/Alacant (Alicante)", punto{38.3452, -0.4810}},
		{"Alacant", "Alicante/Alacant (Alicante)", punto{38.3452, -0.4810}},
		{"Vitoria", "Vitoria-Gasteiz (Álava)", punto{42.8467, -2.6716}},
		{"Donostia", "Donostia / San Sebastián (Guipúzcoa)", punto{43.3183, -1.9812}},
		{"almeria", "Almería (Almería)", punto{36.8340, -2.4637}},
		{"Gijon", "Gijón (Asturias)", punto{43.5322, -5.6611}},
		{"L'Alcudia", "Alcudia, L' (Valencia)", punto{39.1951, -0.5059}},
		{"La Zarza, Badajoz", "La Zarza (Badajoz)", punto{38.8170, -6.2150}},
		{"Lérida", "Lleida (Lleida)", punto{41.6176, 0.6200}},
		{"La Coruña", "A Coruña (A Coruña)", punto{43.3623, -8.4115}},
	} {
		u, _, _, ok := resolverUbicacion(c.texto)
		if !ok || u.Valor != c.valor || u.Nombre != c.valor || u.Punto == nil {
			t.Errorf("%q: got %q, %v", c.texto, u.Valor, ok)
			continue
		}
		if d := distanciaKm(*u.Punto, c.cerca); d > 5 {
			t.Errorf("%q: %.1f km from where it is", c.texto, d)
		}
	}
}

func TestPostalCodesResolveToTheirOwnPoint(t *testing.T) {
	for texto, want := range map[string]string{"48001": "48001 Bilbao", "8001": "08001 Barcelona", "41001": "41001 Sevilla", "04002": "04002 Almería"} {
		u, _, _, ok := resolverUbicacion(texto)
		if !ok || u.Nombre != want || u.Valor != want[:5] {
			t.Errorf("%q: %q (%q), %v", texto, u.Nombre, u.Valor, ok)
		}
	}
	if _, _, _, ok := resolverUbicacion("00000"); ok {
		t.Error("an unknown postal code is no place")
	}
}

func TestSeveralPlacesMakeTheUserChoose(t *testing.T) {
	u, opciones, mas, ok := resolverUbicacion("La Zarza")
	if ok || u.Valor != "" || mas || len(opciones) < 2 {
		t.Fatalf("got %q, %d options, %v", u.Valor, len(opciones), ok)
	}
	for _, o := range opciones {
		if !strings.Contains(o.Nombre, "Zarza") || o.Punto == nil {
			t.Errorf("option %q", o.Nombre)
		}
		// Each option is a place of its own.
		if u, _, _, ok := resolverUbicacion(o.Valor); !ok || u.Valor != o.Valor {
			t.Errorf("%q does not resolve back to itself", o.Valor)
		}
	}
	// Madrid the city comes before the hamlet in Almería.
	if _, opciones, _, _ := resolverUbicacion("Madrid"); len(opciones) < 2 || opciones[0].Nombre != "Madrid (Madrid)" {
		t.Errorf("biggest first: %v", opciones)
	}
	if _, opciones, mas, _ := resolverUbicacion("San"); len(opciones) != maxOpciones || !mas {
		t.Errorf("a short text lists %d places, more=%v", len(opciones), mas)
	}
}

func TestCoordinatesAreTakenAsTheyAre(t *testing.T) {
	for texto, valor := range map[string]string{
		"43.263,-2.935":      "43.2630,-2.9350",
		"43.26304, -2.93501": "43.2630,-2.9350",
		"43,263 -2,935":      "43.2630,-2.9350",
		"43,263; -2,935":     "43.2630,-2.9350",
		"-0.00001,0":         "0.0000,0.0000",
		"28.1,-15.4":         "28.1000,-15.4000",
	} {
		u, _, _, ok := resolverUbicacion(texto)
		if !ok || u.Valor != valor || u.Punto == nil {
			t.Errorf("%q: %q, %v", texto, u.Valor, ok)
		}
	}
	for _, texto := range []string{"91,0", "45,181", "43.2.6,-2"} {
		if _, _, _, ok := resolverUbicacion(texto); ok {
			t.Errorf("%q is no point", texto)
		}
	}
}

func TestTheDefaultTheIPAndNonsense(t *testing.T) {
	if u, _, _, ok := resolverUbicacion(""); !ok || u.Elegida() || u.Punto == nil || *u.Punto != puntoPorDefecto {
		t.Errorf("default: %+v", u)
	}
	if u, _, _, ok := resolverUbicacion("IP"); !ok || u.Valor != "ip" || u.Punto != nil || !u.Elegida() {
		t.Errorf("ip: %+v", u)
	}
	for _, texto := range []string{"Zzzzzz", "!!!", strings.Repeat("a", limiteUbicacion+1)} {
		if _, opciones, _, ok := resolverUbicacion(texto); ok || len(opciones) != 0 {
			t.Errorf("%q matched something", texto)
		}
	}
}

func TestNamesAreComparedWithoutAccentsOrPunctuation(t *testing.T) {
	for entrada, want := range map[string]string{
		"Alcalá de Henares": "alcala de henares",
		"L'Hospitalet":      "l hospitalet",
		"Col·legi":          "collegi",
		"  A  Coruña ":      "a coruna",
		"ÁVILA":             "avila",
	} {
		if got := normalizar(entrada); got != want {
			t.Errorf("%q: %q", entrada, got)
		}
	}
}

func zipDePrueba(t *testing.T, nombre, contenido string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, err := z.Create(nombre)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(contenido))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestTheReaderSkipsBrokenRowsAndRefusesBrokenFiles(t *testing.T) {
	ind, err := leerGeoNames(zipDePrueba(t, "ES.txt", strings.Join([]string{
		"ES\t48001\tBilbao\tPais Vasco\tPV\tVizcaya\tBI\tBilbao\t48020\t43.2633\t-2.9286\t4",
		"ES\t48002\tBilbao\tPais Vasco\tPV\tVizcaya\tBI\tBilbao\t48020\t43.2621\t-2.9336\t4",
		"ES\t99999\tRoto\tX\tX\tX\tX\tX\tX\tno\t-2\t4",
		"ES\t\tSin codigo\tX\tX\tX\tX\tX\tX\t1\t2\t4",
		"demasiado corta",
		"",
	}, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if len(ind.lugares) != 1 || len(ind.codigos) != 2 || ind.lugares[0].filas != 2 {
		t.Errorf("%d places, %d codes", len(ind.lugares), len(ind.codigos))
	}
	for _, datos := range [][]byte{nil, []byte("not a zip"), zipDePrueba(t, "readme.txt", "x"), zipDePrueba(t, "ES.txt", "nada\n")} {
		if _, err := leerGeoNames(datos); err == nil {
			t.Error("a broken file should fail")
		}
	}
}

func TestTheCentreIsARealPointAndIgnoresStrays(t *testing.T) {
	puntos := []punto{{43.26, -2.93}, {43.27, -2.92}, {43.25, -2.94}, {42.0, -1.0}}
	c := centro(puntos)
	if c != puntos[0] {
		t.Errorf("got %v", c)
	}
}
