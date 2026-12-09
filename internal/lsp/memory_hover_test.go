package lsp

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestMemoryHoverIsStable guards the order of bit fields and values in the
// hover of a register. Both come from Go maps; iterated directly they came
// out in a different order on every request, and of the 16 colours of $D020
// a random 8 were shown.
func TestMemoryHoverIsStable(t *testing.T) {
	if err := loadC64MemoryMap(filepath.Join(repoRoot, "c64memory.json")); err != nil {
		t.Fatal(err)
	}

	hover := getMemoryAddressDescription("$d020")
	wantValues := "- **0x00:** Black\n- **0x01:** White\n- **0x02:** Red\n- **0x03:** Cyan\n" +
		"- **0x04:** Purple\n- **0x05:** Green\n- **0x06:** Blue\n- **0x07:** Yellow\n- ...\n"
	if !strings.Contains(hover, wantValues) {
		t.Errorf("$d020 hover does not list the first eight colours in order:\n%s", hover)
	}

	hover = getMemoryAddressDescription("$dc0e")
	first := strings.Index(hover, "**Bits 0:**")
	last := strings.Index(hover, "**Bits 7:**")
	if first < 0 || last < 0 || first > last {
		t.Errorf("$dc0e hover does not list bit 0 before bit 7:\n%s", hover)
	}
	for i := 0; i < 20; i++ {
		if again := getMemoryAddressDescription("$dc0e"); again != hover {
			t.Fatalf("$dc0e hover changed between calls:\n%s\n---\n%s", hover, again)
		}
	}
}
