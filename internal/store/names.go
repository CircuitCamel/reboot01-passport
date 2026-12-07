package store

import (
	"strings"
	"unicode"
)

// TitleName writes a name in title case: "FATIMA AL-KHALIFA" and
// "fatima al-khalifa" both become "Fatima Al-Khalifa". Every letter that
// follows a non-letter (space, hyphen, apostrophe) starts a new word.
// Scripts without case, such as Arabic, are left as they are.
func TitleName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	var b strings.Builder
	prevLetter := false
	for _, r := range s {
		if unicode.IsLetter(r) {
			if prevLetter {
				b.WriteRune(unicode.ToLower(r))
			} else {
				b.WriteRune(unicode.ToUpper(r))
			}
			prevLetter = true
			continue
		}
		b.WriteRune(r)
		prevLetter = false
	}
	return b.String()
}

// surnameParticles stay attached to the family name ("Al Khalifa", "bin Rashid").
var surnameParticles = map[string]bool{
	"al": true, "el": true, "bin": true, "bint": true, "ibn": true, "abu": true, "bu": true,
	"van": true, "von": true, "de": true, "del": true, "della": true, "der": true, "di": true, "da": true, "du": true, "le": true, "la": true,
}

// splitName guesses surname and given names from a full name: the last word
// is the surname, together with any particles just before it. There is always
// at least one given name when the name has two or more words.
func splitName(full string) (surname, given string) {
	parts := strings.Fields(full)
	switch len(parts) {
	case 0:
		return "", ""
	case 1:
		return parts[0], ""
	}
	cut := len(parts) - 1
	for cut > 1 && surnameParticles[strings.ToLower(parts[cut-1])] {
		cut--
	}
	return strings.Join(parts[cut:], " "), strings.Join(parts[:cut], " ")
}

// Names are the student's surname and given names for the ID page: from the
// Reboot ID API when known, else guessed from the full name; in title case.
func (st Student) Names() (surname, given string) {
	if st.FirstName != "" || st.LastName != "" {
		return TitleName(st.LastName), TitleName(st.FirstName)
	}
	return splitName(TitleName(st.Name))
}

// DisplayName is the student's name as shown everywhere: first and last name
// from the Reboot ID API when known, else the full name, in title case.
func (st Student) DisplayName() string {
	if st.FirstName != "" || st.LastName != "" {
		return TitleName(strings.TrimSpace(st.FirstName + " " + st.LastName))
	}
	return TitleName(st.Name)
}

// GivenName is the first given name, for greetings ("Welcome back, Fatima!").
func (st Student) GivenName() string {
	_, given := st.Names()
	if f := strings.Fields(given); len(f) > 0 {
		return f[0]
	}
	return TitleName(st.Name)
}
