package dynamic

// ClassPlan describes a project independently of its source and host callbacks.
// The host can keep it with the corresponding bytecode. Works are ordered as
// passed to the host factory, including any flattened work groups.
type ClassPlan struct {
	Root       Class
	Works      []Class
	Groups     []ClassGroup
	Factory    string
	CustomMain bool
	WorkArgs   bool
}

// Class describes one project or work class. Fields list the storage
// registered by the standard lifecycle, in declaration order.
type Class struct {
	Name, Base string
	MethodOnly bool
	CanClone   bool
	Fields     []ClassField
}

// ClassField describes a registered scalar or named value. Pointer and
// Clone are the methods used to obtain storage and detach a copied value.
// A scalar uses its own address and has no methods.
type ClassField struct {
	Name, Type     string
	Pointer, Clone string
}

// ClassGroup identifies a named slice field and its work class.
type ClassGroup struct{ Field, Class string }
