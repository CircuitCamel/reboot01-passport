package store

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	migrate "github.com/rubenv/sql-migrate"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// day is 9:00 local time on the given date.
func day(iso string) time.Time {
	t, err := time.ParseInLocation(isoDate, iso, time.Local)
	if err != nil {
		panic(err)
	}
	return t.Add(9 * time.Hour)
}

const sampleSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4" fill="gold"/></svg>`

func TestStudentsAndAward(t *testing.T) {
	s := testStore(t)

	st, err := s.CreateStudent("Ada Lovelace", "S001")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Token) != 32 {
		t.Fatalf("token length = %d", len(st.Token))
	}
	if _, err := s.CreateStudent("Someone Else", "S001"); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate, got %v", err)
	}
	if _, err := s.CreateStudent("  ", "S002"); err == nil {
		t.Fatal("expected error for blank name")
	}
	if got, err := s.StudentByToken(st.Token); err != nil || got.Name != "Ada Lovelace" {
		t.Fatalf("StudentByToken = %+v, %v", got, err)
	}
	if _, err := s.StudentByToken("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if got, err := s.StudentByCode(" s001 "); err != nil || got.ID != st.ID {
		t.Fatalf("StudentByCode = %+v, %v", got, err)
	}

	ev, err := s.CreateEvent(EventInput{Name: "Hackathon", Date: "2026-12-01", Venue: "Lab"}, []byte(sampleSVG))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []EventInput{
		{Name: "Bad date", Date: "12/01/2026", Venue: "Lab"},
		{Name: "No venue", Date: "2026-12-01"},
	} {
		if _, err := s.CreateEvent(bad, []byte(sampleSVG)); err == nil {
			t.Errorf("%s: expected an error", bad.Name)
		}
	}
	if _, err := s.CreateEvent(EventInput{Name: "No stamp", Date: "2026-12-01", Venue: "Lab"}, nil); err == nil {
		t.Error("an event needs a stamp design or a badge")
	}

	if ok, err := s.Award(st.ID, ev.ID, DefaultVerifier); err != nil || !ok {
		t.Fatalf("first award = %v, %v", ok, err)
	}
	if ok, err := s.Award(st.ID, ev.ID, "Someone Else"); err != nil || ok {
		t.Fatalf("second award should be a no-op, got %v, %v", ok, err)
	}
	p, _ := s.CurrentPassport(st.ID)
	stamps, err := s.Stamps(p.ID)
	if err != nil || len(stamps) != 1 || stamps[0].Name != "Hackathon" || stamps[0].VerifiedBy != DefaultVerifier {
		t.Fatalf("stamps = %+v, %v", stamps, err)
	}
	if evs, _ := s.ListEvents(); len(evs) != 1 || evs[0].AttendeeCount != 1 {
		t.Fatalf("events = %+v", evs)
	}
	if sts, _ := s.ListStudents(); len(sts) != 1 || sts[0].StampCount != 1 || sts[0].PassportNo != 0 {
		t.Fatalf("students = %+v", sts)
	}

	// Deleting the event removes the stamp.
	if err := s.DeleteEvent(ev.ID); err != nil {
		t.Fatal(err)
	}
	if stamps, _ := s.Stamps(p.ID); len(stamps) != 0 {
		t.Fatalf("expected cascade delete, got %+v", stamps)
	}
}

func TestPassportNumbers(t *testing.T) {
	s := testStore(t)
	a, _ := s.CreateStudent("A", "a")
	b, _ := s.CreateStudent("B", "b")
	if a.PassportNo != 0 || b.PassportNo != 1 {
		t.Fatalf("numbers = %d, %d; want 0, 1", a.PassportNo, b.PassportNo)
	}
	// A failed insert (duplicate) must not consume a number.
	if _, err := s.CreateStudent("Dup", "a"); !errors.Is(err, ErrDuplicate) {
		t.Fatal(err)
	}
	// Deleting the newest student must not free its number for reuse.
	s.DeleteStudent(b.ID)
	c, _ := s.CreateStudent("C", "c")
	if c.PassportNo != 2 {
		t.Fatalf("after delete got %d, want 2", c.PassportNo)
	}
	if got, _ := s.StudentByPassportNo(2); got == nil || got.ID != c.ID {
		t.Fatalf("by number: %+v", got)
	}
}

