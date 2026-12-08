# reboot01 passport

A digital event passport for students. Students sign in with their reboot01
account and open their passport at `/jawaz`, which holds a unique QR code.
Council members scan the QR at events and the student earns that event's stamp,
which shows up on its own page of their passport. The passport opens like a real
one: cover → inside cover + ID page → a page per event, flipped with
Previous/Next, ← → keys, swipes, or the "Stamps in this passport" list.

- **Backend:** Go (stdlib `net/http` + `html/template`), SQLite via
  `modernc.org/sqlite` (pure Go, no cgo). Everything (templates, CSS, JS, font)
  is embedded, so it ships as one binary.
- **Frontend:** no framework — server-rendered HTML plus ~100 lines of vanilla JS.
- **API:** the same features as JSON under `/api` (council token or website
  session), for other apps and scripts. See **[API.md](API.md)**.

## Quick start

```sh
cp .env.example .env   # then set ADMIN_PASSWORD
make run
```

Open http://localhost:8080/admin and log in with that password.

1. **Create an event** — name, date, a stamp design (or your own SVG badge, see
   `examples/badge-welcome.svg`), venue, and optionally a tagline.
2. **Students** — they sign in with reboot01 themselves, or add/import them
   ahead of time with their reboot01 username as `student_code` (`examples/students.csv`).
3. **Students open their passport** at `/jawaz` after signing in. *Print QR cards*
   prints cards for students who want a paper copy of their QR.
4. **Scan at the event** — *Scanner* → pick the event → *Start camera*.
   Green = badge awarded, yellow = already had it, red = unknown code.
   You can also type/paste a code into the box under the camera.

## Configuration (env vars)

Set these in `.env` (loaded on startup) or as real environment variables, which take priority.
Use `ENV_FILE=path` to load a different file.

| Variable         | Default                 | Notes |
|------------------|-------------------------|-------|
| `ADMIN_PASSWORD` | — (required, ≥ 6 chars) | Shared council password. Changing it logs everyone out. |
| `HOST`           | all interfaces          | Set `127.0.0.1` behind a reverse proxy. |
| `PORT`           | `8080`                  | |
| `DB_PATH`        | `data/passport.db`      | SQLite file (created automatically). |
| `BASE_URL`       | `http://localhost:PORT` | Public URL; it's encoded into every QR code, so set it before printing QRs. Use `https://…` in production (also makes cookies `Secure`). |
| `GITEA_URL`      | `https://learn.reboot01.com/git` | reboot01 Gitea used for student sign-in. |
| `GITEA_CLIENT_ID` / `GITEA_CLIENT_SECRET` | — | OAuth2 app credentials. Sign-in is hidden until both are set. |
| `CORS_ORIGINS`   | —                       | Other origins allowed to call `/api` from a browser, comma separated (e.g. `https://app.example.org`). |

## Sign in with reboot01

Students sign in with their reboot01 (Gitea) account at `/` → **Sign in with reboot01**.
The app finds or creates their passport and sends them to `/jawaz`.

**Privacy:** `/jawaz` always shows the passport of whoever is signed in — there are no
per-student URLs, so a student can only ever see their own passport. The session is a
signed cookie (valid 90 days, *Sign out* under the book ends it). The QR code contains
only a scan code, not a link: scanning it can award a badge but can't open the passport.

Setup (once):

1. Log in to https://learn.reboot01.com/git → **Settings → Applications → Manage OAuth2 Applications**.
2. Create an application. Redirect URI: `<BASE_URL>/auth/callback`
   (e.g. `http://localhost:8080/auth/callback` locally). Keep it a *confidential* client.
3. Put the client ID and secret in `.env` as `GITEA_CLIENT_ID` / `GITEA_CLIENT_SECRET` and restart.
   The startup log prints the exact redirect URI the app expects.

How accounts are matched on sign-in:

1. A passport already linked to that Gitea account (by its stable id, so renames are fine).
2. Otherwise an admin-imported student whose `student_code` equals the Gitea username
   (case-insensitive) — it gets linked, keeping any badges already earned.
3. Otherwise a new passport is created (name from Gitea, `student_code` = username).

The flow is OAuth2 authorization code + PKCE; only the `openid profile` scopes are requested.

## Phones & HTTPS

Browsers only allow camera access on **HTTPS** (or `localhost`), so run the app
behind a TLS reverse proxy for real events.

## Deploying (nginx + Let's Encrypt)

A ready config for `jawaz.circuitcamel.com` is in
[`deploy/nginx/jawaz.circuitcamel.com.conf`](deploy/nginx/jawaz.circuitcamel.com.conf)
(HTTP→HTTPS redirect, TLS 1.2/1.3, HSTS, gzip, 5 MB uploads, login rate limit).

