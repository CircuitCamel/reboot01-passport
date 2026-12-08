# Passport API

The website also answers JSON under `/api`. It uses the same database, logins
and rules as the website, which keeps working as before.

Requests and responses are JSON (`Content-Type: application/json`) unless
noted. Dates are `YYYY-MM-DD` and times RFC 3339. The one exception is the
passport layout, whose dates are printed as in the passport, `DD.MM.YYYY`.
A student's token (what their QR code holds) is never sent.

## Errors

```json
{"error": "invalid", "message": "Venue is required."}
```

`error` is a stable code for programs to check. `message` is text to show people.

| Status | `error` | When |
|---|---|---|
| 400 | `bad_request` | The body isn't valid JSON or has unknown fields. |
| 400 | `invalid` | Refused input: a missing name, a bad date, an unknown stamp design… |
| 400 | `bad_badge` / `bad_csv` | An uploaded SVG was rejected, or the CSV couldn't be read. |
| 401 | `unauthorized` | The council token is missing, expired or wrong. |
| 401 | `signed_out` | No student is signed in. |
| 401 | `wrong_password` | The council login failed. |
| 404 | `not_found` | No such endpoint or record. |
| 409 | `duplicate` | A student with that login already exists. |
| 409 | `not_configured` | Reboot ID lookups are off. |
| 415 | `unsupported_media_type` | Wrong `Content-Type`. |
| 500 | `server_error` | Something went wrong on the server; the cause is in the server log. |

## Authentication

**Council.** `POST /api/admin/login` with `{"password": "…"}` returns:

```json
{"token": "1797000000.ab12…", "expires_at": "2026-12-16T10:00:00Z"}
```

Send the token as `Authorization: Bearer <token>`. It lasts 7 days, and
changing `ADMIN_PASSWORD` invalidates it.

The token and the website's admin login are interchangeable:

- The API also accepts the website's admin cookie.
- The token works on the website's admin URLs, for example
  `/admin/students/{id}/qr.png` and `/admin/students.csv`.

**Students.** Students sign in on the website with reboot01 (`/login`). The
`/api/me` endpoints then answer, using that session's cookie, for whoever is
signed in. Nobody can read another student's passport.

**CORS.** Set `CORS_ORIGINS` to let browser apps on other origins call `/api`
with cookies. For student calls, those apps must be on the same site
(for example a subdomain), because the student cookie is `SameSite=Lax`.

## Public

| Endpoint | Returns |
|---|---|
| `GET /api/health` | `{"status":"ok"}`, or 503 if the database doesn't answer. |
| `GET /api/config` | `{"signin":true,"signin_url":"/login","reboot_id_lookups":true,"apple_wallet":false,"google_wallet":true}` |
| `GET /api/stamps` | Built-in stamp designs: `[{"key","name","tagline","code","ink","image_url","icon_url"}]` |
| `GET /api/stamps/{key}.svg?date=DD.MM.YYYY` | A stamp's artwork with that date (default today). |
| `GET /api/stamps/{key}/icon.svg` | A stamp's small icon. |

Event badges are the website's `/badge/{eventID}.svg`.

## Student (signed in on the website)

| Endpoint | Returns |
|---|---|
| `GET /api/me` | `Student`, with `qr_url: "/jawaz/qr.png"`. |
| `GET /api/me/passport` | Their current passport, laid out (below). |
| `GET /api/me/passports` | All their passports, current first: `[Passport]`. |
| `GET /api/me/passports/{id}` | One of their passports, laid out. Another student's passport returns 404. |

### A laid-out passport

The layout is the same one the website's `/jawaz` page shows:

```jsonc
{
  "passport": { /* Passport */ },
  "id_page": {
    "surname": "Lovelace", "given_names": "Ada", "login": "ada", "cohort": "4",
    "reboot_id": "1785",           // "—" when unknown
    "issued": "01.09.2026", "expires": "31.12.2027",
    "passport_no": "R01-000007", "year": 2027, "archived": false,
    "mrz1": "PEBHRLOVELACE<<ADA<<<…", "mrz2": "R010000074BHR<<<<<<…"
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
    "kind": "hackathon", "ink": "#C2410C", "serial": "R01-HK-0002",
    "page": "02", "spread": 2, "badge_url": "/badge/1.svg"
  }],
  "shelf": [ /* Passport: earlier passports, newest first */ ],
  "qr_url": "/jawaz/qr.png",       // current passport only
  "wallet": {"apple": "/jawaz/wallet.pkpass", "google": "/jawaz/wallet/google"}  // configured ones, current passport only
}
```

