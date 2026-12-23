// Comments and strings are no code, whatever they contain
.const FARBE = 5
start:
    /* a // b */ lda #FARBE
    /* a */ ld
daten: .byte 1, 300 /* , 400 */
    .byte ';', 256
    jmp start
.if (1 == 1) { nop } else { .byte 257 }
