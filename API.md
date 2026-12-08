# Passport API

Every endpoint is under `/api`. Requests and responses are JSON
(`Content-Type: application/json`) unless noted. Dates are `YYYY-MM-DD` and
times RFC 3339. The exception is the passport layout (`/api/me/passport`),
whose dates are printed as they appear in the passport, `DD.MM.YYYY`.

## Errors

Every error looks like this:

```json
{"error": "invalid", "message": "Venue is required."}
```

`error` is a stable code for programs to check. `message` is text to show people.

| Status | `error` | When |
|---|---|---|
| 400 | `bad_request` | The body isn't valid JSON, or has unknown fields. |
| 400 | `invalid` | The store refused the input: a missing name, a bad date, an unknown stamp design… |
| 400 | `bad_badge`, `bad_csv` | An uploaded SVG was rejected, or the CSV couldn't be read. |
| 401 | `unauthorized` | The council token is missing, expired or wrong. |
| 401 | `signed_out` | There is no student session. |
| 401 | `wrong_password` | The council login failed. |
| 404 | `not_found` | No such endpoint or record. |
| 404 | `not_configured` | An optional feature is off: sign-in, a wallet, Reboot ID. |
| 409 | `duplicate` | A student with that login already exists. |
| 415 | `unsupported_media_type` | The request has the wrong `Content-Type`. |
| 500 | `server_error` | Something went wrong on the server; the cause is in the server log. |

## Authentication

**Council (admin).** `POST /api/admin/login` with `{"password": "…"}` returns:

```json
{"token": "1797000000.ab12…", "expires_at": "2026-12-16T10:00:00Z"}
```

Send the token as `Authorization: Bearer <token>`. Login also sets it as the
`passport_admin` cookie (HttpOnly, SameSite=Strict), so a same-site frontend
can rely on the cookie instead. Tokens last 7 days. Changing `ADMIN_PASSWORD`
invalidates every token.

**Students.** Students sign in with reboot01:

1. Send the browser to `GET /api/auth/login`. It redirects to reboot01 (Gitea OAuth2 with PKCE).
2. reboot01 redirects back to `GET /api/auth/callback`.
3. The callback sets the `jawaz_session` cookie (HttpOnly, SameSite=Lax, 90 days).
   It then redirects to `FRONTEND_URL/jawaz`.
4. If sign-in fails, the callback redirects to `FRONTEND_URL/?signin_error=<code>`.
   The code is `expired`, `cancelled`, `unverified`, `unreachable` or `account`.

The `/api/me` endpoints always answer for whoever is signed in. Nobody can
open another student's passport.

**CORS.** Browsers may call the API from `FRONTEND_URL` and from any origin
in `CORS_ORIGINS`, with credentials (cookies) allowed. The student cookie is
`SameSite=Lax`, so the frontend must be on the same site as the API: the same
domain, or a subdomain of it.

## Public

| Endpoint | Returns |
|---|---|
| `GET /api/health` | `{"status":"ok"}`, or 503 if the database doesn't answer. |
| `GET /api/config` | `{"signin":true,"signin_url":"/api/auth/login","reboot_id_lookups":true,"apple_wallet":false,"google_wallet":true}` |
| `GET /api/stamps` | The built-in stamp designs: `[{"key","name","tagline","code","ink","image_url","icon_url"}]` |
| `GET /api/stamps/{key}.svg?date=DD.MM.YYYY` | A stamp's artwork (SVG), with that date printed on it (today if not given). |
| `GET /api/stamps/{key}/icon.svg` | A stamp's small icon (SVG, class `pp-stamp-icon`). |
| `GET /api/badges/{eventID}.svg` | An event's stamp or uploaded badge (SVG, served with a sandboxing CSP). |
| `GET /api/wallet/logo.png` | The wallet pass logo. Google Wallet fetches it from here. |

## Student (`jawaz_session` cookie)

| Endpoint | Returns |
|---|---|
| `GET /api/auth/login` | Redirect to reboot01. |
| `GET /api/auth/callback` | Redirect to the frontend (see above). |
| `POST /api/auth/signout` | 204; clears the cookie. |
| `GET /api/me` | The student (see *Student* below), with `qr_url: "/api/me/qr.png"`. |
| `GET /api/me/passport` | Their current passport, laid out (see below). |
| `GET /api/me/passports` | All their passports, current first: `[Passport]`. |
| `GET /api/me/passports/{id}` | One of their passports, laid out. Another student's passport is 404. |
| `GET /api/me/qr.png` | Their QR code (PNG). It holds the scan code only, not a link. |
| `GET /api/me/wallet/apple` | An Apple Wallet pass (`application/vnd.apple.pkpass`). |
| `GET /api/me/wallet/google` | `{"url": "https://pay.google.com/gp/v/save/…"}` |

### A laid-out passport

```jsonc
{
  "passport": { /* Passport */ },
  "id_page": {
    "surname": "Lovelace", "given_names": "Ada", "login": "ada", "cohort": "4",
    "reboot_id": "1785",            // "—" when unknown
    "issued": "01.09.2026", "expires": "31.12.2027",
    "passport_no": "R01-000007", "year": 2027,
    "archived": false,              // true for an earlier passport
    "mrz": ["PEBHRLOVELACE<<ADA<<<…", "R010000074BHR<<<<<<…"]
  },
  "spreads": [
    {"index": 0, "label": "Cover", "kind": "cover"},
    {"index": 1, "label": "Inside cover · ID page", "kind": "intro"},
    {"index": 2, "label": "Pages 2–3", "kind": "pages",
     "left":  {"number": 2, "label": "02", "stamp": { /* Stamp */ }, "archived": false},
     "right": {"number": 3, "label": "03", "stamp": null, "archived": false}}
  ],
  "stamps": [{
    "event_id": 1, "name": "Hackathon", "tagline": "Team build sprint",
    "date": "05.12.2026", "venue": "Lab", "verified_by": "Event Organisers",
    "kind": "hackathon",            // built-in design, "" for an uploaded SVG
    "ink": "#C2410C", "serial": "R01-HK-0002", "page": "02", "spread": 2,
    "badge_url": "/api/badges/1.svg"
  }],
  "shelf": [ /* Passport: earlier passports, newest first */ ],
  "qr_url": "/api/me/qr.png",       // current passport only
  "wallet": {"apple": "/api/me/wallet/apple", "google": "/api/me/wallet/google"}  // configured ones, current passport only
}
```

