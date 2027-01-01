package lsp

import (
	"strings"
	"testing"
)

// TestVirtualSegmentSizesZeroPageOperands guards the analyzer's segment
// handling: labels in a virtual segment with start=$02 are zero page, so an
// instruction using them is two bytes, not three.
func TestVirtualSegmentSizesZeroPageOperands(t *testing.T) {
	src := "*=$1000\n" +
		".segmentdef ZpVars [start=$02, virtual]\n" +
		".segment ZpVars\n" +
		"counter: .fill 2, 0\n" +
		".segment Default\n" +
		"        lda counter\n" +
		"after:  rts\n"

	if got := labelAddress(t, src, "counter"); got != 0x02 {
		t.Errorf("counter = $%X, want $02", got)
	}
	if got := labelAddress(t, src, "after"); got != 0x1002 {
		t.Errorf("lda counter occupies %d bytes, want 2", got-0x1000)
	}
}

// TestZeroPageLabelDoesNotTriggerOptimizationHint: once the label resolves to
// the zero page, "lda label" already assembles as a two byte zero page access.
// It must not be reported as an absolute access that could be shortened.
func TestZeroPageLabelDoesNotTriggerOptimizationHint(t *testing.T) {
	src := "*=$1000\n" +
		".segmentdef ZpVars [start=$02, virtual]\n" +
		".segment ZpVars\n" +
		"counter: .fill 2, 0\n" +
		".segment Default\n" +
		"        lda counter\n"

	_, diags := parseSource(t, src)
	for _, d := range diags {
		if strings.Contains(d.Message, "zero-page addressing") {
			t.Errorf("zero page label produced an optimization hint: %s", d.Message)
		}
	}
}

// TestBranchAcrossZeroPageInstructions is the false positive this fixes: 50
// zero page loads are 100 bytes, inside the branch limit. Counting them as
// absolute makes the distance 150 and rejects a valid branch.
func TestBranchAcrossZeroPageInstructions(t *testing.T) {
	var body strings.Builder
	for i := 0; i < 50; i++ {
		body.WriteString("        lda counter\n")
	}
	src := "*=$1000\n" +
		".segmentdef ZpVars [start=$02, virtual]\n" +
		".segment ZpVars\n" +
		"counter: .fill 2, 0\n" +
		".segment Default\n" +
		"        bne target\n" +
		body.String() +
		"target: rts\n"

	assertNoErrors(t, src)
}

// TestSegmentPCsAreSeparate checks that switching segments saves and restores
// each segment's PC, and that returning to Default resumes the code stream.
func TestSegmentPCsAreSeparate(t *testing.T) {
	src := "*=$1000\n" +
		"        nop\n" +
		".segmentdef ZpVars [start=$02, virtual]\n" +
		".segmentdef RamArrays [start=$0200, virtual]\n" +
		".segment ZpVars\n" +
		"first:  .fill 2, 0\n" +
		".segment RamArrays\n" +
		"array:  .fill 32, 0\n" +
		".segment ZpVars\n" +
		"next:   .fill 1, 0\n" +
		".segment Default\n" +
		"after:  lda first\n"

	want := map[string]int64{
		"first": 0x02,
		"array": 0x0200,
		"next":  0x04,
		"after": 0x1001,
	}
	for name, addr := range want {
		if got := labelAddress(t, src, name); got != addr {
			t.Errorf("%s = $%X, want $%X", name, got, addr)
		}
	}
}

// TestSegmentWithDescriptionOrOptions: the name may be followed by a memory
// block description or by the options that define the segment on the spot.
func TestSegmentWithDescriptionOrOptions(t *testing.T) {
	tests := map[string]string{
		"description": ".segmentdef ZpVars [start=$02, virtual]\n" +
			".segmentdef Code [start=$2000]\n" +
			".segment ZpVars \"vars\"\n" +
			"first:  .fill 2, 0\n" +
			".segment Code \"Main\"\n",
		"options": ".segment ZpVars [start=$02, virtual]\n" +
			"first:  .fill 2, 0\n" +
			".segment Code [start=$2000]\n",
	}
	for name, segments := range tests {
		t.Run(name, func(t *testing.T) {
			src := segments + "code:   lda first\nafter:  lda code\nend:    rts\n"
			for label, addr := range map[string]int64{"first": 0x02, "code": 0x2000, "after": 0x2002, "end": 0x2005} {
				if got := labelAddress(t, src, label); got != addr {
					t.Errorf("%s = $%X, want $%X", label, got, addr)
				}
			}
		})
	}
}

// TestMultiLabelsFollowTheSource: "!+" and "!-" mean the next and the previous
// label in the source, wherever the code is placed in memory.
func TestMultiLabelsFollowTheSource(t *testing.T) {
	block := "        ldx #8\n!:      dex\n        bne !-\n        beq !+\n        nop\n!:      rts\n"

	assertNoErrors(t, "*=$c000\n"+block+"*=$0810\n"+block)
	assertNoErrors(t, ".segmentdef Irq [start=$c000]\n.segmentdef Code [start=$0810]\n"+
		".segment Irq\n"+block+".segment Code\n"+block+".segment Irq\n"+block)

	// The previous label is the one in Irq, out of reach from Code.
	_, diags := parseSource(t, ".segmentdef Irq [start=$c000]\n.segmentdef Code [start=$0810]\n"+
		".segment Code\n!:      nop\n.segment Irq\n!:      nop\n.segment Code\n        bne !-\n")
	if !strings.Contains(strings.Join(messages(diags), "\n"), "out of range") {
		t.Errorf("branch to the label in the other segment was not reported: %v", messages(diags))
	}
}
