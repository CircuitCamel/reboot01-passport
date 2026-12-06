package main

import (
	"errors"
	"testing"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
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

	got, err := s.StudentByToken(st.Token)
	if err != nil || got.Name != "Ada Lovelace" {
		t.Fatalf("StudentByToken = %+v, %v", got, err)
	}
	if _, err := s.StudentByToken("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	ev, err := s.CreateEvent(EventInput{Name: "Hackathon", Date: "2026-12-01", Venue: "Lab"}, []byte(sampleSVG))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateEvent(EventInput{Name: "Bad date", Date: "12/01/2026", Venue: "Lab"}, []byte(sampleSVG)); err == nil {
		t.Fatal("expected date validation error")
	}
	if _, err := s.CreateEvent(EventInput{Name: "No venue", Date: "2026-12-01"}, []byte(sampleSVG)); err == nil {
		t.Fatal("expected venue to be required")
	}

	ok, err := s.Award(st.ID, ev.ID, "Event Organisers")
	if err != nil || !ok {
		t.Fatalf("first award = %v, %v", ok, err)
	}
	ok, err = s.Award(st.ID, ev.ID, "Someone Else")
	if err != nil || ok {
		t.Fatalf("second award should be a no-op, got %v, %v", ok, err)
	}

	stamps, err := s.Stamps(st.ID)
	if err != nil || len(stamps) != 1 || stamps[0].Name != "Hackathon" || stamps[0].VerifiedBy != "Event Organisers" {
		t.Fatalf("stamps = %+v, %v", stamps, err)
	}

	evs, _ := s.ListEvents()
	if len(evs) != 1 || evs[0].AttendeeCount != 1 {
		t.Fatalf("events = %+v", evs)
	}
	sts, _ := s.ListStudents()
	if len(sts) != 1 || sts[0].BadgeCount != 1 {
		t.Fatalf("students = %+v", sts)
	}

	// Deleting the event removes the stamp.
	if err := s.DeleteEvent(ev.ID); err != nil {
		t.Fatal(err)
	}
	stamps, _ = s.Stamps(st.ID)
	if len(stamps) != 0 {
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
	got, _ := s.StudentByToken(c.Token)
	if got.PassportNo != 2 {
		t.Fatalf("stored number = %d", got.PassportNo)
	}
	if f := templateFuncs["passno"].(func(int64) string); f(0) != "#00000" || f(42) != "#00042" {
		t.Fatalf("passno format = %q, %q", f(0), f(42))
	}
}

func TestPassportNumberBackfill(t *testing.T) {
	path := t.TempDir() + "/old.db"
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"x", "y", "z"} {
		s.CreateStudent(c, c)
	}
	// Simulate a database from before passport numbers existed.
	if _, err := s.db.Exec(`DROP INDEX students_passport_no; ALTER TABLE students DROP COLUMN passport_no; DELETE FROM settings WHERE key = 'next_passport_no'`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sts, _ := s.ListStudents() // ordered by name: x, y, z
	for i, st := range sts {
		if st.PassportNo != int64(i) {
			t.Fatalf("%s got #%d, want #%d", st.Name, st.PassportNo, i)
		}
	}
	n, _ := s.CreateStudent("new", "new")
	if n.PassportNo != 3 {
		t.Fatalf("next number after backfill = %d, want 3", n.PassportNo)
	}
}

func TestSettingIsStable(t *testing.T) {
	s := testStore(t)
	a, err := s.Setting("k", func() string { return "first" })
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.Setting("k", func() string { return "second" })
	if a != "first" || b != "first" {
		t.Fatalf("got %q, %q", a, b)
	}
}