1. Point the DNS `A`/`AAAA` record for `jawaz.circuitcamel.com` at the server.
2. App `.env`:
   ```
   HOST=127.0.0.1
   PORT=8080
   BASE_URL=https://jawaz.circuitcamel.com
   ```
   `HOST=127.0.0.1` keeps port 8080 private so traffic can only arrive through nginx.
3. Issue the certificate (nginx is briefly stopped so certbot can use port 80;
   the hooks are saved, so automatic renewals do the same):
   ```sh
   sudo certbot certonly --standalone -d jawaz.circuitcamel.com \
     --pre-hook "systemctl stop nginx" --post-hook "systemctl start nginx"
   ```
4. Enable the site:
   ```sh
   sudo cp deploy/nginx/jawaz.circuitcamel.com.conf /etc/nginx/sites-available/
   sudo ln -s /etc/nginx/sites-available/jawaz.circuitcamel.com.conf /etc/nginx/sites-enabled/
   sudo nginx -t && sudo systemctl reload nginx
   ```
5. In the Gitea OAuth2 app, set the redirect URI to
   `https://jawaz.circuitcamel.com/auth/callback`.

Changing `BASE_URL` changes the URL inside QR codes, so reprint any QR cards printed
for a different address.

## Reboot ID API (names, Reboot ID, cohort)

With `REBOOT_ID_API_KEY` set, the app looks students up by login in the Reboot ID API
(`reboot-id-api.md`) and stores their **first name, last name, Reboot ID and cohort**.
The ID page then shows those instead of guessing surname/given names from the full
name, with the Reboot ID next to the login. The passport number is unchanged.

When an account is created (a student's first reboot01 sign-in, or an admin adding or
importing students) the app fetches that student's data and stores it in the database
right away; the "Added …" message says what was found. Students the API couldn't fill
in (for example because it was down) are looked up again at startup and every 15
minutes. Lookups also run on every sign-in and for everyone with **Sync with Reboot ID**
on the admin page (batches of 200; one retry after a rate limit). The dashboard shows a
warning while the key isn't set. A failed lookup never blocks sign-in: the passport keeps the
details it already has. Values the API leaves out never erase stored ones. The
biometric-card id the API can return is not stored.

| Variable | Default | |
|---|---|---|
| `REBOOT_ID_API_KEY` | — | Turns lookups on. |
| `REBOOT_ID_API_URL` | `https://orbit.yhk.yt/api/ext/reboot-id` | |

## Wallet passes (Apple Wallet / Google Wallet)

When configured, the passport shows **Add to Apple Wallet** and/or **Add to Google
Wallet** under the book. The pass shows the student's name, passport number,
username and issue date, plus the **same QR code** the scanner reads, so students can
scan from their wallet at events. Each wallet is off until all of its settings are set;
the startup log says which are enabled. Put credential files in `secrets/` (gitignored).

The pass is a snapshot: it isn't updated when badges are earned (badges stay in the
passport book), but the QR never changes, so the pass keeps working.

### Apple Wallet