func TestStudentForGitea(t *testing.T) {
	s := testStore(t)

	pre, _ := s.CreateStudent("Ada Lovelace", "ADA")
	st, err := s.StudentForGitea("101", "ada", "Ada L.")
	if err != nil || st.ID != pre.ID || st.Name != "Ada Lovelace" {
		t.Fatalf("expected to link pre-imported student, got %+v, %v", st, err)
	}
	st, err = s.StudentForGitea("101", "ada-renamed", "Ada")
	if err != nil || st.ID != pre.ID {
		t.Fatalf("expected same student by sub, got %+v, %v", st, err)
	}
	st, err = s.StudentForGitea("202", "alan", "")
	if err != nil || st.StudentCode != "alan" || st.Name != "alan" {
		t.Fatalf("expected new student, got %+v, %v", st, err)
	}
	if _, err := s.StudentForGitea("303", "alan", "Imposter"); err == nil {
		t.Fatal("expected error when username is linked to another account")
	}
	if _, err := s.StudentForGitea("", "x", "x"); err == nil {
		t.Fatal("expected error for missing sub")
	}
}

func TestRebootProfileAndNames(t *testing.T) {
	s := testStore(t)
	st, _ := s.CreateStudent("FATIMA AL KHALIFA", "fk")
	if st.DisplayName() != "Fatima Al Khalifa" || st.GivenName() != "Fatima" {
		t.Fatalf("from full name: %q / %q", st.DisplayName(), st.GivenName())
	}
	if sur, given := st.Names(); sur != "Al Khalifa" || given != "Fatima" {
		t.Fatalf("names: %q %q", sur, given)
	}
	s.SetStudentCohort(st.ID, " 3 ")
	s.ApplyRebootProfile(st.ID, 1785, "HUSSAIN ALI", "ADWAN", "")
	st, _ = s.StudentByID(st.ID)
	if st.RebootID != 1785 || st.Cohort != "3" || st.DisplayName() != "Hussain Ali Adwan" || st.GivenName() != "Hussain" {
		t.Fatalf("after profile: %+v", st)
	}
	// Empty values never overwrite stored ones.
	s.ApplyRebootProfile(st.ID, 0, "", "", "")
	if st, _ = s.StudentByID(st.ID); st.RebootID != 1785 || st.FirstName != "HUSSAIN ALI" {
		t.Fatalf("overwritten: %+v", st)
	}
}

