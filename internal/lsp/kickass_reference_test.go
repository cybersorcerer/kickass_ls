package lsp

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestKickAssemblerAgrees runs programs that were assembled with Kick Assembler
// 5.25. The server must not report an error for what the assembler accepts, and
// has to report the listed one for what it rejects.
func TestKickAssemblerAgrees(t *testing.T) {
	data, err := os.ReadFile("testdata/kickass-5.25.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		Accepted []struct{ Name, Source string }
		Rejected []struct {
			Name, Source, Message string
			Line                  int
		}
	}
	if err := json.Unmarshal(data, &reference); err != nil {
		t.Fatal(err)
	}

	for _, program := range reference.Accepted {
		if got := scopeErrors(program.Source); len(got) > 0 {
			t.Errorf("%s: reported %q for\n%s", program.Name, got, program.Source)
		}
	}
	for _, program := range reference.Rejected {
		want := fmt.Sprintf("%d: %s", program.Line, program.Message)
		if got := scopeErrors(program.Source); !strings.Contains(strings.Join(got, "\n"), want) {
			t.Errorf("%s: reported %q, want %q for\n%s", program.Name, got, want, program.Source)
		}
	}
}

func TestPseudocommandArgumentCount(t *testing.T) {
	const definitions = `.pseudocommand mov src:tar { lda src
 sta tar }
.pseudocommand opt a:b { lda a
 .if (b.getType() != AT_NONE) sta b
}
`
	for call, wrong := range map[string]bool{
		" mov #1 : $10":          false,
		" mov ($10),y : $2000,x": false,
		" mov #1":                true,
		" mov #1 : $10 : $20":    true,
		" opt #1":                false,
		" opt":                   true,
		" opt #1 : $10 : $20":    true,
	} {
		_, _, diags := ParseDocument("file:///scope.asm", definitions+call)
		if hasMessage(diags, "Incorrect number of arguments") != wrong {
			t.Errorf("%q: wrong argument count = %v, want %v", call, !wrong, wrong)
		}
	}
}

const sharedNameSource = `.function s(i) { .return i }
.function s(i, j) { .return i+j }
.macro s(m) { nop }
.pseudocommand s p { nop }
s: .byte s(1), s(1, 2)
    s(3)
    s #4
    lda s
{
s: jmp @s
}`

// A label, a macro, a pseudocommand and functions that differ in the number of
// parameters may all have the same name.
func TestNavigationWithSharedNames(t *testing.T) {
	openDocument(t, positionURI, sharedNameSource)
	for _, tc := range []struct{ line, char, want int }{
		{4, 0, 4}, {4, 9, 0}, {4, 15, 1}, {5, 4, 2}, {6, 4, 3}, {7, 8, 4}, {9, 0, 9}, {9, 8, 4},
		{0, 10, 0}, {1, 10, 1}, {2, 7, 2}, {3, 15, 3},
	} {
		var got Location
		ask(t, handleDefinition, tc.line, tc.char, &got)
		if got.Range.Start.Line != tc.want {
			t.Errorf("definition at %d:%d is in line %d, want %d", tc.line, tc.char, got.Range.Start.Line, tc.want)
		}
	}
	var got []Location
	ask(t, handleReferences, 4, 0, &got)
	if len(got) != 3 {
		t.Errorf("references of the label = %v, want lines 4, 7 and 9", got)
	}
}
