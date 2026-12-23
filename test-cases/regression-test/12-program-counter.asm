// "* =" after a line with a value is not a multiplication
.const FARBE = 5
* = $0801
start:
    lda #FARBE
    jmp start

* = $2000
daten:
    .byte 1, 2
* = $3000
weiter:
    lda daten
    jmp weiter
