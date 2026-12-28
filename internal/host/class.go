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
