package scylla

import (
	"strings"
	"testing"
)

// The API sends only the code, so the provider cannot fill a format verb,
// such as the %s of the API message for 080025.
func TestCodesHaveNoFormatVerbs(t *testing.T) {
	m, err := parse(codes, codesDelim, codesFunc)
	if err != nil {
		t.Fatalf("parse()=%+v", err)
	}

	for code, msg := range m {
		if strings.Contains(msg, "%") {
			t.Errorf("code %s: message %q has a format verb", code, msg)
		}
	}
}
