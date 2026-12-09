package lsp

import (
	"strings"
	"testing"
)

// hasMessage reports whether one of the diagnostics contains want.
func hasMessage(diags []Diagnostic, want string) bool {
	for _, d := range diags {
		if strings.Contains(d.Message, want) {
			return true
		}
	}
	return false
}

// TestMemoryAreasFromSourceOfTruth guards the areas section of c64memory.json:
// the I/O, stack and KERNAL ROM ranges the memory checks rely on come from
// there, not from the code.
func TestMemoryAreasFromSourceOfTruth(t *testing.T) {
	want := map[string]Range64{
		"io":        {Start: 0xD000, End: 0xDFFF},
		"stack":     {Start: 0x0100, End: 0x01FF},
		"kernalRom": {Start: 0xE000, End: 0xFFFF},
	}
	areas := GetProcessorContext().MemoryAreas
	for name, r := range want {
		if got, ok := areas[name]; !ok || got != r {
			t.Errorf("MemoryAreas[%q] = %+v (present %v), want %+v", name, got, ok, r)
		}
	}
}

// TestMemoryAccessChecks covers the warnings and infos built on the areas.
func TestMemoryAccessChecks(t *testing.T) {
	cases := []struct {
		src  string
		want string
	}{
		{"* = $c000\n  sta $e000\n", "Writing to ROM area $E000"},
		{"* = $c000\n  sta $0100\n", "Writing to stack area $0100"},
		{"* = $c000\n  lda $0100\n", "Reading from stack area $0100"},
		{"* = $c000\n  sta $d020\n", "$D020 (Border Color Register)"},
	}
	for _, c := range cases {
		_, diags := parseSource(t, c.src)
		if !hasMessage(diags, c.want) {
			t.Errorf("%q: no diagnostic containing %q, got %q", c.src, c.want, messages(diags))
		}
	}

	// $A000 is BASIC ROM, which programs usually bank out: no ROM warning.
	_, diags := parseSource(t, "* = $c000\n  sta $a000\n")
	if hasMessage(diags, "Writing to ROM area") {
		t.Errorf("sta $a000: unexpected ROM warning, got %q", messages(diags))
	}
}

// TestMagicNumbersFromMemoryMap checks that the constant hint names the address
// from c64memory.json, and that an address the file does not list above $8000
// still gets the generic hint.
func TestMagicNumbersFromMemoryMap(t *testing.T) {
	cases := []struct {
		src  string
		want string
	}{
		{"* = $c000\n  lda $0400\n", "Consider defining constant for Default Screen Memory ($0400)"},
		{"* = $c000\n  lda $d020\n", "Consider defining constant for Border Color Register ($D020)"},
		{"* = $c000\n  jmp $fce2\n", "Consider defining constant for address $FCE2"},
	}
	for _, c := range cases {
		_, diags := parseSource(t, c.src)
		if !hasMessage(diags, c.want) {
			t.Errorf("%q: no diagnostic containing %q, got %q", c.src, c.want, messages(diags))
		}
	}
}
