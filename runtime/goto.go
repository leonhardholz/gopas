package runtime

// JumpTarget is the label counter a goto out of a routine is on its way to.
// It is nil when no such goto is under way.
var JumpTarget *int

// Jump carries out a goto that leaves one or more routines. pc is the label
// counter of the block that holds the label. A panic is the only way in Go to
// leave the calling routines, and it also works inside an expression.
func Jump(pc *int, label int) {
	*pc = label
	JumpTarget = pc
	panic("goto")
}

// Land ends a Jump to pc. The block that holds the label defers it. A Jump to
// another block and a run-time error are not recovered and pass through.
func Land(pc *int) {
	if JumpTarget == pc {
		JumpTarget = nil
		recover()
	}
}
