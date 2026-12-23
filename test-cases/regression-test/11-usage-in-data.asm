// Symbols whose only use is a value of a data directive
.const FARBE = 5
.const OFFSET = 1
.const UNUSED = 9
.label TABELLE = $1000

start:
    lda #$00
    jmp start

    .byte FARBE, 2
    .word TABELLE
    .text "a//b" + OFFSET
    .text "a;b" + OFFSET
