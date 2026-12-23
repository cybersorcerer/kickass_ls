package lsp

import (
	"reflect"
	"strings"
	"testing"
)

func TestBlankComments(t *testing.T) {
	tests := []struct {
		name      string
		in        string
		want      string
		inComment bool
	}{
		{"no comment", "lda #1", "lda #1", false},
		{"line comment", "a // b\nc", "a     \nc", false},
		{"open line comment", "a // b", "a     ", true},
		{"semicolon comment", "a ; b\nc", "a    \nc", false},
		{"block comment", "/* a */ b", "        b", false},
		{"open block comment", "a /* b\nc", "a     \n ", true},
		{"block comment over lines", "/* a\nb */ c", "    \n     c", false},
		{"slashes in a block comment", "/* a // b */ c", "             c", false},
		{"block comment in a line comment", "// /* a\nb", "       \nb", false},
		{"markers in a string", `"// /* ;" a`, `"// /* ;" a`, false},
		{"comment behind a string", `.text "abc" ; x`, `.text "abc"    `, true},
		{"escaped quote in a string", `.text "a\"b;c"`, `.text "a\"b;c"`, false},
		{"semicolon character", "lda #';'", "lda #';'", false},
		{"semicolon in parentheses", ".for (a; b; c) d", ".for (a; b; c) d", false},
		{"length in bytes is kept", "/* ä */ b", "         b", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, inComment := blankComments(tc.in, false)
			if got != tc.want || inComment != tc.inComment {
				t.Errorf("blankComments(%q) = %q, %v, want %q, %v", tc.in, got, inComment, tc.want, tc.inComment)
			}
		})
	}
	if got, _ := blankComments(`.text "a;b" + c`, true); got != `.text       + c` {
		t.Errorf("strings not blanked: %q", got)
	}
}

func TestReferencesSkipCommentsAndStrings(t *testing.T) {
	openDocument(t, positionURI, `.const COLOR = 5
start: /* COLOR */
    /* a // b */ lda #COLOR
    .text "COLOR !x-" // COLOR
/* COLOR
   COLOR !x- */
!x: bne !x- // !x-
    .for (var i = 0; i < COLOR; i++) { nop }
    jmp start
`)
	starts := func(line, char int) []Position {
		var result []Location
		ask(t, handleReferences, line, char, &result)
		positions := []Position{}
		for _, location := range result {
			positions = append(positions, location.Range.Start)
		}
		return positions
	}
	if got, want := starts(0, 7), []Position{{0, 7}, {2, 22}, {7, 25}}; !reflect.DeepEqual(got, want) {
		t.Errorf("references to COLOR = %v, want %v", got, want)
	}
	want := map[Position]bool{{6, 0}: true, {6, 8}: true}
	got := starts(6, 1)
	if len(got) != len(want) {
		t.Errorf("references to !x = %v, want %v", got, want)
	}
	for _, position := range got {
		if !want[position] {
			t.Errorf("unexpected reference to !x at %v", position)
		}
	}
}

func TestCompletionAroundBlockComments(t *testing.T) {
	src := `/* a */ ld
/* several
 ld
*/ ld
    lda #1 /* ld
    */
.const COLOR = 5
.for (var i = 0; i < CO
    nop // x
    nop /* x */`
	openDocument(t, positionURI, src)
	lines := strings.Split(src, "\n")
	tests := []struct {
		line, char int
		want       string // "" when nothing may be offered
	}{
		{0, len(lines[0]), "lda"},
		{2, len(lines[2]), ""},
		{3, len(lines[3]), "lda"},
		{4, len(lines[4]), ""},
		{7, len(lines[7]), "COLOR"},
		{8, strings.Index(lines[8], "//") + 1, ""},
		{9, strings.Index(lines[9], "/*") + 1, ""},
	}
	for _, tc := range tests {
		var result CompletionList
		ask(t, handleCompletion, tc.line, tc.char, &result)
		found := false
		for _, item := range result.Items {
			found = found || strings.EqualFold(item.Label, tc.want)
		}
		if tc.want == "" && len(result.Items) > 0 {
			t.Errorf("%q: %d items offered inside a comment", lines[tc.line], len(result.Items))
		}
		if tc.want != "" && !found {
			t.Errorf("%q: %s not among %d items", lines[tc.line], tc.want, len(result.Items))
		}
	}
}

func TestUsageBehindBlockCommentWithSlashes(t *testing.T) {
	_, _, diags := ParseDocument("file:///unused.asm", ".const VALUE = 5\n/* a // b */ .byte VALUE")
	if hasMessage(diags, "'VALUE'") {
		t.Errorf("VALUE is used but was reported: %v", diags)
	}
}

// TestDataValueRange checks which values are reported and that the warning
// points at the value.
func TestDataValueRange(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []int // columns of the reported values
	}{
		{"first in line", ".byte 1,300", []int{8}},
		{"behind a label", "data: .byte 1,300", []int{14}},
		{"indented", "    .byte 1,300", []int{12}},
		{"behind a block comment", "/* a */ .byte 300", []int{14}},
		{"before a block comment", ".byte 300 /* , 400 */", []int{6}},
		{"behind a semicolon character", ".byte ';', 300", []int{11}},
		{"same value twice", ".byte 300, 300", []int{6, 11}},
		{"negative", ".byte -128, -129", []int{12}},
		{"hex and binary", ".byte $FF, $100, %100000000", []int{11, 17}},
		{"word", "    .word 65535, 65536, -32769", []int{17, 24}},
		{"macro", ".macro M() { .byte 300 }", []int{19}},
		{"if block", ".if (1 == 1) { .byte 300 }", []int{21}},
		{"else block", ".if (1 == 1) {\n nop\n} else {\n .byte 300\n}", []int{7}},
		{"one line else behind an instruction", ".if (1 == 1) { nop } else { .byte 300 }", []int{34}},
		{"one line else behind an operand", ".if (1 == 1) { lda #1 } else { .byte 300 }", []int{37}},
		{"one line else behind a directive", ".if (1 == 1) { .byte 1 } else { .byte 300 }", []int{38}},
		{"for loop", ".for (var i = 0; i < 2; i++) { .byte 300 }", []int{37}},
		{"in range", ".byte 0, 255, -1", nil},
		{"in a comment", "// .byte 300", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, diags := ParseDocument("file:///range.asm", tc.src)
			var got []int
			for _, d := range diags {
				if strings.Contains(d.Message, "out of byte range (") || strings.Contains(d.Message, "out of word range (") {
					got = append(got, d.Range.Start.Character)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("reported at %v, want %v: %s", got, tc.want, tc.src)
			}
		})
	}
}

func TestSetWarnUnusedLabels(t *testing.T) {
	before := GetLSPConfig().WarnUnusedLabels
	t.Cleanup(func() { SetWarnUnusedLabels(before) })
	for _, enabled := range []bool{false, true} {
		SetWarnUnusedLabels(enabled)
		_, _, diags := ParseDocument("file:///unused.asm", "unused: rts")
		if got := hasMessage(diags, "Unused label"); got != enabled {
			t.Errorf("SetWarnUnusedLabels(%v): reported = %v", enabled, got)
		}
	}
}
