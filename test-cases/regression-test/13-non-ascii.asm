// Characters outside ASCII in front of a symbol
.const FARBE = 5
start:
    /* äöü 😀 */ lda #FARBE
    /* äöü */ .foo 1
    jmp start
