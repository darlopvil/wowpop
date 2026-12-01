package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestTheLimitAllowsABurstAndRefills(t *testing.T) {
	l := nuevoLimitador(3, 1) // one a second
	ahora := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	l.ahora = func() time.Time { return ahora }
	for i := 0; i < 3; i++ {
		if _, ok := l.tomar("1.2.3.4"); !ok {
			t.Fatalf("request %d of the burst refused", i)
		}
	}
	espera, ok := l.tomar("1.2.3.4")
	if ok || espera != time.Second {
		t.Fatalf("over the burst: %v, wait %v", ok, espera)
	}
	if _, ok := l.tomar("5.6.7.8"); !ok {
		t.Error("another IP has its own bucket")
	}
	ahora = ahora.Add(time.Second)
	if _, ok := l.tomar("1.2.3.4"); !ok {
		t.Error("a second later there is one more")
	}
	ahora = ahora.Add(time.Hour)
	for i := 0; i < 3; i++ {
		if _, ok := l.tomar("1.2.3.4"); !ok {
			t.Fatal("the bucket never holds more than its capacity, but fills up to it")
		}
	}
	if _, ok := l.tomar("1.2.3.4"); ok {
		t.Error("never more than the capacity")
	}
}

func TestTheLimitForgetsIPsBeforeGrowingTooMuch(t *testing.T) {
	l := nuevoLimitador(capacidadPeticiones, ritmoPeticiones)
	ahora := time.Now()
	l.ahora = func() time.Time { return ahora }
	for i := 0; i < maxIPs+10; i++ {
		l.tomar("10.0." + strconv.Itoa(i/256) + "." + strconv.Itoa(i%256))
	}
	if len(l.cubetas) > maxIPs {
		t.Errorf("%d buckets", len(l.cubetas))
	}
}

func TestTheVisitorIPComesFromTheProxyOnly(t *testing.T) {
	for _, c := range []struct{ remota, real, want string }{
		{"172.18.0.5:41000", "203.0.113.7", "203.0.113.7"},
		{"127.0.0.1:41000", "203.0.113.7", "203.0.113.7"},
		{"172.18.0.5:41000", "", "172.18.0.5"},
		{"172.18.0.5:41000", "no es una ip", "172.18.0.5"},
		{"198.51.100.2:41000", "203.0.113.7", "198.51.100.2"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.remota
		if c.real != "" {
			r.Header.Set("X-Real-IP", c.real)
		}
		if got := ipVisitante(r); got != c.want {
			t.Errorf("%s with %q: %q, want %q", c.remota, c.real, got, c.want)
		}
	}
	var vista string
	conIP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { vista = ipDe(r.Context()) })).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if vista != "192.0.2.1" {
		t.Errorf("the IP in the context: %q", vista)
	}
}