## Council

| Endpoint | Body | Returns |
|---|---|---|
| `POST /api/admin/login` | `{"password"}` | `{"token","expires_at"}` |
| `POST /api/admin/logout` | | 204; clears the cookie. |
| `GET /api/admin/session` | | `{"expires_at"}`, or 401. |
| `GET /api/admin/overview` | | `{"today","students","events","stamps_given","reboot_id_lookups"}` |
| `GET /api/admin/students` | | `[Student]` |
| `POST /api/admin/students` | `{"name","login","cohort"?}` | 201 `{"student","reboot_id":{"result":"found"\|"not_found"\|"failed"\|"off","error"?}}` |
| `GET /api/admin/students/{id}` | | `Student` |
| `DELETE /api/admin/students/{id}` | | 204 |
| `POST /api/admin/students/import` | CSV `name,login[,cohort]` (header row optional) | `{"added","duplicates","invalid","reboot_id_sync"?:{"updated","not_found","error"?}}` |
| `POST /api/admin/students/sync` | | `{"updated","not_found","message"}`. 409 when lookups are off; 502 if the Reboot ID API fails. |
| `GET /api/admin/events` | | `[Event]`, newest first. |
| `POST /api/admin/events` | `{"name","date","venue","tagline"?,"stamp"?,"badge_svg"?}` | 201 `Event`. Needs a `stamp` key from `/api/stamps`, or an SVG badge under 1 MB. |
| `GET /api/admin/events/{id}` | | `Event` |
| `DELETE /api/admin/events/{id}` | | 204. Its stamps are removed from passports too. |
| `GET /api/admin/editions` | | `{"current":Edition,"editions":[Edition],"renews_on","next_expiry"}` |
| `PATCH /api/admin/editions/current` | `{"expires_on"}` | `{"current","renewed"}`. A date in the past issues new passports straight away. |
| `POST /api/admin/editions` | `{"expires_on"}` | Issues new passports to every student now: 201 `{"current"}` |
| `POST /api/admin/scan` | `{"event_id","code"}` | `{"status","name","badges","message"}` (below). |

**Importing students.** Send the CSV in one of three ways:

- as the request body (`Content-Type: text/csv`);
- as JSON: `{"csv": "…"}`;
- as a multipart upload in the `csv` field.

**Scanning.** This is the same endpoint the website's scanner uses
(`/admin/api/scan`). `code` can be any of these:

- what a QR code holds;
- a passport number (`#00042`, `R01-000042`, `42`);
- a reboot01 login.

`status` is one of:

- `awarded`, or `already` if they already had the stamp (both 200);
- `unknown`, when no student matches the code (404);
- `bad_event`, when the event doesn't exist (404).

### Resources

```jsonc
// Student
{"id": 1, "name": "Ada Lovelace", "full_name": "ADA LOVELACE", "given_name": "Ada",
 "first_name": "Ada", "last_name": "Lovelace", "login": "ada", "cohort": "4",
 "reboot_id": 1785,                // null until looked up
 "passport_no": "R01-000007", "stamps": 3, "created_at": "2026-09-01T08:00:00Z",
 "qr_url": "/admin/students/1/qr.png"}

// Event
{"id": 1, "name": "Hackathon", "date": "2026-12-05", "tagline": "", "venue": "Lab",
 "stamp": "hackathon", "attendees": 12, "badge_url": "/badge/1.svg"}

// Edition (one year's passports)
{"id": 2, "year": 2028, "issued_on": "2028-01-01", "expires_on": "2028-12-31",
 "current": true, "passports": 140, "stamps": 37}

// Passport
{"id": 9, "passport_no": "R01-000141", "year": 2027, "issued_on": "2026-09-01",
 "expires_on": "2027-12-31", "current": false, "stamps": 5, "url": "/api/me/passports/9"}
```

## Example

```sh
B=http://localhost:8080
TOKEN=$(curl -s -H 'Content-Type: application/json' -d '{"password":"<ADMIN_PASSWORD>"}' $B/api/admin/login | jq -r .token)
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{"name":"Hackathon","date":"2026-12-05","venue":"Lab","stamp":"hackathon"}' $B/api/admin/events
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{"event_id":1,"code":"ada"}' $B/api/admin/scan
```
