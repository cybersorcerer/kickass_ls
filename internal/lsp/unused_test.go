package lsp

import "testing"

// TestUsageInDataDirectives checks that a symbol counts as used when its only
// use is a value of a data directive. The values are held in an
// ArrayExpression, which the usage walk used to skip, so constants and labels
// that only appear in tables were reported as unused.
func TestUsageInDataDirectives(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{"byte", ".const VALUE = 5\n.byte VALUE"},
		{"later value in a list", ".const VALUE = 5\n.byte 1, 2, VALUE"},
		{"nested in an expression", ".const VALUE = 5\n.byte 1 + (VALUE * 2)"},
		{"low and high byte", ".label VALUE = $1000\n.byte <VALUE, >VALUE"},
		{"word", ".label VALUE = $1000\n.word VALUE"},
		{"dword", ".const VALUE = 5\n.dword VALUE"},
		{"text", ".const VALUE = 5\n.text \"ab\" + VALUE"},
		{"text with slashes in the string", ".const VALUE = 5\n.text \"a//b\" + VALUE"},
		{"fill", ".const VALUE = 5\n.fill 4, VALUE"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, diags := ParseDocument("file:///unused.asm", tc.src)
			if hasMessage(diags, "'VALUE'") {
				t.Errorf("VALUE is used but was reported:\n%s\n%v", tc.src, diags)
			}
		})
	}
}

// TestUnusedSymbolStillReported is the counterpart: a symbol without any use,
// or one that is only mentioned in a string or a comment, stays reported.
func TestUnusedSymbolStillReported(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{"no use", ".const VALUE = 5\n.byte 1"},
		{"only in a string", ".const VALUE = 5\n.text \"VALUE\""},
		{"only in a comment", ".const VALUE = 5\n.byte 1 // VALUE"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, diags := ParseDocument("file:///unused.asm", tc.src)
			if !hasMessage(diags, "Unused constant 'VALUE'") {
				t.Errorf("VALUE is unused but was not reported:\n%s\n%v", tc.src, diags)
			}
		})
	}
}
