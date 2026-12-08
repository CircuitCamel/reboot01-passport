# reboot01 passport — API

The backend of a digital event passport for students, as a JSON API (this is
the `api` branch; `main` is the version with built-in web pages). Students sign in with their reboot01 account and see
their passport, which holds a unique QR code. Council members scan the QR at
events and the student earns that event's stamp, which goes on its own page
of their passport.

- **Go** (stdlib `net/http`), **SQLite** via `modernc.org/sqlite` (pure Go, no
  cgo). The stamp artwork is embedded, so it ships as one binary.
- **No HTML.** A separate frontend renders the pages. Every endpoint is
  described in **[API.md](API.md)**.

## Quick start

```sh
cp .env.example .env   # then set ADMIN_PASSWORD
make run
```

```sh
B=http://localhost:8080
TOKEN=$(curl -s -H 'Content-Type: application/json' -d '{"password":"<ADMIN_PASSWORD>"}' $B/api/admin/login | jq -r .token)
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{"name":"Ada Lovelace","login":"ada"}' $B/api/admin/students
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{"name":"Hackathon","date":"2026-12-05","venue":"Lab","stamp":"hackathon"}' $B/api/admin/events
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{"event_id":1,"code":"ada"}' $B/api/admin/scan
```

## Configuration (env vars)

Set these in `.env` (loaded on startup) or as real environment variables, which take priority.
Use `ENV_FILE=path` to load a different file.

| Variable         | Default                 | Notes |
|------------------|-------------------------|-------|
| `ADMIN_PASSWORD` | — (required, ≥ 6 chars) | Shared council password. Changing it logs everyone out. |
| `HOST`           | all interfaces          | Set `127.0.0.1` behind a reverse proxy. |
| `PORT`           | `8080`                  | |
| `DB_PATH`        | `data/passport.db`      | SQLite file (created automatically). |
| `BASE_URL`       | `http://localhost:PORT` | Public URL of the API (OAuth redirect, wallet logo). Use `https://…` in production (also makes cookies `Secure`). |
| `FRONTEND_URL`   | `BASE_URL`              | Where students land after signing in (`/jawaz`, or `/?signin_error=…`). Its origin may call the API (CORS). |
| `CORS_ORIGINS`   | —                       | More origins allowed to call the API from a browser, comma separated (e.g. `http://localhost:5173`). |
| `GITEA_URL`      | `https://learn.reboot01.com/git` | reboot01 Gitea used for student sign-in. |
| `GITEA_CLIENT_ID` / `GITEA_CLIENT_SECRET` | — | OAuth2 app credentials. Sign-in is hidden until both are set. |

## Sign in with reboot01

The frontend sends students to `/api/auth/login`, which goes to reboot01 (Gitea). The
callback finds or creates their passport, sets the session cookie and sends them to
`FRONTEND_URL/jawaz`.

**Privacy:** `/api/me/…` always answers for whoever is signed in. There are no
per-student endpoints, so a student can only ever see their own passport. The session is a
signed cookie (valid 90 days; `POST /api/auth/signout` ends it). The QR code contains
only a scan code, not a link: scanning it can award a badge but can't open the passport.

Setup (once):

1. Log in to https://learn.reboot01.com/git → **Settings → Applications → Manage OAuth2 Applications**.
2. Create an application. Redirect URI: `<BASE_URL>/api/auth/callback`
   (e.g. `http://localhost:8080/api/auth/callback` locally). Keep it a *confidential* client.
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
   `https://jawaz.circuitcamel.com/api/auth/callback`. If you are switching from `main`,
   this replaces the old `/auth/callback`.

The nginx config sends `/api/` to this server. Serve the frontend from the same
domain (the `location /` block), so the student cookie works without extra setup.

## Reboot ID API (names, Reboot ID, cohort)

With `REBOOT_ID_API_KEY` set, the app looks students up by login in the Reboot ID API
(`reboot-id-api.md`) and stores their **first name, last name, Reboot ID and cohort**.
The ID page then shows those instead of guessing surname/given names from the full
name, with the Reboot ID next to the login. The passport number is unchanged.

When an account is created (a student's first reboot01 sign-in, or an admin adding or
importing students) the app fetches that student's data and stores it in the database
right away; the response says what was found. Students the API couldn't fill
in (for example because it was down) are looked up again at startup and every 15
minutes. Lookups also run on every sign-in and for everyone with **Sync with Reboot ID**
with `POST /api/admin/students/sync` (batches of 200; one retry after a rate limit).
`/api/config` and `/api/admin/overview` report whether lookups are on. A failed lookup never blocks sign-in: the passport keeps the
details it already has. Values the API leaves out never erase stored ones. The
biometric-card id the API can return is not stored.