func TestTitleAndSplitName(t *testing.T) {
	for in, want := range map[string]string{
		"FATIMA AL-KHALIFA":   "Fatima Al-Khalifa",
		"fatima  al khalifa ": "Fatima Al Khalifa",
		"hUSSAIN":             "Hussain",
		"o'brien":             "O'Brien",
		"علي حسن":             "علي حسن", // no case in Arabic: unchanged
		"":                    "",
	} {
		if got := TitleName(in); got != want {
			t.Errorf("TitleName(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string][2]string{
		"Ada Lovelace":            {"Lovelace", "Ada"},
		"Fatima Al Khalifa":       {"Al Khalifa", "Fatima"},
		"Ali bin Ahmed Al Rashid": {"Al Rashid", "Ali bin Ahmed"},
		"Ludwig van Beethoven":    {"van Beethoven", "Ludwig"},
		"Al Rashid":               {"Rashid", "Al"}, // keeps a given name
		"Plato":                   {"Plato", ""},
		"  ":                      {"", ""},
	} {
		if s, g := splitName(in); s != want[0] || g != want[1] {
			t.Errorf("splitName(%q) = %q, %q", in, s, g)
		}
	}
}

func TestSessionSecretIsStable(t *testing.T) {
	s := testStore(t)
	a, err := s.SessionSecret()
	if err != nil || len(a) != 32 {
		t.Fatalf("secret: %q %v", a, err)
	}
	if b, _ := s.SessionSecret(); b != a {
		t.Fatalf("secret changed: %q, %q", a, b)
	}
}

func TestPassportsRenewOnFirstOfJanuary(t *testing.T) {
	s := testStore(t)
	ada, _ := s.CreateStudent("Ada Lovelace", "ada")
	alan, _ := s.CreateStudent("Alan Turing", "alan")
	ev1, _ := s.CreateEvent(EventInput{Name: "Hackathon", Date: "2027-06-01", Venue: "Lab", Stamp: "hackathon"}, nil)
	ev2, _ := s.CreateEvent(EventInput{Name: "Ghabga", Date: "2028-02-20", Venue: "Majlis", Stamp: "ghabga"}, nil)

	// The first passports expire on 31.12.2027.
	cur, err := s.CurrentEdition()
	if err != nil || cur.ExpiresOn != "2027-12-31" || cur.Year() != 2027 || cur.Passports != 2 {
		t.Fatalf("first edition: %+v %v", cur, err)
	}
	old, _ := s.CurrentPassport(ada.ID)
	if old.No != ada.PassportNo || !old.Current {
		t.Fatalf("ada's passport: %+v", old)
	}
	s.Award(ada.ID, ev1.ID, DefaultVerifier)

	// Nothing happens on the last day…
	if ed, err := s.RenewIfExpired(day("2027-12-31")); ed != nil || err != nil {
		t.Fatalf("renewed too early: %+v %v", ed, err)
	}
	// …and on 1 January everyone gets a new passport for the year.
	ed, err := s.RenewIfExpired(day("2028-01-01"))
	if err != nil || ed == nil || ed.IssuedOn != "2028-01-01" || ed.ExpiresOn != "2028-12-31" || ed.Passports != 2 || ed.Stamps != 0 {
		t.Fatalf("renewal: %+v %v", ed, err)
	}
	if again, _ := s.RenewIfExpired(day("2028-01-01")); again != nil {
		t.Fatal("renewed twice")
	}

	// New numbers, continuing the counter; the old passport keeps its stamp.
	ada, _ = s.StudentByID(ada.ID)
	alan, _ = s.StudentByID(alan.ID)
	if ada.PassportNo != 2 || alan.PassportNo != 3 {
		t.Fatalf("new numbers: ada #%d, alan #%d", ada.PassportNo, alan.PassportNo)
	}
	ps, _ := s.StudentPassports(ada.ID)
	if len(ps) != 2 || !ps[0].Current || ps[0].Year() != 2028 || ps[1].Current || ps[1].Year() != 2027 || ps[1].StampCount != 1 || ps[0].StampCount != 0 {
		t.Fatalf("ada's passports: %+v", ps)
	}
	if eds, _ := s.ListEditions(); len(eds) != 2 || eds[1].ExpiresOn != "2027-12-31" || eds[1].Stamps != 1 {
		t.Fatalf("editions: %+v", eds)
	}

	// New stamps go in the new passport; an old stamp can't be earned twice.
	s.Award(ada.ID, ev2.ID, DefaultVerifier)
	if ok, _ := s.Award(ada.ID, ev1.ID, DefaultVerifier); ok {
		t.Fatal("re-awarded an event from last year")
	}
	if st, _ := s.Stamps(ps[0].ID); len(st) != 1 || st[0].Name != "Ghabga" {
		t.Fatalf("new passport stamps: %+v", st)
	}
	if st, _ := s.Stamps(ps[1].ID); len(st) != 1 || st[0].Name != "Hackathon" {
		t.Fatalf("old passport stamps: %+v", st)
	}
	if st, _ := s.StudentByID(ada.ID); st.StampCount != 2 {
		t.Fatalf("total stamps: %d", st.StampCount)
	}

	// The old passport number still finds the student.
	if st, err := s.StudentByPassportNo(old.No); err != nil || st.ID != ada.ID {
		t.Fatalf("old number: %+v %v", st, err)
	}
	// Another student's passport isn't theirs to open.
	if _, err := s.PassportByID(alan.ID, ps[1].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's passport: %v", err)
	}

	// New students get a passport in the current year.
	nb, _ := s.CreateStudent("Grace Hopper", "grace")
	if p, _ := s.CurrentPassport(nb.ID); p.Year() != 2028 || p.No != 4 {
		t.Fatalf("new student: %+v", p)
	}
}

func TestIssueAndExpiry(t *testing.T) {
	s := testStore(t)
	s.CreateStudent("Ada", "ada")
	if err := s.SetCurrentExpiry("2027-06-30"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCurrentExpiry("nope"); err == nil {
		t.Error("bad date accepted")
	}
	if err := s.SetCurrentExpiry("1999-01-01"); err == nil {
		t.Error("expiry before issue accepted")
	}
	cur, _ := s.CurrentEdition()
	if _, err := s.IssuePassports(cur.IssuedOn, cur.IssuedOn); err == nil {
		t.Error("new passports must expire after they are issued")
	}

	// Issuing on a later day ends the previous passports the day before.
	ed, err := s.IssuePassports("2027-03-10", "2027-12-31")
	if err != nil || ed.Passports != 1 {
		t.Fatalf("issue: %+v %v", ed, err)
	}
	if eds, _ := s.ListEditions(); eds[1].ExpiresOn != "2027-03-09" {
		t.Fatalf("previous edition: %+v", eds[1])
	}
}

// oldSchema is the database of the first versions, from before yearly
// passports, Reboot ID data, venues and verifiers, with passport numbers.
const oldSchema = `
CREATE TABLE students (id INTEGER PRIMARY KEY, token TEXT NOT NULL UNIQUE, name TEXT NOT NULL,
	student_code TEXT NOT NULL UNIQUE, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	gitea_sub TEXT, passport_no INTEGER);
CREATE UNIQUE INDEX students_passport_no ON students(passport_no);
CREATE TABLE events (id INTEGER PRIMARY KEY, name TEXT NOT NULL, event_date TEXT NOT NULL,
	badge_svg BLOB NOT NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE attendance (student_id INTEGER NOT NULL REFERENCES students(id) ON DELETE CASCADE,
	event_id INTEGER NOT NULL REFERENCES events(id) ON DELETE CASCADE,
	scanned_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY (student_id, event_id));
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT INTO students(id, token, name, student_code, passport_no) VALUES
	(1, 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'Ada', 'ada', 0),
	(2, 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', 'Alan', 'alan', 1);
INSERT INTO settings VALUES('next_passport_no', '2');
INSERT INTO events(id, name, event_date, badge_svg) VALUES(1, 'Demo Day', '2026-11-01', x'00');
INSERT INTO attendance(student_id, event_id) VALUES(1, 1);
`

func TestMigrateOldDatabase(t *testing.T) {
	path := t.TempDir() + "/old.db"
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(oldSchema); err != nil {
		t.Fatal(err)
	}
	// "make migrate-status" before the upgrade leaves an empty table behind.
	if _, err := db.Exec(`CREATE TABLE schema_migrations (id TEXT NOT NULL PRIMARY KEY, applied_at DATETIME)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, c := range oldColumns {
		if ok, _ := s.hasColumn(c.table, c.column); !ok && c.column != "passport_no" {
			t.Errorf("%s.%s not added", c.table, c.column)
		}
	}
	// The old numbers moved to the passports table and the column is gone.
	if ok, _ := s.hasColumn("students", "passport_no"); ok {
		t.Error("students.passport_no should be dropped")
	}
	assertMigrated(t, s)
	// Each student keeps their number, now on their first yearly passport,
	// and the stamp is in it, verified by the council.
	cur, _ := s.CurrentEdition()
	if cur.ExpiresOn != "2027-12-31" || cur.Passports != 2 || cur.Stamps != 1 {
		t.Fatalf("first edition: %+v", cur)
	}
	ada, _ := s.StudentByID(1)
	p, _ := s.CurrentPassport(ada.ID)
	stamps, _ := s.Stamps(p.ID)
	if ada.PassportNo != 0 || p.No != 0 || len(stamps) != 1 || stamps[0].VerifiedBy != DefaultVerifier {
		t.Fatalf("ada: %+v %+v %+v", ada, p, stamps)
	}
	if alan, _ := s.StudentByID(2); alan.PassportNo != 1 {
		t.Fatalf("alan: %+v", alan)
	}
	// The counter carries on after the old numbers.
	if g, _ := s.CreateStudent("Grace", "grace"); g.PassportNo != 2 {
		t.Fatalf("next number: %d", g.PassportNo)
	}
	// Opening again changes nothing.
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	if eds, _ := s.ListEditions(); len(eds) != 1 || eds[0].Passports != 3 {
		t.Fatalf("after reopening: %+v", eds)
	}
}

// assertMigrated checks that sql-migrate recorded every migration.
func assertMigrated(t *testing.T, s *Store) {
	t.Helper()
	files, _ := migrations.ReadDir("migrations")
	records, err := migrationSet.GetMigrationRecords(s.db, "sqlite3")
	if err != nil || len(records) != len(files) {
		t.Fatalf("schema_migrations has %d records for %d files (%v)", len(records), len(files), err)
	}
}

func TestMigrateNewDatabase(t *testing.T) {
	s := testStore(t)
	assertMigrated(t, s)
	if old, _ := s.hasColumn("students", "passport_no"); old {
		t.Error("new databases have no students.passport_no")
	}
	if cur, err := s.CurrentEdition(); err != nil || cur.ExpiresOn != "2027-12-31" || cur.Passports != 0 {
		t.Fatalf("first edition: %+v %v", cur, err)
	}
}

func TestMigrateDatabaseFromBeforeSQLMigrate(t *testing.T) {
	// A database made by the version just before sql-migrate: the full
	// schema, but no schema_migrations table yet.
	path := t.TempDir() + "/pre.db"
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ada, _ := s.CreateStudent("Ada", "ada")
	// (As if "make migrate-status" had run: the table exists but is empty.)
	if _, err := s.db.Exec(`DELETE FROM schema_migrations`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	assertMigrated(t, s)
	if st, _ := s.StudentByID(ada.ID); st.PassportNo != 0 {
		t.Fatalf("ada: %+v", st)
	}
	if eds, _ := s.ListEditions(); len(eds) != 1 || eds[0].Passports != 1 {
		t.Fatalf("editions: %+v", eds)
	}
}

func TestMigrationsGoDownAndUp(t *testing.T) {
	s := testStore(t)
	source := migrate.EmbedFileSystemMigrationSource{FileSystem: migrations, Root: "migrations"}
	if _, err := migrationSet.Exec(s.db, "sqlite3", source, migrate.Down); err != nil {
		t.Fatalf("down: %v", err)
	}
	if ok, _ := s.hasTable("students"); ok {
		t.Fatal("down left the students table")
	}
	if _, err := migrationSet.Exec(s.db, "sqlite3", source, migrate.Up); err != nil {
		t.Fatalf("up again: %v", err)
	}
	assertMigrated(t, s)
	if _, err := s.CreateStudent("Ada", "ada"); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateDatabaseFromRenamedMigration(t *testing.T) {
	// For a while the old-design branch had its own first migration,
	// 20261208000000-initial.sql, with fewer columns than main's.
	path := t.TempDir() + "/renamed.db"
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		CREATE TABLE students (id INTEGER PRIMARY KEY, token TEXT NOT NULL UNIQUE, name TEXT NOT NULL,
			student_code TEXT NOT NULL UNIQUE, gitea_sub TEXT, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
		CREATE TABLE events (id INTEGER PRIMARY KEY, name TEXT NOT NULL, event_date TEXT NOT NULL,
			badge_svg BLOB NOT NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
		CREATE TABLE editions (id INTEGER PRIMARY KEY, issued_on TEXT NOT NULL, expires_on TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
		CREATE TABLE passports (id INTEGER PRIMARY KEY, student_id INTEGER NOT NULL REFERENCES students(id) ON DELETE CASCADE,
			edition_id INTEGER NOT NULL REFERENCES editions(id), passport_no INTEGER NOT NULL UNIQUE,
			issued_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE (student_id, edition_id));
		CREATE TABLE attendance (student_id INTEGER NOT NULL REFERENCES students(id) ON DELETE CASCADE,
			event_id INTEGER NOT NULL REFERENCES events(id) ON DELETE CASCADE, passport_id INTEGER,
			scanned_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY (student_id, event_id));
		CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		CREATE TABLE schema_migrations (id TEXT NOT NULL PRIMARY KEY, applied_at DATETIME);
		INSERT INTO schema_migrations VALUES('20261208000000-initial.sql', '2026-12-08 17:17:46');
		INSERT INTO editions(id, issued_on, expires_on) VALUES(1, '2026-12-08', '2027-12-31');
		INSERT INTO students(id, token, name, student_code) VALUES(1, 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'Ada', 'ada');
		INSERT INTO passports(id, student_id, edition_id, passport_no) VALUES(1, 1, 1, 0);
		INSERT INTO settings VALUES('next_passport_no', '1');
		INSERT INTO events(id, name, event_date, badge_svg) VALUES(1, 'Demo Day', '2026-11-01', x'00');
		INSERT INTO attendance(student_id, event_id, passport_id) VALUES(1, 1, 1);`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	assertMigrated(t, s)
	for _, c := range oldColumns {
		if ok, _ := s.hasColumn(c.table, c.column); !ok && c.column != "passport_no" {
			t.Errorf("%s.%s not added", c.table, c.column)
		}
	}
	var verifier string
	s.db.QueryRow(`SELECT verified_by FROM attendance`).Scan(&verifier)
	if verifier != DefaultVerifier {
		t.Errorf("verified_by = %q", verifier)
	}
	if eds, _ := s.ListEditions(); len(eds) != 1 || eds[0].Passports != 1 {
		t.Fatalf("editions: %+v", eds)
	}
	if st, _ := s.StudentByID(1); st.PassportNo != 0 || st.StampCount != 1 {
		t.Fatalf("ada: %+v", st)
	}
}