Needs a paid [Apple Developer Program](https://developer.apple.com/programs/) membership.

1. **Certificates, IDs & Profiles → Identifiers → + → Pass Type IDs**, e.g.
   `pass.com.circuitcamel.jawaz`. That's `APPLE_PASS_TYPE_ID`.
2. Make a key and signing request, then on the Pass Type ID choose **Create Certificate**
   and upload the `.csr`:
   ```sh
   mkdir -p secrets
   openssl req -new -newkey rsa:2048 -nodes -keyout secrets/pass-key.pem \
     -out secrets/pass.csr -subj "/CN=jawaz pass"
   ```
3. Download the certificate (`pass.cer`) and convert it:
   ```sh
   openssl x509 -inform DER -in ~/Downloads/pass.cer -out secrets/pass-cert.pem
   ```
4. Download Apple's intermediate certificate
   [AppleWWDRCAG4.cer](https://www.apple.com/certificateauthority/AppleWWDRCAG4.cer)
   into `secrets/` (used as-is).
5. Your **Team ID** is on the Membership page (`APPLE_TEAM_ID`).

If you exported a `.p12` from Keychain instead, split it with
`openssl pkcs12 -legacy -in pass.p12 -clcerts -nokeys -out secrets/pass-cert.pem` and
`openssl pkcs12 -legacy -in pass.p12 -nocerts -nodes -out secrets/pass-key.pem`.
The app refuses to start if the certificate wasn't issued by the WWDR file you gave it.

### Google Wallet

Free, but needs a Google Wallet issuer account and a Google Cloud service account.

1. In the [Google Pay & Wallet Console](https://pay.google.com/business/console), open
   **Google Wallet API** and copy your **Issuer ID** (`GOOGLE_WALLET_ISSUER_ID`).
2. In [Google Cloud](https://console.cloud.google.com/): create a project, enable the
   **Google Wallet API**, create a **service account**, and download a **JSON key** to
   `secrets/google-wallet.json` (`GOOGLE_WALLET_KEY_FILE`).
3. Back in the Wallet Console → **Users**, invite the service account's email address.
4. Until Google approves your issuer for publishing (request it in the console), passes
   only save for test accounts you've added there.

`BASE_URL` must be the real `https://` address: Google checks the page origin and
downloads the pass logo from `/wallet/logo.png`. Tapping the button sends the pass
contents (name, username, passport number, QR code) to Google.

## Themes and design

Every page uses the Reboot01 Event Passport design: `web/static/app.css` (sign-in, council
login, dashboard, scanner, print cards) and `web/static/passport.css` (the passport book),
with the design's components as template partials in `web/templates/app/` and
`web/templates/passport/`. A button at the top right of every page switches **Light** and
**Dark**; new visitors get the one matching their device, and the choice is remembered
in that browser (`web/static/theme.js`). Colors are CSS variables at the top of each
stylesheet. The passport pages keep their own colors in both themes.

## The passport page (`/jawaz`)

Everything on it comes from data, not markup:

| Where | Shows | From |
|---|---|---|
| ID page | Surname, given names | the student's name (last word is the surname, with particles like *Al*, *bin*, *van* kept with it) |
| ID page | Login, cohort, date of issue, date of expiry | `student_code`, `cohort`, when this passport was issued, when this year's passports expire |
| ID page | Passport no. `R01-000000` and the machine-readable lines (with the expiry date) | this passport's number (same number as `#00000` in admin) |
| Stamp pages | One page per event attended, in the order earned | attendance |
| Stamp pages | Stamp, name, tagline, date (DD.MM.YYYY), venue, stamp no. | the event |
| Stamp pages | "Verified by" | the admin who scanned the student in, recorded with the stamp. With the single shared council login this is always **Event Organisers** (`store.DefaultVerifier` / `adminName` in `internal/server/sessions.go`, the place to change when admin accounts are added) |

Empty pages fill out the last spread, so there is always room for the next stamp.
The ID page shows the check-in QR students show at events; tapping it opens a large version.

## Yearly passports

Each student holds one passport per year. Stamps go into the passport that is current
when the student is scanned, and each event can still be stamped only once.

- The first passports expire on **31.12.2027**.
- On **1 January** after the current passports expire, every student gets a new, empty
  passport (with a new passport number) valid until 31 December of that year. The
  server checks at startup and every 10 minutes, using the server's local time
  (set `TZ=Asia/Bahrain` if the machine runs in UTC).
- Old passports move to the student's **passport shelf** under their current passport
  (`/jawaz/shelf/{id}`). There they can still open the old passport and see every stamp
  in it, marked as expired.
- The student's QR code and sign-in don't change. Scanning an old passport number still
  finds the student and stamps their current passport.
- On the council dashboard, **Passports** shows this year's passports. You can change
  when they expire (new ones are issued the day after) or **Issue new passports** early
  with a chosen expiry date (it asks to confirm first).

Code: `internal/store/passports.go` (editions, passports, renewal),
`web/templates/passport/*`, the Passports panel in `web/templates/admin.html`.

Templates: `web/templates/passport.html` (page), `web/templates/passport/` (cover, inside
cover, ID page, stamp page, shared line art), `internal/server/passport.go` (builds the page data),
`web/static/passport.css` / `web/static/passport.js`.

## Design

The passport page was built from the "Reboot01 Event Passport" Claude Design canvas.
[`docs/design-spec-login-admin.md`](docs/design-spec-login-admin.md) was the brief for
the sign-in pages and council admin, designed on the same canvas ("Sign-in & admin").

Built from it: student sign-in (`/`), council login (`/admin/login`), the council
dashboard (`/admin`), the scanner (`/admin/scan`) and the print cards (`/admin/print`),
using `web/static/app.css` (the design's shared stylesheet), `web/static/app.js` and the
components in `web/templates/app/components.html` (AppHeader, Banner, Field, ConfirmDialog).

## Stamp designs

Each built-in stamp is its own component in `web/templates/stamps/<key>.html`: a full-size
SVG (`stamp/<key>`, given the event date) and a small icon for the stamp list
(`stamp-icon/<key>`). Built in: `piscine-go`, `hackathon`, `piscine-js`, `game-jam`,
`tech-talk`, `demo-day`, `national-day`, `movie-night`, `winter-gathering`, `ghabga`. To add one, create a new file with both defines and add a line
to `stampDesigns` in `internal/server/passport.go` (key, name, default tagline, two-letter code, ink
color). The app refuses to start if a listed design has no template.

## Badges

Events can use an uploaded SVG instead of a built-in stamp design.

- Upload one SVG per event (max 1 MB). Give it a `viewBox` so it scales to fill the page.
- SVGs with scripts, event handlers, `<foreignObject>` or external links are rejected.
  Badges are also served with a sandboxing CSP and shown via `<img>`.

## CSV import format

```csv
name,student_code,cohort
Ada Lovelace,S001,Cohort 2025
```

The header row and the `cohort` column are optional. `student_code` should be the student's reboot01 username so their sign-in links to it.
Rows whose `student_code` already exists are skipped.

## Development

```sh
make test    # go test ./...
make build   # bin/passport
make full    # git pull --rebase, rebuild, then run (stops if the pull fails)
```

The Makefile keeps Go's module and build caches inside `.cache/` in this repo.

### Database migrations

The schema lives in SQL files in `internal/store/migrations/`, managed with
[sql-migrate](https://github.com/rubenv/sql-migrate). The app applies any new
ones when it starts and records them in the `schema_migrations` table, so
deploying is still just `make full`.

To change the schema, add a migration (never edit one that has been released):

```sh
make migrate-new name=add_event_capacity   # creates internal/store/migrations/<timestamp>-add_event_capacity.sql
```

Fill in its `-- +migrate Up` and `-- +migrate Down` parts, then run `make test`.
`make migrate-status` lists what has been applied and `make migrate-down` undoes
the newest one. Both use the sql-migrate command with `dbconfig.yml` on `DB_PATH`
(default `data/passport.db`, e.g. `make migrate-status DB_PATH=/path/to/passport.db`).

Databases from before sql-migrate are upgraded automatically the first time:
they get any missing columns, each student's old passport number becomes their
passport in the first year, and the first migration is recorded.

### Project layout

```
cmd/passport/        main: reads settings (env / .env), starts the server and background jobs
internal/store/      SQLite: students, events, stamps, yearly passports; migrations/ holds the schema
internal/server/     the website and the JSON API (api.go): routes and pages (server.go), sessions, student pages,
                     council dashboard (admin.go), scanner (scan.go), reboot01 sign-in (gitea.go),
                     Reboot ID sync (reboot.go), passport page data and stamp designs (passport.go)
internal/rebootid/   Reboot ID API client
internal/wallet/     Apple Wallet and Google Wallet passes
web/                 templates/ and static/ (CSS, JS, fonts, images), embedded in the binary
deploy/              nginx config
docs/  examples/  scripts/
```

## Routes

| Route | Who | What |
|---|---|---|
| `GET /login` → `GET /auth/callback` | public | Sign in with reboot01 (Gitea OAuth2) |
| `GET /jawaz` | signed-in student | Their own passport book (else redirect to `/`) |
| `GET /jawaz/shelf/{id}` | signed-in student | One of their earlier (expired) passports |
| `GET /jawaz/qr.png` | signed-in student | Their QR code |
| `GET /jawaz/wallet.pkpass` | signed-in student | Apple Wallet pass (when configured) |
| `GET /jawaz/wallet/google` | signed-in student | Redirect to Save to Google Wallet (when configured) |
| `GET /wallet/logo.png` | public | Pass logo image (Google fetches it) |
| `POST /signout` | student | End the student session |
| `GET /badge/{id}.svg` | public | Event badge |
| `GET /admin` | admin | Events, students, import |
| `POST /admin/passports/expiry` | admin | Change when the current passports expire |
| `POST /admin/passports/issue` | admin | Issue new passports to every student now |
| `GET /admin/scan?event={id}` | admin | Camera scanner |
| `POST /admin/api/scan` | admin | `{"event_id":1,"code":"<url or token>"}` → `{"status":"awarded"\|"already"\|"unknown"\|"bad_event", ...}` |
| `GET /admin/students.csv` | admin | Export passport numbers, names, usernames, badge counts |
| `GET /admin/students/{id}/qr.png` | admin | A student's QR (for printed cards) |
| `GET /admin/print` | admin | Printable QR cards |
| `/api/…` | see [API.md](API.md) | JSON API |

## Third-party assets

- [smallstep/pkcs7](https://github.com/smallstep/pkcs7) — MIT, signs Apple Wallet passes
- [Space Grotesk](https://github.com/floriankarsten/space-grotesk), [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono), [Noto Kufi Arabic](https://fonts.google.com/noto/specimen/Noto+Kufi+Arabic) — SIL Open Font License (`web/static/fonts/*-LICENSE.txt`), used by the passport page
- Reboot01 logo and favicon (`web/static/brand/`) — Reboot01's own marks
- [jsQR](https://github.com/cozmo/jsQR) 1.4.0 — Apache 2.0 (`web/static/vendor/jsQR-LICENSE.txt`), loaded only when the browser lacks `BarcodeDetector`
