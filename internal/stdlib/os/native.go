package os

import "io/fs"

// Only os.go is embedded. The interpreter supplies these queries at link time.
func initialState() ([]string, map[string]string) { return []string{"main"}, make(map[string]string) }

func lookupEnv(string) (string, bool) { return "", false }

func readStream(int, []byte) (int, error)  { return 0, fs.ErrInvalid }
func writeStream(int, []byte) (int, error) { return 0, fs.ErrInvalid }
func closeStream(int) error                { return fs.ErrInvalid }
