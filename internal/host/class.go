package host

// ClassInstance is the live script side of one mounted native object.
// Its field addresses remain valid across calls. Fork attaches a fresh
// instance to the child without running the child's entry.
type ClassInstance interface {
	ScriptObject() any
	Run()
	Fork(child any) bool
	FieldPtr(name string) any
}

// ClassModel supplies native ownership only. The VM binds script methods,
// copies records, resolves live field addresses and publishes group slices.
// ClassModel is deliberately stateless so one generated model can be shared
// by all programs and instances.
type ClassModel struct {
	New      func(names ...string) any
	Lookup   func(root any, name string) any
	Register func(native any, instance ClassInstance)
	Group    func(root any, field, class string, publish func(int, func(int) any))
}
