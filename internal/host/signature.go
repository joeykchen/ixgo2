package host

import "reflect"

// RegisterSignature turns the generator's canonical slot names into an
// exact Go function type. Unknown slots need explicit conversion. The
// runtime decides whether a concrete adapter exists for this signature.
func RegisterSignature(in, out []string) reflect.Type {
	// The current operators take up to three operands and produce up to two results.
	var slots [5]reflect.Type
	if len(in) > 3 || len(out) > 2 {
		return nil
	}
	n := 0
	for _, names := range [][]string{in, out} {
		for _, name := range names {
			switch name {
			case "any":
				slots[n] = reflect.TypeFor[any]()
			case "int":
				slots[n] = reflect.TypeFor[int]()
			case "float64":
				slots[n] = reflect.TypeFor[float64]()
			case "bool":
				slots[n] = reflect.TypeFor[bool]()
			case "string":
				slots[n] = reflect.TypeFor[string]()
			default:
				return nil
			}
			n++
		}
	}
	return reflect.FuncOf(slots[:len(in)], slots[len(in):n], false)
}