| Variable | Default | |
|---|---|---|
| `REBOOT_ID_API_KEY` | — | Turns lookups on. |
| `REBOOT_ID_API_URL` | `https://orbit.yhk.yt/api/ext/reboot-id` | |

## Wallet passes (Apple Wallet / Google Wallet)

When configured, `/api/me/passport` lists `wallet` links for **Apple Wallet** and/or
**Google Wallet**. The pass shows the student's name, passport number,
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
downloads the pass logo from `/api/wallet/logo.png`. Adding the pass sends the pass
contents (name, username, passport number, QR code) to Google.

## The passport (`/api/me/passport`)

The API lays the passport out page by page, so every frontend shows the same pages,
numbers and serials:

| Where | Shows | From |
|---|---|---|
| ID page | Surname, given names | the student's name (last word is the surname, with particles like *Al*, *bin*, *van* kept with it) |
| ID page | Login, cohort, date of issue, date of expiry | `student_code`, `cohort`, when this passport was issued, when this year's passports expire |
| ID page | Passport no. `R01-000000` and the machine-readable lines (with the expiry date) | this passport's number (same number as `#00000` in admin) |
| Stamp pages | One page per event attended, in the order earned | attendance |
| Stamp pages | Stamp, name, tagline, date (DD.MM.YYYY), venue, stamp no. | the event |
| Stamp pages | "Verified by" | the admin who scanned the student in, recorded with the stamp. With the single shared council login this is always **Event Organisers** (`store.DefaultVerifier` / `adminName` in `internal/server/auth.go`, the place to change when admin accounts are added) |

Empty pages fill out the last spread, so there is always room for the next stamp.

## Yearly passports

Each student holds one passport per year. Stamps go into the passport that is current
when the student is scanned, and each event can still be stamped only once.

- The first passports expire on **31.12.2027**.
- On **1 January** after the current passports expire, every student gets a new, empty
  passport (with a new passport number) valid until 31 December of that year. The
  server checks at startup and every 10 minutes, using the server's local time
  (set `TZ=Asia/Bahrain` if the machine runs in UTC).
- Old passports move to the student's **passport shelf** (`shelf` in
  `/api/me/passport`, each one at `/api/me/passports/{id}`) with every stamp in it,
  marked as expired.
- The student's QR code and sign-in don't change. Scanning an old passport number still
  finds the student and stamps their current passport.
- `GET /api/admin/editions` shows this year's passports. The council can change when
  they expire (`PATCH /api/admin/editions/current`; new ones are issued the day after)
  or issue new passports early (`POST /api/admin/editions`).

Code: `internal/store/passports.go` (editions, passports, renewal) and
`internal/server/passport.go` (the page layout).

## Stamp designs

Each built-in stamp is its own template in `internal/server/stamps/<key>.html`: a full-size
SVG (`stamp/<key>`, given the event date) and a small icon for the stamp list
(`stamp-icon/<key>`). Built in: `piscine-go`, `hackathon`, `piscine-js`, `game-jam`,
`tech-talk`, `demo-day`, `national-day`, `movie-night`, `winter-gathering`, `ghabga`. To add one, create a new file with both defines and add a line
to `stampDesigns` in `internal/server/passport.go` (key, name, default tagline, two-letter code, ink
color). The app refuses to start if a listed design has no template.

## Badges

Events can use an uploaded SVG instead of a built-in stamp design.

- Upload one SVG per event (max 1 MB). Give it a `viewBox` so it scales to fill the page.
- SVGs with scripts, event handlers, `<foreignObject>` or external links are rejected.
  Badges are also served with a sandboxing CSP; frontends should show them with `<img>`.

## CSV import format

```csv
name,login,cohort
Ada Lovelace,S001,Cohort 2025
```

The header row and the `cohort` column are optional. `login` should be the student's reboot01 username so their sign-in links to it.
Rows whose login already exists are skipped.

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
cmd/passport/        main: reads settings (env / .env), starts the API and background jobs
internal/store/      SQLite: students, events, stamps, yearly passports; migrations/ holds the schema
internal/server/     the API: routes and JSON helpers (server.go), sessions (auth.go), the student's
                     endpoints (student.go), council endpoints (admin.go), scanner (scan.go),
                     reboot01 sign-in (gitea.go), Reboot ID sync (reboot.go), JSON shapes
                     (resources.go), passport layout and stamp designs (passport.go, stamps/)
internal/rebootid/   Reboot ID API client
internal/wallet/     Apple Wallet and Google Wallet passes
deploy/              nginx config
docs/  examples/  scripts/
```

## Third-party code

- [smallstep/pkcs7](https://github.com/smallstep/pkcs7) — MIT, signs Apple Wallet passes