The pages are always padded so the last spread holds at least one empty page,
the space for the next stamp. An expired passport's empty pages are
`archived`.

## Council (bearer token or `passport_admin` cookie)

| Endpoint | Body | Returns |
|---|---|---|
| `POST /api/admin/login` | `{"password"}` | `{"token","expires_at"}` |
| `POST /api/admin/logout` | | 204; clears the cookie. |
| `GET /api/admin/session` | | `{"expires_at"}` or 401. |
| `GET /api/admin/overview` | | `{"today","students","events","stamps_given","reboot_id_lookups"}` |
| `GET /api/admin/students` | | `[Student]` |
| `POST /api/admin/students` | `{"name","login","cohort"?}` | 201 `{"student","reboot_id":{"result":"found"\|"not_found"\|"failed"\|"off","error"?},"message"}` |
| `GET /api/admin/students/{id}` | | `Student` |
| `DELETE /api/admin/students/{id}` | | 204 |
| `GET /api/admin/students/{id}/qr.png` | | That student's QR (PNG), for printed cards. |
| `POST /api/admin/students/import` | CSV (see below) | `{"added","duplicates","invalid","reboot_id_sync"?:{"updated","not_found","error"?},"message"}` |
| `POST /api/admin/students/sync` | | Looks everyone up in Reboot ID: `{"updated","not_found","message"}`. 409 when lookups are off; 502 if the lookup API fails. |
| `GET /api/admin/students/export.csv` | | CSV: `passport_no,name,login,first_name,last_name,reboot_id,cohort,stamps` |
| `GET /api/admin/events` | | `[Event]`, newest first. |
| `POST /api/admin/events` | see below | 201 `Event` |
| `GET /api/admin/events/{id}` | | `Event` |
| `DELETE /api/admin/events/{id}` | | 204. Its stamps are removed from passports too. |
| `GET /api/admin/editions` | | `{"current":Edition,"editions":[Edition],"renews_on","next_expiry"}` |
| `PATCH /api/admin/editions/current` | `{"expires_on"}` | Changes when this year's passports expire: `{"current","renewed","message"}`. A date in the past issues new passports straight away (`"renewed": true`). |
| `POST /api/admin/editions` | `{"expires_on"}` | Issues new passports to every student now: 201 `{"current","message"}` |
| `POST /api/admin/scan` | `{"event_id","code"}` | Awards the stamp (below). |

**Importing students.** Send CSV rows of `name,login[,cohort]`; a header row is
skipped. The CSV can be sent three ways:

- as the request body (`Content-Type: text/csv`);
- as JSON: `{"csv": "…"}`;
- as a multipart upload in the `csv` field.

The limit is 4 MB. Rows whose login already exists are counted as `duplicates`.

**Creating events.** Send JSON:

```json
{"name": "Hackathon", "date": "2026-12-05", "venue": "Lab", "tagline": "48 hours", "stamp": "hackathon", "badge_svg": "<svg …>"}
```

Or send a multipart form with the same fields and the badge as the file `badge`.
The event needs a `stamp` (a key from `/api/stamps`), an uploaded SVG badge, or both.
Badges must be under 1 MB and must not contain scripts, event handlers or external links.

**Scanning.** `code` can be any of these:

- what the QR code holds (the student's token, or an old `/p/{token}` URL);
- a passport number (`#00042`, `R01-000042`, `42`);
- a reboot01 login.

The response always has this shape:

```json
{"status": "awarded", "name": "Ada Lovelace", "badges": 3, "message": "Badge awarded for Hackathon!"}
```

`status` is one of:

- `awarded`, or `already` if they had the stamp (both 200);
- `unknown`, when no student matches the code (404);
- `bad_event`, when the event doesn't exist (404).

### Resources

```jsonc
// Student
{"id": 1, "name": "Ada Lovelace", "full_name": "ADA LOVELACE", "given_name": "Ada",
 "first_name": "Ada", "last_name": "Lovelace", "login": "ada", "cohort": "4",
 "reboot_id": 1785,                 // null until looked up
 "passport_no": "R01-000007", "stamps": 3, "created_at": "2026-09-01T08:00:00Z",
 "qr_url": "/api/admin/students/1/qr.png"}

// Event
{"id": 1, "name": "Hackathon", "date": "2026-12-05", "tagline": "", "venue": "Lab",
 "stamp": "hackathon", "attendees": 12, "badge_url": "/api/badges/1.svg"}

// Edition (one year's passports)
{"id": 2, "year": 2028, "issued_on": "2028-01-01", "expires_on": "2028-12-31",
 "current": true, "passports": 140, "stamps": 37}

// Passport
{"id": 9, "passport_no": "R01-000141", "year": 2027, "issued_on": "2026-09-01",
 "expires_on": "2027-12-31", "current": false, "stamps": 5, "url": "/api/me/passports/9"}
```

A student's token is never included in any response. The only place it
appears is inside their QR code image.
