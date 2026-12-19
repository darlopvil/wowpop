<p align="center">
  <img src="static/favicon.svg" alt="" width="96" height="96">
</p>

# wowpop

A privacy-friendly frontend for [Wallapop](https://es.wallapop.com/) Spain.
Browse second-hand listings without needing JavaScript, without trackers and
without your browser ever talking to Wallapop.

This repository is the source code of a private instance, built for personal
use. No public instance is offered. Issues are welcome.

## Features

What you can do:

- Search Wallapop Spain by relevance, newest, cheapest or most expensive
  first, 40 listings a page, with numbered pages you can go back to; the
  same search typed again keeps its pages. Sorted searches show every
  result, even uncommon ones (see below).
- Search from where you choose: a town (with or without accents, in either
  language of bilingual names, or as "town, province"), a postal code or a
  pair of coordinates, or let Wallapop place the instance's IP. When a name
  fits several places, you pick one from a list. With a location come
  nearest first and a radius of up to 1000 km. Until you choose, searches
  are made from Madrid, so Wallapop never locates anyone by IP unasked.
- Narrow a search with a fold-out filters form built from the filters
  Wallapop itself offers for each category: category and subcategory,
  condition, price range, shipping, warranty, date published and colour.
- Open a listing: a photo gallery with arrows and thumbnails, each photo
  opening full size in a new tab; price, condition, details, description,
  categories, views, favourites and date; reserved, sold and expired labels;
  the seller's rating, reviews and sales; and a button to buy or message on
  Wallapop. The city opens the area of its postal code in your device's own
  maps app (a `geo:` link), without asking anyone.
- Open a seller's profile: rating, reviews, sales and purchases, and all
  their listings, page by page.
- Listings and profiles live at the same paths as on the website, so a
  redirect extension only has to change the host.
- Open again what you saw a moment ago instantly: pages come from memory
  for a while, say how old they are, and can be reloaded.
- Watch it with an uptime monitor: one health check that costs nothing and
  one that does what a visitor does (see "Health checks").

How it does it:

- No JavaScript: everything works with scripts turned off.
- Your browser never contacts Wallapop or any third party: styles, fonts and
  icons are served by the instance itself.
- No accounts, no cookies and no trackers.
- Wallapop receives no identifier of your device: no cookies, no device id,
  no app version.
- Wallapop is asked as little as possible: answers are kept in memory for a
  while, identical requests go out once, each visitor has a limit, and
  wowpop backs off when Wallapop pushes back (see "Caching and limits").
- Places are looked up in data bundled with wowpop, never in a third-party
  service, and searches, slugs and ids are never written to the logs.
- Lightweight: the first visit downloads about 85 KB in all, more than half
  of it the font. After that a page is a few KB, because styles, drawings
  and the font stay in the browser for a year. Styles and drawings are sent
  gzipped, compressed once when wowpop starts.
- A dark Frutiger Aero look, in the spirit of Windows Vista and 7.

The interface is in Spanish, like the Wallapop website it mirrors.

## How it works

wowpop is a single Go binary with no dependencies outside the standard
library. Templates, styles and fonts are embedded in it. It talks to the
same two Wallapop hosts the website uses:

| Host | Used for |
|---|---|
| `api.wallapop.com` | searches, filters and a seller's items |
| `es.wallapop.com` | listing and profile data, from the website's own Next.js data routes or pages |
| `cdn.wallapop.com` | photos, passed on through wowpop |

Listings and profiles come from the data routes the website itself loads
when it moves between pages (`/_next/data/<build>/es/item/<slug>.json`),
which carry the website's current build. When wowpop has no build yet, or
the one it has stops working, it reads the listing's page instead: the page
carries the same data in its `__NEXT_DATA__`, so wowpop uses it and keeps
the page's build for next time. While the website is between releases, its
pages can hand out a build whose data routes still answer 404; then every
listing and profile comes from its page, one request each, until a page
brings another build.

Locations are looked up in [GeoNames](https://www.geonames.org/)' postal
codes for Spain, bundled as downloaded (`datos/geonames-ES.zip`): a typed
town, postal code or pair of coordinates becomes a point without asking
Wallapop's place suggestions or anyone else. The data is read the first
time a location is used and then takes about 5 MB of memory. The same data
gives the map link of a listing: the centre of its postal code, never the
seller's coordinates. To update it, replace the file with a new download
of `https://download.geonames.org/export/zip/ES.zip`.

Sorted any way other than by relevance, Wallapop does not page through one
sorted list: each "next page" is the next band of the sort key, one euro of
price or one day of age, and most bands of an uncommon search are empty. So
wowpop first asks for up to two pages by relevance: if the results end
there, it sorts them itself and shows them all on one page. Otherwise it
keeps Wallapop's order and gathers bands until a page has 40 results, with
at most 8 requests a page, and never stops while Wallapop says there is
more.

Wallapop only gives "the page after this one", with a token. To offer
numbered pages, wowpop keeps the tokens of each search in memory under a
random key that goes in the page links (`b` and `p`): up to 500 searches of
25 pages, for 23 hours (Wallapop's tokens last a day). The same search in
the same order keeps its key, so typing it again keeps its pages. Only the
tokens and what the search was are kept, never a result.

Requests carry a browser `User-Agent`, `Accept-Language: es-ES` and
`X-DeviceOS: 0`, the one header the API requires. Redirects are only
followed within those hosts, and responses over 2 MiB are refused.

To check from the server that wowpop gets the same answers as the Wallapop
website, run a probe:

```sh
docker exec wowpop_app /wowpop -sonda busqueda="game boy"
docker exec wowpop_app /wowpop -sonda ficha=<listing slug>
docker exec wowpop_app /wowpop -sonda vendedor=<profile slug>
```

It prints the status, size and time of each request and a few fields of the
answer. Add `-crudo` to also get the raw JSON on stdout, to map fields from
real responses.

## Running it

### Requirements

- Docker, or Go 1.26 or later.
- Outbound HTTPS to `api.wallapop.com`, `es.wallapop.com` and `cdn.wallapop.com`.

### With Docker

```sh
git clone https://github.com/darlopvil/wowpop.git
cd wowpop
cp docker-compose.example.yml docker-compose.yml
docker compose up -d --build
```

The image is built from `scratch` and runs as an unprivileged user. The
example compose file runs it read-only, with every capability dropped, a
32 MiB Go memory limit (`GOMEMLIMIT`) and a 64 MB container limit.

It publishes no ports: it expects a reverse proxy that reaches the
container by name on a shared Docker network (`proxy_network` in the
example; rename it to yours). That network cannot be `internal`, because
wowpop needs outbound HTTPS to Wallapop. To try it without a proxy,
uncomment the `ports:` lines.

### Without Docker

```sh
go build -trimpath -o wowpop .
./wowpop -p 8080
```

### Configuration

| Variable | Flag | Default | |
|---|---|---|---|
| `WOWPOP_HOST` | `-h` | `0.0.0.0` | Listen address |
| `WOWPOP_PORT` | `-p` | `8080` | Listen port |

Flags win over variables.

### Routes

| Route | |
|---|---|
| `/` | home page; it never talks to Wallapop |
| `/search?keywords=…` | search results, with fold-out filters and location forms; `orden=nuevos`, `baratos`, `caros` or, with a location, `cercanos` changes the order; `ubicacion` is the location and `distance_in_km` the radius (1 to 1000); `b` and `p` open a numbered page of a search wowpop remembers |
| `/item/…` | a listing, at the same path as on the website, so a redirect only changes the host |
| `/user/…` | a seller's profile and their items, also at the website's path |
| `/foto/…` | photos from Wallapop's image server, at the widths the website uses |
| `/static/…` | styles, fonts and icons |
| `/salud` | health check for uptime monitors (see below); it never talks to Wallapop |
| `/salud/completa` | end-to-end check for uptime monitors: a search, its first listing and one photo (see below) |
| `/about`, `/robots.txt`, `/favicon.ico` | |

### Caching and limits

To ask Wallapop as little as possible, wowpop keeps its answers in memory,
compressed, up to 8 MB in all (the oldest go first), and loses them on
restart:

| What | Kept for |
|---|---|
| Search pages | 15 minutes: new listings come every few minutes |
| Listings, profiles and a seller's listings | 1 hour: a browsing session, and reserved or sold states stay current |
| Filter lists and the category tree | 24 hours: interface, not listings |
| The website's build (for listing and profile data) | until it changes |

Pages go to the browser with `Cache-Control: private` and the same time, so
going back and forward asks nothing. A page from the cache says how old it
is and has a "Recargar" link that skips the cache (5 at once, then 5 a
minute per visitor; past that the page comes from the cache). Photos keep
the image server's own caching headers, so the browser keeps them; wowpop
keeps none.

Identical requests arriving at the same time go out once. Requests to
Wallapop are limited per visitor IP: 60 at once, then 30 a minute (a page
costs between one request and ten, for a sorted search). Pages from the
cache do not count. Photos have their own limit, since every one goes to
the image server: 320 at once, then 160 a minute (four and two of the
heaviest pages, about 80 photos each); past it, a photo answers 429.
Behind a proxy, the IP is taken from `X-Real-IP`, and only when the
connection comes from a private address.

When Wallapop answers 403, 429 or a 5xx, wowpop stops asking for a minute,
or what its `Retry-After` says (up to an hour), doubling up to 15 minutes
while it keeps pushing back, and pages say so instead of insisting. Pages
already in the cache still open.

The log has one line per request to Wallapop, with its kind, status and
time; never the search, slug or id.

### Health checks

`/salud` says whether Wallapop is answering wowpop, from what the
instance's own recent traffic saw: it never asks Wallapop anything, so a
monitor can check it as often as it likes without costing a request. State
is kept in memory only.

It answers **200** with `estado: bien` when nothing needs attention, and
**503** with `estado: atención` otherwise, with one `motivo:` line per
problem, each starting with a word a monitor can match:

| Word | Meaning |
|---|---|
| `frenando` | Wallapop pushed back (403, 429 or 5xx) and wowpop is waiting before asking again |
| `api` | the last request to Wallapop's API got no answer, or a 403, 429 or 5xx |
| `datos` | the same, for the last request to the website's data (listings and profiles) |
| `build` | a listing's page could not be read, or no longer carries its data and build (`__NEXT_DATA__`) |
| `fotos` | the last photo asked for got no answer, a 403, 429 or 5xx, or something that is not an image |

Below, it always lists the last result of each kind of request and when,
when the build was last read (and whether its data routes answer 404, so
listings come from their pages: nothing a visitor notices, so not a
problem), and whether wowpop is backing off. A 404 for
a listing that no longer exists, or a 4xx for an expired page, is ordinary
and needs no attention. With no traffic yet there is nothing to report.

Since `/salud` only reflects real use, a quiet instance stays green even if
Wallapop changed. `/salud/completa` covers that: it does what a visitor
does, skipping the cache so it really asks Wallapop. It searches for
"nintendo", opens the first listing found (which also proves the build) and
asks for one of its photos, and answers the same way, with the step that
failed (`api`, `build`, `datos`, `fotos`, `frenando`, or `límite` if the
monitor itself went over the limit per IP). The listing comes from the
search every time, so the check never fails because one listing was sold.

A run costs at most one search, one listing (two requests when the build
changed) and one photo, and is kept for 15 minutes: checked more often,
`/salud/completa` answers the last run, saying when it was made, without
asking again. Once an hour is plenty: 48 requests a day to Wallapop's API
and website, plus 24 photos.

### Behind a reverse proxy

wowpop serves plain HTTP and leaves TLS to the proxy. It sets its own
security headers (a Content Security Policy that allows no scripts at all
and only the instance's own styles, fonts and images, `nosniff`,
`no-referrer` and `noindex`), so the proxy does not need to add any. A
per-IP request limit in the proxy too (such as nginx's `limit_req`) is a
good idea for a public instance, since pages from the cache are free in
wowpop's own limit.

`robots.txt` asks every crawler to stay away.

### Security

- Only Wallapop's three hosts are ever reached, redirects included, and the
  only parameters passed on to them are known ones, each checked against
  its own pattern: filters, the radius, page tokens and cursors. Anything
  else in a URL is dropped.
- Slugs, photo paths and widths are checked before any request: `/foto/`
  only serves image paths of `cdn.wallapop.com` at the widths the website
  uses, so it cannot be used to reach anything else.
- Answers over 2 MiB and photos over 4 MiB are refused; typed locations,
  searches and tokens have length limits.
- Everything shown comes through Go's `html/template`, which escapes it.
  The one URL built by hand, the map link, is made from numbers only.
- The container runs from `scratch` as an unprivileged user, read-only and
  with no capabilities, and the app writes nothing to disk.

## Development

```sh
go vet ./...
go test -race ./...
```

The tests run against local fake servers; they never reach Wallapop. The
bundled GeoNames data is read from the repository, so place lookups are
tested against the real data.

## Legal notice

wowpop is an independent, non-commercial, personal project. It is **not
affiliated with, endorsed by or sponsored by Wallapop**. "Wallapop" is a
trademark of its owner and is used here only to describe what this software
works with.

What wowpop does: when you search or open a listing, it requests the same
publicly available data that the official Wallapop website loads in an
ordinary browser for a visitor without an account, and renders it as plain
HTML, without trackers, ads or JavaScript.

What wowpop does not do:

- It does not use or require accounts, and it does not get around logins,
  paywalls, CAPTCHAs or any other access control.
- It does not decompile or modify any app; it only uses the requests the
  official website makes in a normal browser.
- It does not crawl, mirror or redistribute the catalogue, and it keeps no
  copy of it: no database and no files. Answers are kept in memory for a
  short time (15 minutes for searches, an hour for listings) to avoid
  repeating identical requests, and the cache is lost on restart. Your
  browser may keep the pages for the same time, and the photos for as long
  as Wallapop's own image servers allow.
- It does not register views or favourites, and it sends Wallapop no device
  identifier.
- It does not use Wallapop's third-party location service: locations are
  resolved locally.
- It stores no personal data about sellers, and it only shows what the
  listing itself publishes.

Listings, photos and descriptions belong to the people who published them
and are shown as they come, on demand.

If you run your own instance, you are responsible for complying with the
laws of your country and the terms of the services involved.

If you represent Wallapop and have a concern about this project, please open
an issue and it will be looked at in good faith.

## Licences

wowpop is free software: you can redistribute it and/or modify it under the
terms of the GNU Affero General Public License, version 3 or (at your
option) any later version. It is provided "as is", without warranty of any
kind. See [LICENSE](LICENSE).

The Open Sans font is © The Open Sans Project Authors and is licensed under
the SIL Open Font License 1.1 ([static/fuentes/OFL-OpenSans.txt](static/fuentes/OFL-OpenSans.txt)).

The places and postal codes in `datos/geonames-ES.zip` are from
[GeoNames](https://www.geonames.org/) and are licensed under the
[Creative Commons Attribution 4.0 License](https://creativecommons.org/licenses/by/4.0/).
The file is the unmodified Spanish postal code export, with GeoNames' own
`readme.txt` inside.

The hill, the aurora ribbons and the bubbles were drawn for wowpop and are
under the AGPL like the rest of the code. The other drawings come from
[Openclipart](https://openclipart.org/) and are in the public domain (CC0);
thanks to their authors all the same:

| File | Drawing | Author |
|---|---|---|
| `static/arte/mariposa-1.svg`, `mariposa-2.svg` | [Five Butterflies](https://openclipart.org/detail/346015) | j4p4n |
| `static/arte/pez-dorado.svg` | [Fish icons](https://openclipart.org/detail/181437) | vectorsme |
| `static/arte/pez-angel.svg` | [Angel Fish](https://openclipart.org/detail/122389) | cgillis73 |
| `static/arte/brote.svg`, and the sprouts in `paisaje.svg` | [Green Leaves Graphics](https://openclipart.org/detail/237408) | GoodFreeArt |
| `static/arte/info.svg` | [Small blue 'i' info button](https://openclipart.org/detail/7982) | TzeenieWheenie |
| `static/arte/pergamino.svg` | [Blank Scroll](https://openclipart.org/detail/351206) | j4p4n |
| `static/arte/check.svg` | [tasto 7](https://openclipart.org/detail/34723) | francesco_rollandin |
| `static/arte/tierra-reciclaje.svg` | [crystal earth recycle](https://openclipart.org/detail/2213) | kuba |
| `static/arte/tierra.svg` | [Earth](https://openclipart.org/detail/3320) | barretr |

They were cleaned up for the web (metadata and editor data removed, shadows
dropped from the butterflies, paths simplified), which CC0 allows.
