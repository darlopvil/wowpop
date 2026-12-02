package main

import (
	"context"
	"math"
	"net"
	"net/http"
	"sync"
	"time"
)

// Limits per visitor IP. They count requests that really go to Wallapop,
// so pages from the cache are always free. SimpleEbay, run on the same
// server, allows 30 pages at once and 30 a minute, a page there costing
// one or two requests; a wowpop page costs between one and ten (a sorted
// search), so the limit counts requests instead: 60 at once, six of the
// costliest pages, refilled at 30 a minute like SimpleEbay.
//
// "Recargar", which skips the cache, has its own limit: 5 at once and 5 a
// minute. Past it, the page simply comes from the cache.
//
// Photos have their own, counted apart because they go to the image server
// and every one goes out: wowpop keeps no photos, the browser does. A page
// shows at most about 80 (78 cards of a sorted search, or a listing's 20
// photos and their thumbnails), so the limit is four such pages at once
// and two a minute. Without it, anyone could make wowpop fetch photos
// endlessly and get its IP blocked by the image server.

const (
	capacidadPeticiones = 60
	ritmoPeticiones     = 30.0 / 60 // a second
	capacidadRecargas   = 5
	ritmoRecargas       = 5.0 / 60
	capacidadFotos      = 4 * 80
	ritmoFotos          = 2 * 80.0 / 60
	// maxIPs bounds the memory of the limits; past it, the IPs not seen
	// for longest are forgotten.
	maxIPs = 10000
)

// limitador is a token bucket per IP.
type limitador struct {
	mu        sync.Mutex
	cubetas   map[string]*cubeta
	capacidad float64
	ritmo     float64
	ahora     func() time.Time
}

type cubeta struct {
	fichas float64
	hora   time.Time
}

func nuevoLimitador(capacidad, ritmo float64) *limitador {
	return &limitador{cubetas: map[string]*cubeta{}, capacidad: capacidad, ritmo: ritmo, ahora: time.Now}
}

// tomar takes one request from ip's bucket. When there is none, it says
// how long until there is.
func (l *limitador) tomar(ip string) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ahora := l.ahora()
	c := l.cubetas[ip]
	if c == nil {
		if len(l.cubetas) >= maxIPs {
			l.olvidar(ahora)
		}
		c = &cubeta{fichas: l.capacidad, hora: ahora}
		l.cubetas[ip] = c
	}
	c.fichas = math.Min(l.capacidad, c.fichas+ahora.Sub(c.hora).Seconds()*l.ritmo)
	c.hora = ahora
	if c.fichas < 1 {
		return time.Duration((1 - c.fichas) / l.ritmo * float64(time.Second)), false
	}
	c.fichas--
	return 0, true
}

// olvidar drops the buckets already full again, which are the same as
// new ones, and if that is not enough, half of all of them.
func (l *limitador) olvidar(ahora time.Time) {
	lleno := time.Duration(l.capacidad / l.ritmo * float64(time.Second))
	for ip, c := range l.cubetas {
		if ahora.Sub(c.hora) >= lleno {
			delete(l.cubetas, ip)
		}
	}
	for ip := range l.cubetas {
		if len(l.cubetas) < maxIPs/2 {
			break
		}
		delete(l.cubetas, ip)
	}
}

type claveIP struct{}

// conIP puts the visitor's IP in the request's context. Behind the reverse
// proxy every connection comes from the proxy, so the IP is taken from
// X-Real-IP, which the proxy sets, but only when the connection comes from
// a private address: from anywhere else the header could be made up.
func conIP(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), claveIP{}, ipVisitante(r))))
	})
}

func ipVisitante(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remota := net.ParseIP(host)
	if remota != nil && (remota.IsPrivate() || remota.IsLoopback()) {
		if real := net.ParseIP(r.Header.Get("X-Real-IP")); real != nil {
			return real.String()
		}
	}
	return host
}

func ipDe(ctx context.Context) string {
	ip, _ := ctx.Value(claveIP{}).(string)
	return ip
}
