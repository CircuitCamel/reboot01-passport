# Design spec: sign-in pages and council admin

**For:** Claude Design, working in the existing **"Reboot01 Event Passport"** canvas
**Goal:** design the remaining screens of the Reboot01 Event Passport web app so they
match the passport design already on that canvas. Once approved, these designs are
built into the app's Go templates, so they must describe what the app really does
(listed below) and stay buildable (see [Build constraints](#build-constraints)).

---

## 1. What to deliver

Add these artboards to the existing canvas, on a new page called **"Sign-in & admin"**.
Every artboard comes in **Light** and **Dark** (two artboards side by side, or one
artboard with a Light/Dark tweak). Phone artboards are 390 wide; desktop artboards
are 1440 wide and fluid (`expand: fill`).

| # | Artboard | Sizes | States to show |
|---|---|---|---|
| 1 | Student sign-in (`/`) | phone + desktop | Signed out · Welcome back · Sign-in unavailable · Error banner |
| 2 | Council login (`/admin/login`) | phone + desktop | Default · Wrong password |
| 3 | Admin dashboard (`/admin`) | desktop + phone | Populated · Empty (no events, no students) · Success message · Error message |
| 4 | Confirm-delete dialog | desktop | Delete event · Delete student |
| 5 | Scanner (`/admin/scan`) | **phone first** + desktop | Pick an event · Ready (camera off) · Scanning · Awarded · Already stamped · Error |
| 6 | Print QR cards (`/admin/print`) | desktop screen + A4 print | Cards grid · No students |

Also add reusable components to the canvas's component row, next to the existing
passport components: **AppHeader**, **ThemeToggle**, **Banner** (success / warning /
error), **Field** (label + input + hint + error), **StampPicker**, **EventCard**,
**StudentRow**, **ConfirmDialog**, **ScanResult**.

Do **not** change the existing passport artboards (Main, Cover, InsideCover, IdPage,
BadgePage, AllPages).

---

## 2. Product context

- **The app:** each Reboot01 student has a digital event passport with a personal QR
  code. At events, student-council members scan the QR and the student gets that
  event's stamp on a new passport page.
- **Students** sign in with their reboot01 account (the reboot01 Gitea, an outside
  login page we don't control), then see their passport at `/jawaz`. They mostly use
  **phones**.
- **Council members** share one admin password. They manage events and students on a
  **laptop**, and scan QR codes at events on a **phone** (the scanner must be excellent
  one-handed, outdoors, in a hurry).
- **Language:** English UI, with the Arabic title **جواز الفعاليات** used as a brand
  accent (as on the passport cover). No full Arabic translation needed.
- **Scale:** dozens of events, up to ~500 students.

---

## 3. Visual system (reuse the passport design)

Use the passport design's look, not a new one. Reuse its header, pill buttons,
stamp-list cards, stamp SVGs, logo and mark exactly.

### 3.1 Themes

The app has **Light** and **Dark** only. A **ThemeToggle** pill sits fixed at the
**top right of every page** (36px tall, sun icon + "LIGHT" / moon icon + "DARK",
mono 12px caps). It switches the page; the first visit follows the device setting.
Leave room for it: headers keep ~130px clear on the right at desktop; on phones it
sits above the header row.

### 3.2 Colors

Passport objects (cover, pages, stamps) keep their own colors in both themes.
The page around them ("chrome") switches:

| Token | Light | Dark | Use |
|---|---|---|---|
| `bg` | `#E4E8EC` + dot grid `rgba(20,32,46,.09)` 1px / 22px | `#10161E` + dots `rgba(255,255,255,.06)` | page background |
| `ink` | `#14202E` | `#E8EDF2` | text, pill-button outline |
| `on-ink` | `#F2EEE3` | `#10161E` | text on a filled ink button |
| `muted` | `#4A5866` | `#A3B0BC` | eyebrows, meta, labels |
| `sub` | `#3D4A57` | `#BAC5CF` | body copy |
| `card` | `rgba(255,255,255,.55)` | `rgba(255,255,255,.04)` | cards, panels |
| `card-hover` / selected | `#FFFFFF` | `rgba(255,255,255,.09)` | |
| `card-line` | `#C3CBD3` | `#2B3846` | card borders, dividers |
| `focus` | `#0E7490` | `#22D3EE` | 3px focus ring, 3px offset |
| `header` | `#13213C` | `#13213C` | top bar (both themes) |
| `foil` | `#D6B36A` | `#D6B36A` | header kicker, accents |
| `cream` | `#F2EEE3` | `#F2EEE3` | text on the header |

Status colors (pick shades that pass 4.5:1 for text in both themes):
**success** teal (`#0E7490` family), **warning** amber (`#B7791F` family),
**danger** `#BE185D`/`#C2410C` family. Never rely on color alone: pair with an icon
and words.

### 3.3 Type

- **Space Grotesk** 400/500/600/700: UI and headings (h1 `clamp(34px, 4.4vw, 52px)`,
  700, -0.025em; section titles 20px 700).
- **JetBrains Mono** 400/500/700: eyebrows, labels, numbers, codes, dates (12px caps,
  letter-spacing 0.1–0.16em).
- **Noto Kufi Arabic** 500/600: only the Arabic title.
- No other fonts. Body 16px / 1.55.

### 3.4 Shapes and components

- **Pill button** (`.pp-btn`): 44px min height, radius 999, 1px `ink` outline,
  transparent; hover fills `ink` with `on-ink` text; disabled 35% opacity.
  Add a **primary** variant (filled `ink`) and a **danger** variant for this work.
- **Cards**: radius 14, 1px `card-line`, `card` fill; selected = white/lighter fill +
  `ink` border + 1px `ink` ring (as in "Stamps in this passport").
- **Inputs**: 44px tall, radius 10, 1px `card-line`, `card` fill; focus ring `focus`.
- **Header** (`AppHeader`): `#13213C` bar, Reboot01 logo (30px tall) · 1px divider ·
  mono kicker in `foil`. Right side: page-specific items (see each page).
- Icons: simple inline stroke SVGs (1.8–2px stroke, round caps). **No emoji.**
- Motion: 150–450ms ease, nothing that blocks; respect reduced motion.

### 3.5 Assets on the canvas

- Reboot01 logo (white "reboot" + teal "01" block) and the small "01" mark, already
  uploaded to this canvas; use only these for branding.
- The six stamp designs (Piscine Go, Hackathon, Piscine JS, Game Jam, Tech Talk,
  Demo Day), each with a small list icon; use them wherever an event is shown.

---

## 4. Build constraints

So the designs can be implemented without changes:

- Plain server-rendered HTML + CSS + a little vanilla JS. No component framework.
- **Only** the three fonts above, the logo/mark images, the stamp SVGs and inline SVG
  icons. No photos, illustrations, external images or icon fonts.
- Everything must work from **360px to 1440px**: forms stack, tables either scroll in
  their own box or become cards on phones, navigation wraps.
- Real controls: `<button>`, `<a href>`, `<input>` with a visible `<label>`, `<select>`,
  `<dialog>`. Touch targets ≥ 44px. Text contrast ≥ 4.5:1 in both themes.
- Copy below is what the app actually says. Keep the meaning; you may tighten wording.
  Dynamic values are shown in `{braces}`.
- Show realistic data: the six events above, names like *Fatima Al Khalifa*,
  usernames like `fkhalifa`, passport numbers like `#00042`.
- Dates are shown as **DD.MM.YYYY** everywhere (as in the passport).

---

## 5. Pages

### 5.1 Student sign-in — `/`

The public entry point. Students arrive here from a shared link or a poster QR.
Keep it short: brand, one sentence, one action. Consider a small, tilted passport
**Cover** (reuse the component) as the hero.

**Header:** AppHeader with kicker "EVENT PASSPORT". No nav. ThemeToggle top right.

**State A: Signed out (main state)**
- Eyebrow: "REBOOT01 CODING INSTITUTE · BAHRAIN"
- Title: "Your event passport"
- Text: "Collect a stamp at every Reboot01 event."
- Primary button: **"Sign in with reboot01"** → goes to the reboot01 login page.
- Small note under it: "You'll sign in on learn.reboot01.com, then come back here."

**State B: Welcome back** (the browser is still signed in)
- Title: "Welcome back, {first name}!"
- Primary button: **"Open my passport"** → `/jawaz`
- Secondary text button: "Not you? Sign out"

**State C: Sign-in unavailable** (not set up yet)
- Text: "Student sign-in isn't available yet. Check back soon!"
- No button.

**State D: Error banner** above the button (State A layout), one of:
- "reboot01 sign-in was cancelled."
- "Your sign-in session expired. Please try again."
- "Sign-in could not be verified. Please try again."
- "Could not reach reboot01. Please try again."
- "Could not open your passport: username {username} is already linked to a different reboot01 account"

Notes: there is **no link to the council login** on this page (on purpose).

### 5.2 Council login — `/admin/login`

A quiet, single-purpose page for council members.

- AppHeader, kicker "COUNCIL". ThemeToggle.
- Card centered, max 420px wide:
  - Title: "Council login"
  - Text: "For student council members. Use the shared council password."
  - Field: **Password** (type password, autofocus, show/hide toggle allowed)
  - Primary button: **"Log in"** (full width)
- **Wrong password** state: error under the field: "Wrong password." The field
  keeps focus; the page responds after a short delay (show nothing special for it).
- After login, the member lands on the page they were trying to open (usually
  `/admin` or `/admin/scan`).
- A plain "← Back to student sign-in" link at the bottom is fine.

### 5.3 Admin dashboard — `/admin`

Where council members manage events and students on a laptop. Must also be usable
on a phone.

**Header (AppHeader):** kicker "COUNCIL ADMIN". Nav on the right (wraps / collapses
into a menu on phones):
- **Scanner** → `/admin/scan` (most used; make it the most prominent)
- **Print QR cards** → `/admin/print`
- **Export CSV** → downloads `passports.csv`
- **Log out**

**Message banner** (top of content, after any action, dismissible). Examples:
- Success: "Created event {name}." · "Added {name}." · "Student deleted." ·
  "Event deleted (its badges were removed from passports)." ·
  "Import done: {n} added, {n} already existed, {n} invalid rows."
- Error: "A student with that student ID already exists." ·
  "Choose a stamp design or upload an SVG badge." · "Unknown stamp design." ·
  "Badge rejected: {reason}" · "Upload too large or invalid (badge must be under 1 MB)." ·
  "Could not create event: {reason}" · "Choose a CSV file or paste CSV text." ·
  "Import stopped after {n} added: {reason}"

**Summary row** (new, small): three stat tiles: *Events* {count} · *Students*
{count} · *Stamps given* {total}. Mono numbers.

**Section: Events**
- **Create event** form (collapsible card on desktop, or a "New event" button that
  opens it):
  - Event name* (placeholder "Hackathon 2026", max 80)
  - Date* (date picker)
  - **Stamp design** (StampPicker): six options showing each stamp's small icon and
    name, plus "Upload my own SVG". Default: Piscine Go.
  - Tagline (optional, max 80): "Shown under the event name"
  - Venue* (max 80): placeholder "Reboot01 campus"
  - There is **no "Verified by" field**: each stamp records the admin who scanned the
    student in. With today's single shared login that is "Event Organisers"; separate
    admin accounts are planned, so leave room in the header for the signed-in admin's
    name (e.g. "Event Organisers" next to Log out).
  - Own badge: SVG file upload, max 1 MB. Required only when "Upload my own SVG" is
    chosen; otherwise optional. Hint: "Plain SVG only, no scripts or external links."
  - Button: **"Create event"**
- **Event list**: newest date first. Each **EventCard** shows the stamp (rendered
  with the event's date), event name, date, "{n} attended", and venue if set.
  Actions: **Scan** (primary, → scanner for this event) and **Delete** (danger,
  opens ConfirmDialog).
- **Empty state:** "No events yet. Create one to start stamping passports."

**Section: Students** ({count})
- **Add one** form: Full name* · reboot01 username* · Cohort (optional) ·
  button **"Add student"**. Hint: "Students who sign in with reboot01 are added
  automatically."
- **Import CSV** form: file input *or* paste box; columns
  `name,student_code,cohort` (cohort and header row optional); hint: "student_code is
  the reboot01 username, so the student is linked when they sign in. Existing ones are
  skipped." Button **"Import"**.
- **Student table** (StudentRow): **No.** (`#00042`) · **Name** · **Username** ·
  **Cohort** · **Stamps** (count) · **Delete** (danger, ConfirmDialog).
  Sorted by name. Add a **search box** ("Search name or username") above the table
  (filters as you type). On phones, rows become stacked cards.
- **Empty state:** "No students yet. They appear when they sign in, or add them above."

### 5.4 Confirm-delete dialog

Native-dialog style, centered, focus on the safe button.
- Event: title "Delete {event name}?" · text "Its stamp will be removed from every
  passport. This can't be undone." · buttons **Cancel** / **Delete event** (danger).
- Student: title "Delete {name}?" · text "Their passport and all its stamps will be
  deleted. This can't be undone." · buttons **Cancel** / **Delete student** (danger).

### 5.5 Scanner — `/admin/scan` (phone first)

Used standing at an event entrance, phone in one hand. Big, high-contrast, glanceable.

**Header:** "← Admin" on the left, title "Scanner". ThemeToggle.

**State 1: Pick an event** (no event chosen yet)
- Title: "Which event are you scanning for?"
- List of EventCards (stamp, name, date, "{n} attended"), each a big tap target
  "Scan for this event". Today's event first if there is one.
- Empty: "No events yet. Create one first." (link to `/admin`).

**State 2: Ready** (event chosen, camera off)
- Event strip: stamp icon, event name, date · "Change event" link.
- Square camera area (black) with a dashed target square and a big **"Start camera"**
  button in the middle.
- Status line: "Point the camera at a passport QR code."
- Manual entry: input "…or type/paste a passport code" + button **"Award"**.
- "This session" log (empty).

**State 3: Scanning** — live camera in the square, target square visible, the
Start button gone.

**State 4: Result** (shown big, right under the camera, plus a short beep/vibration;
stays until the next scan):
- **Awarded** (success): "{name}: Badge awarded for {event}!" + "{n} stamps in total".
- **Already stamped** (warning): "{name}: Already has the {event} badge."
- **Error** (danger), one of: "Not a passport QR code." · "No passport found for this
  code." · "That event no longer exists." · "Network error — try again." ·
  "Could not start camera. Camera needs HTTPS (or localhost)."
- "This session" log: newest first, one line each: time · message, colored by result.
  Show 3–4 entries in the mock.

### 5.6 Print QR cards — `/admin/print`

- Screen: header with "← Back" and the hint "Use your browser's print dialog to print
  these cards." Grid of cards.
- **Card:** the student's QR code (square, crisp), name, "#00042 · fkhalifa",
  optionally the small Reboot01 mark and "EVENT PASSPORT". Dashed cut border.
- **Print (A4):** 3 columns, white background, black text, no header/toggle, cards
  never split across pages. Show one A4 artboard.
- Empty: "No students yet."

---

## 6. Out of scope

- The passport itself (`/jawaz`), already designed and built.
- The reboot01 login page (external), Apple/Google Wallet pass art, emails.

## 7. Checklist before handing back

- [ ] Every listed artboard exists in Light and Dark at the listed sizes.
- [ ] Only the three fonts, the logo/mark, stamp SVGs and inline stroke icons are used.
- [ ] ThemeToggle at the top right on every page, with room left for it.
- [ ] All states and messages above are shown somewhere.
- [ ] Works at 390px: no horizontal scroll, 44px targets, forms stacked.
- [ ] Contrast ≥ 4.5:1 for text in both themes; visible focus rings.
- [ ] New components added to the component row; passport artboards untouched.
