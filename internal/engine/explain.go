package engine

import (
	"fmt"
	"go/token"
)

type FunctionPlan struct {
	Name        string
	Position    token.Position
	Frame       string
	SlotReason  string
	FastPath    string
	LeafReason  string
	EntryGuard  string
	Memoized    bool
	DirectHosts int
	HostChains  int
	GuardCalls  int
}

// ExplainPlan returns a detached snapshot in function order. Each entry
// includes the available name and source position. Methods and generated
// functions may share names. Observers, argument checks and budget limits
// can disable a shortcut at runtime. Reasons may change between versions.
func (p *Program) ExplainPlan() []FunctionPlan {
	plans := make([]FunctionPlan, len(p.code.Funcs))
	for i, fn := range p.code.Funcs {
		d := &plans[i]
		d.Name = fn.Qualified
		d.Position = p.code.Files.Position(fn.Entry)
		if fn.Scalar {
			d.Frame = "word"
			d.EntryGuard = [...]string{panicEntry: "panic", literalHostEntry: "literal_host"}[fn.framePlan.guard]
		} else {
			d.Frame = "slot"
			d.SlotReason = fn.explainSlot()
		}
		d.Memoized = fn.Memo
		d.FastPath = [...]string{
			FastLeaf: "leaf", fastGuardExit: "guard", fastScope: "scope",
			fastHostLeaf: "host-leaf", fastSetter: "setter",
		}[fn.FastKind]
		if fn.FastKind == FastNone {
			switch {
			case p.code.Finalizers:
				d.LeafReason = "finalizers enabled"
			case p.code.Tracing:
				d.LeafReason = "tracing enabled"
			default:
				fn.planLeaf(d)
			}
		}
		for _, in := range fn.Exec {
			switch in.Op {
			case OpDirectHost:
				d.DirectHosts++
			case OpHostChain:
				d.HostChains++
			case OpGuardCall:
				d.GuardCalls++
			}
		}
	}
	return plans
}

func (fn *Function) explainSlot() string {
	i := int(fn.framePlan.index)
	switch fn.framePlan.cause {
	case slotMemo:
		return "memoization requires tagged arguments"
	case slotCapture:
		return "closure captures"
	case slotParameter:
		return fmt.Sprintf("parameter %d uses %s", i+1, fn.Params[i])
	case slotResult:
		return fmt.Sprintf("result %d uses %s", i+1, fn.Results[i])
	case slotHost:
		if i < len(fn.CallPlans) && fn.CallPlans[i].Origin.Name != "" {
			return "no word adapter for " + fn.CallPlans[i].Origin.Name
		}
		return fmt.Sprintf("no word adapter for host call %d", i)
	case slotLiteral:
		return fmt.Sprintf("non-scalar literal in r%d", i)
	case slotInstruction:
		return fmt.Sprintf("non-scalar opcode %d at pc %d", fn.Code[i].Op, i)
	case slotGuardJump:
		return fmt.Sprintf("jump into entry guard at pc %d", i)
	case slotCallee:
		return "calls " + fn.Module.code.Funcs[i].Qualified
	}
	return ""
}

// Link with a nil report. Only an explicit diagnostic request formats
// the reason the same matcher declined to inline this function.
func (d *FunctionPlan) skipLeaf(reason string, value ...int) *leafPlan {
	if d != nil {
		if len(value) != 0 {
			reason = fmt.Sprintf(reason, value[0])
		}
		d.LeafReason = reason
	}
	return nil
}
