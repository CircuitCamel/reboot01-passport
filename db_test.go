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

	ev, err := s.CreateEvent("Hackathon", "2026-12-01", []byte(sampleSVG))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateEvent("Bad date", "12/01/2026", []byte(sampleSVG)); err == nil {
		t.Fatal("expected date validation error")
	}

	ok, err := s.Award(st.ID, ev.ID)
	if err != nil || !ok {
		t.Fatalf("first award = %v, %v", ok, err)
	}
	ok, err = s.Award(st.ID, ev.ID)
	if err != nil || ok {
		t.Fatalf("second award should be a no-op, got %v, %v", ok, err)
	}

	stamps, err := s.Stamps(st.ID)
	if err != nil || len(stamps) != 1 || stamps[0].EventName != "Hackathon" {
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
