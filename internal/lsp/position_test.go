package lsp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf16"
)

// positionSource has the same statement behind a comment without and with
// characters outside ASCII. The emoji takes four bytes but two UTF-16 units.
const positionSource = `.const COLOR = 5
start:
    /* aou */ lda #COLOR
    /* äöü 😀 */ lda #COLOR
    /* ä */ .by
    /* äöü */ .foo 1
    /* ü */ .label HERE = COLOR
    jmp start
`

const positionURI = "file:///position.asm"

// clientColumn is the column an editor uses for the first occurrence of word.
func clientColumn(t *testing.T, line int, word string) int {
	t.Helper()
	text := strings.Split(positionSource, "\n")[line]
	i := strings.Index(text, word)
	if i < 0 {
		t.Fatalf("%q not in line %d", word, line)
	}
	return len(utf16.Encode([]rune(text[:i])))
}

func openPositionSource(t *testing.T) map[string][]Diagnostic {
	t.Helper()
	return openDocument(t, positionURI, positionSource)
}

// openDocument opens a document for the length of the test and analyses it.
func openDocument(t *testing.T, uri, text string) map[string][]Diagnostic {
	t.Helper()
	documentStore.Lock()
	documentStore.documents[uri] = text
	documentStore.Unlock()
	workspace.Invalidate(uri)
	t.Cleanup(func() {
		documentStore.Lock()
		delete(documentStore.documents, uri)
		documentStore.Unlock()
		symbolStore.Lock()
		delete(symbolStore.trees, uri)
		delete(symbolStore.contexts, uri)
		symbolStore.Unlock()
		workspace.Invalidate(uri)
	})
	byDocument, _ := analyzeUnit(uri)
	return byDocument
}

// written returns the body of the single message fn writes to the client.
func written(t *testing.T, fn func(*bufio.Writer), into interface{}) {
	t.Helper()
	var out bytes.Buffer
	fn(bufio.NewWriter(&out))
	_, body, found := strings.Cut(out.String(), "\r\n\r\n")
	if !found {
		t.Fatalf("no message written: %q", out.String())
	}
	if err := json.Unmarshal([]byte(body), into); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
}

// ask sends a position request through its handler and decodes the result.
func ask(t *testing.T, handler func(requestMessage, *bufio.Writer), line, char int, result interface{}) {
	t.Helper()
	params, _ := json.Marshal(map[string]interface{}{
		"textDocument": map[string]string{"uri": positionURI},
		"position":     Position{Line: line, Character: char},
	})
	msg := requestMessage{ID: json.RawMessage("1"), Params: params}
	response := struct {
		Result interface{} `json:"result"`
	}{result}
	written(t, func(w *bufio.Writer) { handler(msg, w) }, &response)
}

func TestHoverPositionIsUTF16(t *testing.T) {
	openPositionSource(t)
	for _, line := range []int{2, 3} {
		start := clientColumn(t, line, "COLOR")
		for char := start; char < start+len("COLOR"); char++ {
			var result *Hover
			ask(t, handleHover, line, char, &result)
			if result == nil || !strings.Contains(result.Contents.Value, "COLOR") {
				t.Errorf("line %d col %d: hover = %v, want COLOR", line, char, result)
			}
		}
	}
}

func TestDefinitionPositionIsUTF16(t *testing.T) {
	openPositionSource(t)
	var result *Location
	ask(t, handleDefinition, 3, clientColumn(t, 3, "COLOR")+4, &result)
	if result == nil || result.Range.Start != (Position{Line: 0, Character: 7}) {
		t.Errorf("definition of COLOR = %v, want line 0 col 7", result)
	}
	// The target of a jump is converted as well.
	here := clientColumn(t, 6, "HERE")
	ask(t, handleDefinition, 6, here, &result)
	want := Range{Start: Position{Line: 6, Character: here}, End: Position{Line: 6, Character: here + 4}}
	if result == nil || result.Range != want {
		t.Errorf("definition of HERE = %v, want %v", result, want)
	}
}

