// The blocks around the statement being checked: which of them a break, a
// continue or a return leaves, and so which tasks must be joined there
// (spec 13.2).

package check

import "github.com/LituDev/blaise/internal/ast"

func (fc *fnCtx) pushBlock() { fc.blocks = append(fc.blocks, len(fc.loops)) }

// popBlock ends the innermost block, by reaching its end when fallsThrough.
func (fc *fnCtx) popBlock(fallsThrough bool) {
	depth := len(fc.blocks)
	if fallsThrough {
		fc.unjoined(depth, nil)
	}
	fc.blocks = fc.blocks[:depth-1]
}

// leaveLoopBlocks is a break or continue: it leaves the blocks of its loop.
func (fc *fnCtx) leaveLoopBlocks(sp ast.Span) {
	i := len(fc.blocks) - 1
	for i >= 0 && fc.blocks[i] >= len(fc.loops) {
		i--
	}
	fc.unjoined(i+2, &sp)
}

// leaveFunction is a return: it leaves every block.
func (fc *fnCtx) leaveFunction(sp ast.Span) { fc.unjoined(0, &sp) }
