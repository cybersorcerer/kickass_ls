package lsp

import (
	"fmt"
	"strings"
	"testing"
)

// scopeErrors returns the errors reported for src.
func scopeErrors(src string) []string {
	_, _, diags := ParseDocument("file:///scope.asm", src)
	var errors []string
	for _, d := range diags {
		if d.Severity == SeverityError {
			errors = append(errors, fmt.Sprintf("%d: %s", d.Range.Start.Line+1, d.Message))
		}
	}
	return errors
}

// Every program here was checked against Kick Assembler 5.25.
func TestLocalScopesAccepted(t *testing.T) {
	filler := strings.Repeat(" nop\n", 200)
	tests := map[string]string{
		"issue 2":                       "a: {\nloop: jmp loop\n}\nb: {\nloop: jmp loop\n}",
		"anonymous":                     "{\nloop: jmp loop\n}\n{\nloop: jmp loop\n}",
		"brace on its own line":         "a:\n{\nloop: jmp loop\n}\nb:\n{\nloop: jmp loop\n}",
		"one line":                      "a: { loop: jmp loop }\nb: { loop: jmp loop }",
		"two in one line":               "{ l: jmp l } { l: jmp l }",
		"outside and inside":            "loop: jmp loop\na: {\nloop: jmp loop\n}",
		"nested":                        "a: {\n{\nloop: jmp loop\n}\n{\nloop: jmp loop\n}\n}",
		"label named like its block":    "a: {\na: jmp a\n}",
		"var and const":                 "a: {\n.var x = 1\n.const C = 1\n}\nb: {\n.var x = 2\n.const C = 2\n}",
		"else":                          "l: nop\n.if (false) { nop } else { l: nop }",
		"while":                         "l: nop\n.var i=0\n.while (i<1) { l: nop\n .eval i++ }",
		"behind an implied instruction": "l: rts\n{\nl: rts\n}",
		"block in a macro":              ".macro M(p) {\na: { lda #1\nl: bne l }\nl: lda #p\n}\n.macro N(p) {\nl: lda #p\n}",
		"forward branch":                "a: {\n bne x\nx: nop\n}",
		"forward branch in a namespace": ".namespace n {\n bne x\nx: nop\n}",
		"branch out of the block":       "x: nop\na: {\n{\n bne x\n}\n}",
		"branch into a named block":     "a: {\nloop: nop\n}\n bne a.loop",
		"branch to a later named block": " bne a.loop\na: {\nloop: nop\n}",
		"nearest label wins":            "l: nop\n" + filler + "{\n bne l\nl: nop\n}",
		"same label far away":           "a: {\nl: bne l\n}\n" + filler + "b: {\nl: bne l\n}",
		"multi label out of the block":  "!l: nop\n{\n bne !l-\n!l: nop\n}",
		"zp shares the scope":           ".zp { q: .byte 0 }\n bne q",
		"pseudopc shares the scope":     ".pseudopc $1000 { q: nop }\n bne q",
	}
	for name, src := range tests {
		t.Run(name, func(t *testing.T) {
			if got := scopeErrors(src); len(got) > 0 {
				t.Errorf("reported %q for\n%s", got, src)
			}
		})
	}
}

func TestPostfixOperators(t *testing.T) {
	for _, src := range []string{
		".var i=0\n.eval i++\nl: bne l",
		".var i=0\n.eval i-- // down\nl: bne l",
		".macro M(p) {\n .eval p++\n}\n.function f(x) {\n .eval x++\n .return x\n}",
		".var i=0\n.eval (i++)+1\n.var k = i - -1 + +i",
	} {
		if got := scopeErrors(src); len(got) > 0 {
			t.Errorf("reported %q for\n%s", got, src)
		}
	}
}

func TestLocalScopesRejected(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"twice in one block", "a: {\nl: nop\nl: nop\n}", "3: symbol 'l' already defined"},
		{"block name twice", "a: { nop }\na: { nop }", "2: symbol 'a' already defined"},
		{"twice across pseudopc", "l: nop\n.pseudopc $4000 { l: nop }", "2: symbol 'l' already defined"},
		{"branch to a hidden label", "a: {\nl: nop\n}\n bne l", "4: Undefined symbol 'l'"},
		{"hidden multi label", "{\n!l: nop\n}\n bne !l-", "4: Multi-label"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := scopeErrors(tc.src)
			if len(got) != 1 || !strings.HasPrefix(got[0], tc.want) {
				t.Errorf("reported %q, want %q", got, tc.want)
			}
		})
	}
}

func TestQualifiedNameUsesLabels(t *testing.T) {
	_, _, diags := ParseDocument("file:///scope.asm", " jmp outer.inner\nouter: {\ninner: rts\n}")
	if hasMessage(diags, "Unused") {
		t.Errorf("used labels reported: %v", diags)
	}
}

const localScopeSource = `a: {
loop:
    jmp loop
}
b: { loop: jmp loop }
    jmp a.loop
    jmp b.loop
c: {
    jmp a.loop
!m: nop
    bne !m-
}
!m: nop
{
!m: nop
}
    bne !m-`

func TestNavigationInLocalScopes(t *testing.T) {
	openDocument(t, positionURI, localScopeSource)
	definitions := []struct{ line, char, wantLine, wantChar int }{
		{2, 9, 1, 0},   // jmp loop in a
		{4, 16, 4, 5},  // jmp loop in b
		{5, 11, 1, 0},  // a.loop
		{6, 11, 4, 5},  // b.loop
		{8, 11, 1, 0},  // a.loop from c
		{10, 9, 9, 0},  // !m- in c
		{16, 9, 12, 0}, // !m- skips the one in the block
	}
	for _, d := range definitions {
		var got Location
		ask(t, handleDefinition, d.line, d.char, &got)
		if got.Range.Start != (Position{Line: d.wantLine, Character: d.wantChar}) {
			t.Errorf("definition at %d:%d = %v, want %d:%d", d.line, d.char, got.Range.Start, d.wantLine, d.wantChar)
		}
	}

	references := []struct {
		line, char int
		want       string
	}{
		{1, 1, "[{1 0} {2 8} {5 10} {8 10}]"},
		{4, 17, "[{4 5} {4 15} {6 10}]"},
		{5, 11, "[{1 0} {2 8} {5 10} {8 10}]"},
		{0, 0, "[{0 0} {5 8} {8 8}]"},
	}
	for _, r := range references {
		var got []Location
		ask(t, handleReferences, r.line, r.char, &got)
		starts := []Position{}
		for _, location := range got {
			starts = append(starts, location.Range.Start)
		}
		if fmt.Sprint(starts) != r.want {
			t.Errorf("references at %d:%d = %v, want %s", r.line, r.char, starts, r.want)
		}
	}
}