func TestReferencePositionsAreUTF16(t *testing.T) {
	openPositionSource(t)
	var result []Location
	ask(t, handleReferences, 3, clientColumn(t, 3, "COLOR"), &result)
	got := map[Range]bool{}
	for _, location := range result {
		got[location.Range] = true
	}
	for _, line := range []int{0, 2, 3, 6} {
		start := clientColumn(t, line, "COLOR")
		want := Range{Start: Position{Line: line, Character: start}, End: Position{Line: line, Character: start + 5}}
		if !got[want] {
			t.Errorf("reference %v missing in %v", want, result)
		}
	}
}

func TestCompletionPositionIsUTF16(t *testing.T) {
	openPositionSource(t)
	start := clientColumn(t, 4, ".by")
	var result CompletionList
	ask(t, handleCompletion, 4, start+3, &result) // behind ".by"
	want := Range{Start: Position{Line: 4, Character: start}, End: Position{Line: 4, Character: start + 3}}
	for _, item := range result.Items {
		if item.Label == ".byte" {
			if item.TextEdit == nil || item.TextEdit.Range != want {
				t.Errorf("textEdit = %+v, want %v", item.TextEdit, want)
			}
			return
		}
	}
	t.Errorf(".byte not offered in %d items", len(result.Items))
}

func TestDiagnosticPositionsAreUTF16(t *testing.T) {
	diagnostics := openPositionSource(t)[positionURI]
	var note struct {
		Params PublishDiagnosticsParams `json:"params"`
	}
	written(t, func(w *bufio.Writer) { publishDiagnostics(w, positionURI, diagnostics) }, &note)
	for _, d := range note.Params.Diagnostics {
		if strings.Contains(d.Message, "Unknown directive '.foo'") {
			if want := clientColumn(t, 5, ".foo"); d.Range.Start.Character != want {
				t.Errorf(".foo reported at column %d, want %d", d.Range.Start.Character, want)
			}
			return
		}
	}
	t.Errorf(".foo not reported: %v", note.Params.Diagnostics)
}

func TestDocumentSymbolPositionsAreUTF16(t *testing.T) {
	openPositionSource(t)
	for _, symbol := range generateDocumentSymbols(positionURI) {
		if symbol.Name == "HERE" {
			start := clientColumn(t, 6, "HERE")
			want := Range{Start: Position{Line: 6, Character: start}, End: Position{Line: 6, Character: start + 4}}
			if symbol.Range != want || symbol.SelectionRange != want {
				t.Errorf("HERE at %v / %v, want %v", symbol.Range, symbol.SelectionRange, want)
			}
			return
		}
	}
	t.Error("HERE is not among the document symbols")
}

func TestSemanticTokenPositionsAreUTF16(t *testing.T) {
	openPositionSource(t)
	data := generateSemanticTokens(positionURI, positionSource)
	lines := strings.Split(positionSource, "\n")
	line, char := 0, 0
	var got []string
	for i := 0; i+4 < len(data); i += 5 {
		if data[i] > 0 {
			line, char = line+data[i], 0
		}
		char += data[i+1]
		if line == 3 {
			units := utf16.Encode([]rune(lines[line]))
			if char+data[i+2] > len(units) {
				t.Fatalf("token at %d+%d exceeds the line", char, data[i+2])
			}
			got = append(got, string(utf16.Decode(units[char:char+data[i+2]])))
		}
	}
	want := []string{"/* äöü 😀 */", "lda", "#", "COLOR"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("tokens = %q, want %q", got, want)
	}
}

func TestCharacterConversion(t *testing.T) {
	const line = "aä😀b" // bytes 0, 1-2, 3-6, 7; units 0, 1, 2-3, 4
	for _, tc := range []struct{ offset, units int }{{0, 0}, {1, 1}, {3, 2}, {7, 4}, {8, 5}, {11, 8}} {
		if got := byteToUTF16(line, tc.offset); got != tc.units {
			t.Errorf("byteToUTF16(%d) = %d, want %d", tc.offset, got, tc.units)
		}
		if got := utf16ToByte(line, tc.units); got != tc.offset {
			t.Errorf("utf16ToByte(%d) = %d, want %d", tc.units, got, tc.offset)
		}
	}
	// Inside a character: the end of the character, never a split one.
	if got := byteToUTF16(line, 5); got != 4 {
		t.Errorf("byteToUTF16(5) = %d, want 4", got)
	}
	if got := utf16ToByte(line, 3); got != 7 {
		t.Errorf("utf16ToByte(3) = %d, want 7", got)
	}
}
