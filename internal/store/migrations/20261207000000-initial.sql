-- The schema at the switch to sql-migrate. "IF NOT EXISTS" lets databases
-- created before then adopt this migration (see store.go).

-- +migrate Up
CREATE TABLE IF NOT EXISTS students (
	id           INTEGER PRIMARY KEY,
	token        TEXT NOT NULL UNIQUE,          -- secret code in the student's QR
	name         TEXT NOT NULL,
	student_code TEXT NOT NULL UNIQUE,          -- reboot01 username
	gitea_sub    TEXT,                          -- reboot01 account id, set at first sign-in
	cohort       TEXT NOT NULL DEFAULT '',
	first_name   TEXT NOT NULL DEFAULT '',      -- from the Reboot ID API
	last_name    TEXT NOT NULL DEFAULT '',
	reboot_id    INTEGER NOT NULL DEFAULT 0,
	created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS students_gitea_sub ON students(gitea_sub);

CREATE TABLE IF NOT EXISTS events (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	event_date TEXT NOT NULL,                   -- YYYY-MM-DD
	tagline    TEXT NOT NULL DEFAULT '',
	venue      TEXT NOT NULL DEFAULT '',
	stamp      TEXT NOT NULL DEFAULT '',        -- built-in stamp design, or '' for badge_svg
	badge_svg  BLOB NOT NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- One row per year of passports. The newest is the current one.
CREATE TABLE IF NOT EXISTS editions (
	id         INTEGER PRIMARY KEY,
	issued_on  TEXT NOT NULL,                   -- YYYY-MM-DD
	expires_on TEXT NOT NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS passports (
	id          INTEGER PRIMARY KEY,
	student_id  INTEGER NOT NULL REFERENCES students(id) ON DELETE CASCADE,
	edition_id  INTEGER NOT NULL REFERENCES editions(id),
	passport_no INTEGER NOT NULL UNIQUE,
	issued_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE (student_id, edition_id)
);

CREATE TABLE IF NOT EXISTS attendance (
	student_id  INTEGER NOT NULL REFERENCES students(id) ON DELETE CASCADE,
	event_id    INTEGER NOT NULL REFERENCES events(id) ON DELETE CASCADE,
	passport_id INTEGER,                        -- the passport the stamp is in
	verified_by TEXT NOT NULL DEFAULT '',
	scanned_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (student_id, event_id)
);
CREATE INDEX IF NOT EXISTS attendance_event ON attendance(event_id);
CREATE INDEX IF NOT EXISTS attendance_passport ON attendance(passport_id);

CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

-- The first passports expire on 31.12.2027.
INSERT INTO editions(issued_on, expires_on)
	SELECT date('now'), '2027-12-31' WHERE NOT EXISTS (SELECT 1 FROM editions);

-- +migrate Down
DROP TABLE attendance;
DROP TABLE passports;
DROP TABLE editions;
DROP TABLE events;
DROP TABLE students;
DROP TABLE settings;
