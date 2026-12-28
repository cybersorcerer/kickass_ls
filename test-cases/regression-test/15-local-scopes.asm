// A block in braces is a scope of its own (manual 4.3)
a: {
loop:
    jmp loop
}
b: {
loop:
    jmp loop
}
    jmp a.loop
    jmp b.loop
{
.var i = 0
twice:
    bne twice
twice:
    .eval i++
}
.zp { zeroPage: .byte 0 }
zeroPage:
    lda zeroPage
