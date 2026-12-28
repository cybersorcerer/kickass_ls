// Syntax that Kick Assembler 5.25 accepts and that used to be reported as an error
#import "16-kick-assembler-syntax.inc"

*=$3c00 "Table" virtual
table:  .fill 16, 0

*=$1000 "Main"
.function sinus(i, max) { .return max(2*(i>>1), 8+(i&7)) }
.struct Point { x, y }
.segmentdef Data [start=$2000, max=$2fff]

start:  irqStart
        mov table,x : target+1
        mov ($10),y:target
        .if (sinus(1, 2) > 0) rts
        jmp [start]
target: jmp.abs start
sinus:  .fill 8, sinus(i, 4)
list:   .fill 3, [1, 2, 3]
        .segment Data "Data"
        lda sinus
        lda list

        unknown
.function sinus(a, b) { .return a }
