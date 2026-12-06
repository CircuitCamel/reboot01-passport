# reboot01 passport

A digital event passport for students. Every student gets a unique passport
link and QR code. Council members scan the QR at events and the student earns
that event's badge, which shows up on its own page of their passport — a
pixel-art book you flip through with arrows, ← → keys, or swipes.

- **Backend:** Go (stdlib `net/http` + `html/template`), SQLite via
  `modernc.org/sqlite` (pure Go, no cgo). Everything (templates, CSS, JS, font)
  is embedded, so it ships as one binary.
- **Frontend:** no framework — server-rendered HTML plus ~100 lines of vanilla JS.

## Quick start

```sh
cp .env.example .env   # then set ADMIN_PASSWORD
make run
```

Open http://localhost:8080/admin and log in with that password.

1. **Create an event** — name, date, and an SVG badge (see `examples/badge-welcome.svg`).
2. **Add students** — one at a time or import a CSV (`examples/students.csv`).
3. **Share passports** — each student's link is on the admin page; *Export CSV*
   gives every name + link (for emailing), *Print QR cards* prints QR cards.
4. **Scan at the event** — *Scanner* → pick the event → *Start camera*.
   Green = badge awarded, yellow = already had it, red = unknown code.
   You can also paste a link/code into the box under the camera.

## Configuration (env vars)

Set these in `.env` (loaded on startup) or as real environment variables, which take priority.
Use `ENV_FILE=path` to load a different file.

| Variable         | Default                 | Notes |
|------------------|-------------------------|-------|
| `ADMIN_PASSWORD` | — (required, ≥ 6 chars) | Shared council password. Changing it logs everyone out. |
| `PORT`           | `8080`                  | |
| `DB_PATH`        | `data/passport.db`      | SQLite file (created automatically). |
| `BASE_URL`       | `http://localhost:PORT` | Public URL; it's encoded into every QR code, so set it before printing QRs. Use `https://…` in production (also makes cookies `Secure`). |

## Phones & HTTPS

Browsers only allow camera access on **HTTPS** (or `localhost`). For scanning
on phones, run the app behind a TLS proxy, e.g. with [Caddy](https://caddyserver.com):

```
passport.example.org {
    reverse_proxy localhost:8080
}
```

and start the app with `BASE_URL=https://passport.example.org`.

## Badges

- Upload one SVG per event (max 1 MB). Give it a `viewBox` so it scales to fill the page.
- SVGs with scripts, event handlers, `<foreignObject>` or external links are rejected.
  Badges are also served with a sandboxing CSP and shown via `<img>`.

## CSV import format

```csv
name,student_code
Ada Lovelace,S001
```

The header row is optional. Rows whose `student_code` already exists are skipped.

## Development

```sh
make test    # go test
make build   # ./passport binary
```

The Makefile keeps Go's module and build caches inside `.cache/` in this repo.

## Routes

| Route | Who | What |
|---|---|---|
| `GET /p/{token}` | public (secret link) | Passport book |
| `GET /p/{token}/qr.png` | public | QR code encoding the passport URL |
| `GET /badge/{id}.svg` | public | Event badge |
| `GET /admin` | admin | Events, students, import |
| `GET /admin/scan?event={id}` | admin | Camera scanner |
| `POST /admin/api/scan` | admin | `{"event_id":1,"code":"<url or token>"}` → `{"status":"awarded"\|"already"\|"unknown"\|"bad_event", ...}` |
| `GET /admin/students.csv` | admin | Export names + passport links |
| `GET /admin/print` | admin | Printable QR cards |

## Third-party assets

- [VT323](https://fonts.google.com/specimen/VT323) font — SIL Open Font License (`static/fonts/OFL.txt`)
- [jsQR](https://github.com/cozmo/jsQR) 1.4.0 — Apache 2.0 (`static/vendor/jsQR-LICENSE.txt`), loaded only when the browser lacks `BarcodeDetector`
