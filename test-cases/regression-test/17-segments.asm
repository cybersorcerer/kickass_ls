// v1.2.4: labels get the addresses of their segment, and multi labels follow
// the source, not the addresses. Kick Assembler 5.25 rejects only the last branch.
.segmentdef ZpVars [start=$02, virtual]
.segmentdef Irq [start=$c000]
.segmentdef Code [start=$0810]

.segment ZpVars "Variables"
counter: .fill 2, 0

.segment Irq
irqStart:
        ldx #8
!:      dex
        bne !-
        beq !+
        nop
!:      rti

.segment Code "Main"
mainStart:
        ldx #8
!:      dex
        bne !-
        beq !+
        nop
!:      bne nearEnd
        .for (var i = 0; i < 60; i++) { lda counter }
nearEnd:
        lda irqStart
        bne farEnd
        .for (var i = 0; i < 50; i++) { lda mainStart }
farEnd: rts
