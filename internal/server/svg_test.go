package server

import (
	"strings"
	"testing"
)

func TestValidateSVG(t *testing.T) {
	ok := []string{
		sampleSVG,
		`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><defs><path id="a" d="M0 0h1"/></defs><use xlink:href="#a"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><image href="data:image/png;base64,AAAA"/></svg>`,
	}
	for _, s := range ok {
		if err := validateSVG([]byte(s)); err != nil {
			t.Errorf("expected ok for %q: %v", s, err)
		}
	}

	bad := map[string]string{
		"empty":      ``,
		"not xml":    `hello`,
		"wrong root": `<html><svg/></html>`,
		"script":     `<svg><script>alert(1)</script></svg>`,
		"onload":     `<svg onload="alert(1)"></svg>`,
		"foreign":    `<svg><foreignObject><div/></foreignObject></svg>`,
		"external":   `<svg xmlns:xlink="http://www.w3.org/1999/xlink"><image xlink:href="https://evil.example/x.png"/></svg>`,
		"js url":     `<svg><a href="javascript:alert(1)"><rect/></a></svg>`,
		"entity":     `<!DOCTYPE svg [<!ENTITY x "y">]><svg/>`,
		"too big":    `<svg>` + strings.Repeat(" ", maxSVGBytes) + `</svg>`,
		"unclosed":   `<svg><rect>`,
	}
	for name, s := range bad {
		if err := validateSVG([]byte(s)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}
