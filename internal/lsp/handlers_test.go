package lsp

import "testing"

// TestReferencesWithoutDeclaration covers includeDeclaration: false. The filter
// compared the positions as float64 while they were stored as int, so it threw
// every reference away and the answer was always empty.
func TestReferencesWithoutDeclaration(t *testing.T) {
	const uri = "file:///refs.asm"
	src := "start:\n  jmp start\n  bne start\n"

	scope, _, _ := ParseDocument(uri, src)
	if scope == nil {
		t.Fatal("ParseDocument returned a nil scope")
	}
	documentStore.Lock()
	documentStore.documents[uri] = src
	documentStore.Unlock()
	symbolStore.Lock()
	symbolStore.trees[uri] = scope
	symbolStore.Unlock()
	t.Cleanup(func() {
		documentStore.Lock()
		delete(documentStore.documents, uri)
		documentStore.Unlock()
		symbolStore.Lock()
		delete(symbolStore.trees, uri)
		symbolStore.Unlock()
	})

	all := references(uri, 1, 7, true)
	if len(all) != 3 {
		t.Fatalf("with declaration: got %d references, want 3: %+v", len(all), all)
	}
	uses := references(uri, 1, 7, false)
	if len(uses) != 2 {
		t.Fatalf("without declaration: got %d references, want 2: %+v", len(uses), uses)
	}
	for _, ref := range uses {
		if ref.Range.Start.Line == 0 {
			t.Errorf("declaration on line 0 was not filtered out: %+v", uses)
		}
	}
}
