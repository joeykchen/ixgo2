package os

// Only os.go is embedded. The interpreter supplies this query at link time.
func initialState() ([]string, map[string]string) { return []string{"main"}, make(map[string]string) }
