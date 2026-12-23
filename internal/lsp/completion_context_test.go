package lsp

import (
	"reflect"
	"testing"
)

// TestCompletionContextComments checks that only a real comment switches
// completion off. A // or ; inside a string literal used to do so as well.
func TestCompletionContextComments(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		comment bool
	}{
		{"slashes in a string", `    .text "http://x" + VAL`, false},
		{"semicolon in a string", `    .text "a;b" + VAL`, false},
		{"semicolon character", `    .byte ';', VAL`, false},

		{"line comment", `    lda #1 // VAL`, true},
		{"semicolon comment", `    lda #1 ; VAL`, true},
		{"comment after a string with slashes", `    .text "a//b" // VAL`, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := getCompletionContext(tc.line, len(tc.line))
			if (got == ContextComment) != tc.comment {
				t.Errorf("getCompletionContext(%q) = %v, want comment %v", tc.line, got, tc.comment)
			}
		})
	}
}

// TestUsedOperandsKeepStrings checks that operands offered again by completion
// are not cut off at a // or ; inside a string.
func TestUsedOperandsKeepStrings(t *testing.T) {
	src := ".text \"a//b\" // comment\n.text \"c;d\" ; comment"
	want := []string{`"a//b"`, `"c;d"`}
	if got := getUsedOperandsForMnemonic(src, ".text"); !reflect.DeepEqual(got, want) {
		t.Errorf("getUsedOperandsForMnemonic = %q, want %q", got, want)
	}
}
