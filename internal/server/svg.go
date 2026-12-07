package server

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

const maxSVGBytes = 1 << 20 // 1 MB

// Elements that can run code or embed foreign content.
var forbiddenSVGElements = map[string]bool{
	"script":        true,
	"foreignobject": true,
	"iframe":        true,
	"embed":         true,
	"object":        true,
	"audio":         true,
	"video":         true,
	"handler":       true,
	"listener":      true,
}

// validateSVG checks that an uploaded badge is a plain, self-contained SVG.
// Badges are also served with a strict CSP and only shown via <img>, so this
// is defence in depth rather than the only line of protection.
func validateSVG(b []byte) error {
	if len(b) == 0 {
		return errors.New("badge file is empty")
	}
	if len(b) > maxSVGBytes {
		return fmt.Errorf("badge must be under %d KB", maxSVGBytes/1024)
	}
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.Strict = true
	sawRoot := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("badge is not valid SVG/XML: %v", err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			if bytes.Contains(bytes.ToUpper(t), []byte("ENTITY")) {
				return errors.New("SVG must not declare XML entities")
			}
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			if !sawRoot {
				if name != "svg" {
					return errors.New("file's root element must be <svg>")
				}
				sawRoot = true
			}
			if forbiddenSVGElements[name] {
				return fmt.Errorf("SVG must not contain <%s>", t.Name.Local)
			}
			for _, a := range t.Attr {
				an := strings.ToLower(a.Name.Local)
				val := strings.ToLower(strings.TrimSpace(a.Value))
				if strings.HasPrefix(an, "on") {
					return fmt.Errorf("SVG must not contain event handler attribute %q", a.Name.Local)
				}
				if an == "href" && !(strings.HasPrefix(val, "#") || strings.HasPrefix(val, "data:image/")) {
					return errors.New("SVG links must be internal (#id) or embedded data:image URLs")
				}
				if strings.Contains(val, "javascript:") {
					return errors.New("SVG must not contain javascript: URLs")
				}
			}
		}
	}
	if !sawRoot {
		return errors.New("no <svg> element found")
	}
	return nil
}
